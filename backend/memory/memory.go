package memory

// 跨会话知识的持久化与自动注入，存储为纯 Go SQLite（modernc.org/sqlite）。
//
// 写入收口：唯一写入口是 memory_write 工具（模型决定何时写、写真什么），
// 程序侧没有后台提取/合并流水线——模型自己掌握写入判断，程序只做存储。
// 读取自动化：每回合用当前用户输入做 BM25 检索，选中的记忆注入 prompt，
// 模型不需要「记得去查记忆」。
//
// 并发：SQLite（WAL + busy_timeout）本身串行化写入，Save/Delete 是单条
// 原子事务，无需应用层互斥；主回合、cron 与 UI 的并发写天然安全。

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"desktop-agent/backend/textutil"

	"github.com/openai/openai-go/v3"
)

// ErrStoreUnavailable 记忆库不可用（打开失败降级）时所有写操作的统一错误。
var ErrStoreUnavailable = errors.New("memory store unavailable")

// 注入侧常量：当前输入的字节预算、每回合注入上限与系统提示索引上限。
const (
	queryBudget = 2000
	maxInjected = 5  // 每回合最多注入 5 条，防长记忆挤爆上下文
	maxIndex    = 30 // 系统提示索引最多列 30 条，防提示随记忆数线性膨胀
)

// MemoryFile 是单条记忆（UI 展示与注入共用）。
type MemoryFile struct {
	Filename string // 记忆 id（slug 名，无 .md 后缀）
	Title    string
	Body     string
}

// MemorySystem 管理记忆库读写与每回合的自动注入。
// st 为 nil 表示记忆库不可用（打开失败降级）：写返回错误、检索返回空，
// 进程不因记忆故障而中断。
type MemorySystem struct {
	st *store
}

// NewMemorySystem 打开记忆库（dataDir/memory.db）。
func NewMemorySystem(memoryDir string) *MemorySystem {
	dbPath := filepath.Join(memoryDir, "memory.db")
	st, err := openStore(dbPath)
	if err != nil {
		slog.Error("memory: open store failed, memory disabled", "dir", memoryDir, "error", err)
		return &MemorySystem{}
	}
	slog.Info("memory: store opened", "dir", memoryDir)
	return &MemorySystem{st: st}
}

// Close 关闭记忆库连接。进程常驻期间不需要调用；测试用它释放
// Windows 上的文件句柄，保证临时目录能被清理。
func (ms *MemorySystem) Close() {
	if ms.st != nil {
		ms.st.Close()
		ms.st = nil
	}
}

// SaveMemory 新建或覆盖一条记忆（同 id 覆盖保留语义）。
// name 经 slugify 落库为 id，title/body 遮蔽凭据后存储。
// filename 是编辑中的旧 id：非空且与新 id 不同时视为改名，
// 先存新条目再删旧条目（旧版把「改名」误判成「冲突」，此处修正）。
func (ms *MemorySystem) SaveMemory(filename, name, title, body string) (string, error) {
	if ms.st == nil {
		return "", ErrStoreUnavailable
	}
	id := slugify(name)
	if id == "" || id == "memory" {
		return "", os.ErrInvalid
	}
	title = textutil.RedactSecretPatterns(title)
	body = textutil.RedactSecretPatterns(body)
	if err := ms.st.Save(id, title, body); err != nil {
		return "", err
	}
	if filename != "" {
		if old := slugify(filename); old != id {
			if err := ms.st.Delete(old); err != nil {
				return id, err
			}
		}
	}
	return id, nil
}

// DeleteMemory 按 id 删除一条记忆。传 id 或带 .md 的旧展示名均可。
func (ms *MemorySystem) DeleteMemory(filename string) error {
	if ms.st == nil {
		return ErrStoreUnavailable
	}
	id := memoryID(filename)
	if id == "" || id == "memory" {
		return os.ErrInvalid
	}
	return ms.st.Delete(id)
}

// ListFiles 列出全部记忆（最近更新在前，UI 轮询用）。
func (ms *MemorySystem) ListFiles() []MemoryFile {
	if ms.st == nil {
		return nil
	}
	files, err := ms.st.List()
	if err != nil {
		slog.Warn("memory: list failed", "error", err)
		return nil
	}
	return files
}

// GetMemory 按名读取单条记忆（编辑用）。
func (ms *MemorySystem) GetMemory(filename string) (MemoryFile, bool) {
	if ms.st == nil {
		return MemoryFile{}, false
	}
	return ms.st.Get(memoryID(filename))
}

