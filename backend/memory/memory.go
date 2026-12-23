package memory

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	logkit "desktop-agent/backend/logger"
	"desktop-agent/backend/textutil"

	"github.com/openai/openai-go/v3"
)

// ErrStoreUnavailable 记忆库不可用（打开失败降级）时所有写操作的统一错误。
var ErrStoreUnavailable = errors.New("memory store unavailable")

// ErrNotFound 按标题删除时记忆不存在。
var ErrNotFound = errors.New("memory not found")

// ErrDisabled 记忆功能被总开关关闭时，所有读写操作统一返回的错误。
var ErrDisabled = errors.New("memory is disabled in Settings")

// ErrLimitReached 新建记忆时记忆总条数已达上限；覆盖已有标题不受此限制。
var ErrLimitReached = errors.New("memory limit reached")

// 注入侧常量：当前输入的字节预算、每回合注入上限与系统提示索引上限。
const (
	queryBudget = 2000
	maxInjected = 5  // 每回合最多注入 5 条，防长记忆挤爆上下文
	maxIndex    = 30 // 系统提示索引最多列 30 条，防提示随记忆数线性膨胀
)

// maxEntries 是记忆总条数上限，防无限增长拖垮检索与备份。
// 用变量而非常量仅为测试可收紧上限验证拒绝逻辑。
var maxEntries = 500

// 写入侧上限：超限一律拒绝而不是截断，截断会让调用方以为原样保存成功。
// 标题进系统提示索引并作主键，按字符数计，正文按字节计。
const (
	maxTitleRunes = 100
	maxBodyBytes  = 32 * 1024
	// injectedBodyBudget 是注入对话时单条正文的上限（字节）。自动注入每回合
	// 最多 maxInjected 条，不截断的话最坏会把 5 × 32KB 塞进每一轮请求。
	injectedBodyBudget = 2048
	// injectedTotalBudget 是整个 <relevant_memories> 块的字节上限（含标题、
	// 更新时间元信息、截断标记与包裹标签），防止多条记忆累计膨胀提示词。
	injectedTotalBudget = 8 * 1024
	// injectedTruncatedSuffix 标出被截断的正文，提示模型按标题读取完整内容。
	injectedTruncatedSuffix = "\n\n[truncated; call memory_read with this title for full content]"
)

// memoryBoundaryTagRe 匹配记忆正文/标题里试图伪造边界或注入提示的标签前缀。
// 只转义标签起始的 '<'，保留原可读文本，同时避免提前闭合 <relevant_memories>
// 或伪造 <system-reminder> 注入块。匹配大小写与标签内空白变体。
var memoryBoundaryTagRe = regexp.MustCompile(`(?i)<(\s*/?\s*(?:relevant_memories|system-reminder)\b)`)

// escapeMemoryBoundaryTags 把文本中的边界标签起始 '<' 转义为实体，
// 防止记忆内容破坏外层注入块结构。
func escapeMemoryBoundaryTags(text string) string {
	return memoryBoundaryTagRe.ReplaceAllString(text, "&lt;$1")
}

// MemoryEntry 是单条记忆（UI 展示与注入共用）。
type MemoryEntry struct {
	Title     string // 标题，兼作记忆标识
	Body      string // 正文（markdown）
	UpdatedAt int64  // 最近更新时间（Unix 秒），注入时展示给模型判断新鲜度
}

// MemorySummary 是记忆列表的轻量条目：只含标题与正文开头摘要，
// 不把完整正文带进每 2 秒轮询快照；编辑时按标题经 GetMemory 读取正文。
type MemorySummary struct {
	Title     string // 标题，兼作记忆标识
	Preview   string // 正文开头摘要（约 200 字符）
	UpdatedAt int64  // 最近更新时间（Unix 秒），列表展示与排序依据
}

// MemorySystem 管理记忆库读写与每回合的自动注入。
// st 为 nil 表示记忆库不可用（打开失败降级或 Close 之后）：写返回错误、检索返回空，进程不因记忆故障中断。
// st 由 mu 保护：主回合、UI、Shutdown 来自不同 goroutine，裸读写是数据竞争。
// 各读方法全程持读锁，Close 与 SetEnabled 持写锁，关闭/停用会等在途读写结束后生效。
type MemorySystem struct {
	mu       sync.RWMutex // 保护 st、disabled 及其在途的存储操作
	st       *store       // 记忆库；nil 表示不可用
	disabled bool         // 总开关关闭标记（零值 = 启用）；关闭后读写与注入全部短路
	log      *slog.Logger // 注入日志器
}