// ReadIndex 生成记忆索引文本（系统提示的记忆段）：
// 最近更新的前 maxIndex 条，每行「- id — title」，防提示随记忆数线性膨胀。
func (ms *MemorySystem) ReadIndex() string {
	files := ms.ListFiles()
	if len(files) > maxIndex {
		files = files[:maxIndex]
	}
	lines := make([]string, 0, len(files))
	for _, f := range files {
		lines = append(lines, fmt.Sprintf("- %s — %s", f.Filename, f.Title))
	}
	return strings.Join(lines, "\n")
}

// memoryID 把传入的记忆名（id 或带 .md 的旧展示名）归一成存储 id。
func memoryID(filename string) string {
	return slugify(filepath.Base(strings.TrimSuffix(filename, ".md")))
}

// slugify 把记忆名转成安全标识：委托共享的 textutil.Slugify
// （空名回退 "memory"，超长名截到 80 个 rune），与技能目录同套白名单。
func slugify(name string) string {
	return textutil.Slugify(name, "memory", 80)
}

// LoadMemories 每回合自动检索并组装 <relevant_memories> 注入块。
// 检索词只取最新一条用户消息（BM25 排序）；无命中返回空串——
// 无相关记忆时不注入任何噪音，模型无需「记得去查记忆」。
func (ms *MemorySystem) LoadMemories(ctx context.Context, messages []openai.ChatCompletionMessageParamUnion) string {
	if ms.st == nil {
		return ""
	}
	terms := searchTermsFromMessages(messages)
	if len(terms) == 0 {
		return ""
	}
	files, err := ms.st.Search(terms, maxInjected)
	if err != nil || len(files) == 0 {
		if err != nil {
			slog.Warn("memory: search failed", "error", err)
		}
		return ""
	}
	parts := []string{"<relevant_memories>"}
	for _, f := range files {
		parts = append(parts, fmt.Sprintf("## %s\n%s", f.Title, f.Body))
	}
	parts = append(parts, "</relevant_memories>")
	return strings.Join(parts, "\n\n")
}

// searchTermsFromMessages 只取最新一条用户消息，切成 BM25 检索词。
// 检索命中与否完全取决于当前输入：查不到就不注入，不回看更早的输入。
// Tokenize 返回词频 map，检索只需去重后的 key；排序保证结果可测。
func searchTermsFromMessages(messages []openai.ChatCompletionMessageParamUnion) []string {
	var text string
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].OfUser == nil {
			continue
		}
		text = messageText(messages[i])
		break
	}
	if text == "" {
		return nil
	}
	tokens := Tokenize(string(textutil.TruncateBytesUTF8([]byte(text), queryBudget)))
	terms := make([]string, 0, len(tokens))
	for term := range tokens {
		terms = append(terms, term)
	}
	sort.Strings(terms)
	return terms
}

// messageText 只从用户消息提取文本（assistant/tool 内容不进检索词）。
func messageText(m openai.ChatCompletionMessageParamUnion) string {
	if m.OfUser != nil {
		if s := m.OfUser.Content.OfString; s.Valid() {
			return s.Value
		}
	}
	return ""
}

// Tokenize 把文本切成词频 map，索引与检索共用同一分词口径：
//   - ASCII 字母/数字连续段取整词（统一小写）；
//   - 中文等 CJK 连续段切相邻二元组（bigram），孤立单字保留单字；
//   - 其余字符只作分隔符。
//
// 二元组能命中「数据库连接」与「连接数据库」这类邻近语序，
// 又不像逐字匹配那样噪音大。
func Tokenize(text string) map[string]int {
	freq := make(map[string]int)
	var word []rune // ASCII 字母数字段缓冲
	var cjk []rune  // CJK 段缓冲
	flushWord := func() {
		if len(word) > 0 {
			freq[strings.ToLower(string(word))]++
			word = word[:0]
		}
	}
	flushCJK := func() {
		switch len(cjk) {
		case 0:
		case 1:
			freq[string(cjk)]++ // 孤立单字保留单字
			cjk = cjk[:0]
		default:
			for i := 0; i+1 < len(cjk); i++ {
				freq[string(cjk[i:i+2])]++
			}
			cjk = cjk[:0]
		}
	}
	for _, r := range text {
		switch {
		case isWordRune(r):
			flushCJK()
			word = append(word, r)
		case isCJK(r):
			flushWord()
			cjk = append(cjk, r)
		default:
			flushWord()
			flushCJK()
		}
	}
	flushWord()
	flushCJK()
	return freq
}

// isWordRune 判断 ASCII 字母或数字。
func isWordRune(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
}

// isCJK 判断中文等表意文字（含日文假名与韩文）。
func isCJK(r rune) bool {
	return unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Hangul, r)
}