// SetEnabled 设置记忆功能总开关。关闭后写操作返回 ErrDisabled、读取与注入返回空值。
func (ms *MemorySystem) SetEnabled(enabled bool) {
	ms.mu.Lock()
	ms.disabled = !enabled
	ms.mu.Unlock()
}

// Enabled 报告记忆功能总开关是否开启。
func (ms *MemorySystem) Enabled() bool {
	ms.mu.RLock()
	defer ms.mu.RUnlock()
	return !ms.disabled
}

// logger 返回注入的日志器；未注入（或降级实例）回退默认日志器。
func (ms *MemorySystem) logger() *slog.Logger { return logkit.Or(ms.log) }

// NewMemorySystem 打开记忆库（dataDir/memory.db）。
func NewMemorySystem(memoryDir string, loggers ...*slog.Logger) *MemorySystem {
	log := logkit.Or(loggers...)
	dbPath := filepath.Join(memoryDir, "memory.db")
	st, err := openStore(dbPath, log)
	if err != nil {
		log.Error("memory: open store failed, memory disabled", "dir", memoryDir, "error", err)
		return &MemorySystem{}
	}
	log.Info("memory: store opened", "dir", memoryDir)
	return &MemorySystem{st: st, log: log}
}

// Close 关闭记忆库连接并释放数据库句柄（进程退出时由 Shutdown 调用，测试用它释放 Windows 文件句柄）。
// 等待在途读写结束后才关闭，关闭后写返回 ErrStoreUnavailable、读取返回空值，与打开失败的降级行为一致。
// 幂等，重复调用无副作用。
func (ms *MemorySystem) Close() {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if ms.st == nil {
		return
	}
	if err := ms.st.Close(); err != nil {
		ms.logger().Warn("memory: close failed", "error", err)
	}
	ms.st = nil
}

// SaveMemory 新建或覆盖一条记忆：标题即标识，同标题原地覆盖。
// 要换标题只能删旧建新，由调用方显式分两步完成。
// title/body 先遮蔽凭据再落库，凭据形态不得进入存储与倒排索引。
// 标题超过 maxTitleRunes 个字符、正文超过 maxBodyBytes 字节时返回错误，不写入。
func (ms *MemorySystem) SaveMemory(title, body string) error {
	return ms.SaveMemoryAt(title, body, 0)
}

// SaveMemoryAt 与 SaveMemory 相同，但允许指定更新时间（Unix 秒；<=0 使用当前时间）。
// 供备份恢复保留原始更新时间。
func (ms *MemorySystem) SaveMemoryAt(title, body string, updatedAt int64) error {
	ms.mu.RLock()
	defer ms.mu.RUnlock()
	if ms.disabled {
		return ErrDisabled
	}
	if ms.st == nil {
		return ErrStoreUnavailable
	}
	title, body = normTitle(title), textutil.RedactSecretPatterns(body)
	if title == "" {
		return os.ErrInvalid
	}
	// 标题是系统提示索引里的一行（「- 标题」），带换行会拆成多行，
	// 与提示词的其他内容混排。
	if strings.ContainsAny(title, "\r\n") {
		return errors.New("标题不能包含换行")
	}
	if n := utf8.RuneCountInString(title); n > maxTitleRunes {
		return fmt.Errorf("标题超过 %d 个字符（当前 %d 个），请缩短后再保存", maxTitleRunes, n)
	}
	if n := len(body); n > maxBodyBytes {
		return fmt.Errorf("记忆正文超过 %d KB（当前 %d KB）", maxBodyBytes/1024, (n+1023)/1024)
	}
	if err := ms.st.save(title, body, updatedAt, maxEntries); err != nil {
		if errors.Is(err, ErrLimitReached) {
			return fmt.Errorf("%w：记忆数量已达上限（%d 条），请先删除不需要的记忆", ErrLimitReached, maxEntries)
		}
		return err
	}
	return nil
}

// DeleteMemory 按标题删除一条记忆。标题不存在返回 ErrNotFound：
// 按标题定位时写错标题若静默报成功，被要求遗忘的内容会继续留存。
func (ms *MemorySystem) DeleteMemory(title string) error {
	ms.mu.RLock()
	defer ms.mu.RUnlock()
	if ms.disabled {
		return ErrDisabled
	}
	if ms.st == nil {
		return ErrStoreUnavailable
	}
	title = normTitle(title)
	if title == "" {
		return os.ErrInvalid
	}
	deleted, err := ms.st.Delete(title)
	if err != nil {
		return err
	}
	if !deleted {
		return fmt.Errorf("%w: %q", ErrNotFound, title)
	}
	return nil
}

// ListEntries 列出全部记忆（最近更新在前，含完整正文；内部/测试用）。
func (ms *MemorySystem) ListEntries() []MemoryEntry {
	ms.mu.RLock()
	defer ms.mu.RUnlock()
	if ms.disabled || ms.st == nil {
		return nil
	}
	entries, err := ms.st.List()
	if err != nil {
		ms.logger().Warn("memory: list failed", "error", err)
		return nil
	}
	return entries
}

// ListSummaries 列出全部记忆的轻量摘要（最近更新在前，UI 轮询用）。
// 只读取标题与正文开头，避免列表轮询把全部完整正文读入内存。
func (ms *MemorySystem) ListSummaries() []MemorySummary {
	ms.mu.RLock()
	defer ms.mu.RUnlock()
	if ms.disabled || ms.st == nil {
		return nil
	}
	entries, err := ms.st.ListSummaries()
	if err != nil {
		ms.logger().Warn("memory: list summaries failed", "error", err)
		return nil
	}
	return entries
}

// SearchMemories 按关键词全文搜索记忆（标题与正文，宽松 BM25，不做自动注入的
// 相关性下限过滤），返回按相关性降序的标题、正文摘要与更新时间。
// query 为空返回 nil；limit<=0 默认 10 条。供 memory_search 工具与 UI 搜索使用。
func (ms *MemorySystem) SearchMemories(query string, limit int) []MemorySummary {
	ms.mu.RLock()
	defer ms.mu.RUnlock()
	if ms.disabled || ms.st == nil {
		return nil
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return nil
	}
	if limit <= 0 {
		limit = 10
	}
	tokens := Tokenize(query)
	terms := make([]string, 0, len(tokens))
	for term := range tokens {
		terms = append(terms, term)
	}
	sort.Strings(terms)
	hits, err := ms.st.SearchSummaries(terms, limit)
	if err != nil {
		ms.logger().Warn("memory: search failed", "error", err)
		return nil
	}
	return hits
}

// LookupMemory 按标题返回记忆正文，供模型按需读取（memory_read 工具），标题不存在返回 false。
func (ms *MemorySystem) LookupMemory(title string) (string, bool) {
	e, ok := ms.GetMemory(title)
	return e.Body, ok
}

// GetMemory 按标题读取单条记忆（编辑用）。
func (ms *MemorySystem) GetMemory(title string) (MemoryEntry, bool) {
	ms.mu.RLock()
	defer ms.mu.RUnlock()
	if ms.disabled || ms.st == nil {
		return MemoryEntry{}, false
	}
	return ms.st.Get(normTitle(title))
}

// ReadIndex 生成记忆索引文本（系统提示的记忆段）：
// 最近更新的前 maxIndex 条，每行「- title」，防提示随记忆数线性膨胀。
func (ms *MemorySystem) ReadIndex() string {
	titles := ms.listTitles(maxIndex)
	lines := make([]string, 0, len(titles))
	for _, title := range titles {
		lines = append(lines, "- "+escapeMemoryBoundaryTags(title))
	}
	return strings.Join(lines, "\n")
}

// listTitles 返回最近更新的前 limit 条记忆标题（limit<=0 = 全部）。
func (ms *MemorySystem) listTitles(limit int) []string {
	ms.mu.RLock()
	defer ms.mu.RUnlock()
	if ms.disabled || ms.st == nil {
		return nil
	}
	titles, err := ms.st.Titles(limit)
	if err != nil {
		ms.logger().Warn("memory: list titles failed", "error", err)
		return nil
	}
	return titles
}

// normTitle 把标题归一成存储主键的写法：去首尾空白并遮蔽凭据。
// 保存、读取、删除都先过这一步，所以按原始标题也能定位到标题被遮蔽过的记忆。
// 大小写不敏感由存储主键的 NOCASE 排序规则保证，这里不处理。
func normTitle(title string) string {
	return textutil.RedactSecretPatterns(strings.TrimSpace(title))
}

// LoadMemories 每回合自动检索并组装 <relevant_memories> 注入块。
// 检索词只取最新一条用户消息（BM25 排序），无命中返回空串，不注入噪音。
// 块内带更新时间；标题与正文中的边界标签会被转义，总长度不超过 injectedTotalBudget。
func (ms *MemorySystem) LoadMemories(messages []openai.ChatCompletionMessageParamUnion) string {
	ms.mu.RLock()
	defer ms.mu.RUnlock()
	if ms.disabled || ms.st == nil {
		return ""
	}
	terms := searchTermsFromMessages(messages)
	if len(terms) == 0 {
		return ""
	}
	entries, err := ms.st.Search(terms, maxInjected)
	if err != nil || len(entries) == 0 {
		if err != nil {
			ms.logger().Warn("memory: search failed", "error", err)
		}
		return ""
	}
	const openTag, closeTag = "<relevant_memories>", "</relevant_memories>"
	// 预算按最终返回字符串计，先扣除首尾标签及其换行。
	used := len(openTag) + len(closeTag) + 2
	parts := make([]string, 0, len(entries))
	for _, e := range entries {
		sepLen := 0
		if len(parts) > 0 {
			sepLen = 2 // 条目间 "\n\n"
		}
		remaining := injectedTotalBudget - used - sepLen
		if remaining <= 0 {
			break
		}
		title := escapeMemoryBoundaryTags(e.Title)
		header := "## " + title + "\n"
		if e.UpdatedAt > 0 {
			header += "updated: " + time.Unix(e.UpdatedAt, 0).UTC().Format(time.RFC3339) + "\n"
		}
		if remaining <= len(header) {
			break
		}
		body := escapeMemoryBoundaryTags(e.Body)
		bodyLimit := injectedBodyBudget
		if room := remaining - len(header); bodyLimit > room {
			bodyLimit = room
		}
		truncated := false
		if len(body) > bodyLimit {
			// 需要留出截断标记的空间，再按剩余预算截断正文。
			roomWithMarker := remaining - len(header) - len(injectedTruncatedSuffix)
			if roomWithMarker <= 0 {
				break
			}
			if roomWithMarker < injectedBodyBudget {
				bodyLimit = roomWithMarker
			} else {
				bodyLimit = injectedBodyBudget
			}
			body = string(textutil.TruncateBytesUTF8([]byte(body), bodyLimit))
			truncated = true
		}
		entry := header + body
		if truncated {
			entry += injectedTruncatedSuffix
		}
		// 兜底校验，确保任何编码/长度边界都不会突破总预算。
		if len(entry) > remaining {
			break
		}
		parts = append(parts, entry)
		used += sepLen + len(entry)
	}
	if len(parts) == 0 {
		return ""
	}
	return openTag + "\n" + strings.Join(parts, "\n\n") + "\n" + closeTag
}

// searchTermsFromMessages 只取最新一条用户消息，切成 BM25 检索词。
// 检索命中与否完全取决于当前输入，查不到就不注入，不回看更早的输入。
// Tokenize 返回词频 map，检索只需去重后的 key，排序保证结果可测。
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

// messageText 只从用户消息提取文本（assistant/tool 内容不进检索词）；
// 兼容纯文本与图片/音频 content parts 中的文本部分。
func messageText(m openai.ChatCompletionMessageParamUnion) string {
	if m.OfUser == nil {
		return ""
	}
	if s := m.OfUser.Content.OfString; s.Valid() {
		return s.Value
	}
	var parts []string
	for _, p := range m.OfUser.Content.OfArrayOfContentParts {
		if p.OfText != nil && p.OfText.Text != "" {
			parts = append(parts, p.OfText.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// Tokenize 把文本切成词频 map，索引与检索共用同一分词口径：ASCII 字母数字
// 连续段取整词（统一小写），CJK 连续段切相邻二元组（bigram），孤立单字保留，
// 其余字符只作分隔符。二元组能命中邻近语序，又不像逐字匹配那样噪音大。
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
			freq[string(cjk)]++ // 孤立单字保留单字。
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
