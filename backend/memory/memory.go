package memory

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"

	logkit "desktop-agent/backend/logger"
	"desktop-agent/backend/textutil"
)

// ErrStoreUnavailable 记忆库不可用（打开失败降级）时所有写操作的统一错误。
var ErrStoreUnavailable = errors.New("memory store unavailable")

// ErrNotFound 按标题删除时记忆不存在。
var ErrNotFound = errors.New("memory not found")

// ErrDisabled 记忆功能被总开关关闭时，所有读写操作统一返回的错误。
var ErrDisabled = errors.New("memory is disabled in Settings")

// ErrLimitReached 新建记忆时记忆总条数已达上限；覆盖已有标题不受此限制。
var ErrLimitReached = errors.New("memory limit reached")

// ErrCapacityReached 全部记忆的总容量已达上限；所有记忆每轮都会全量注入，写入时必须守住容量。
var ErrCapacityReached = errors.New("memory capacity reached")

// 注入侧常量：系统提示索引上限与每条记忆的固定渲染开销估算。
const (
	maxIndex = 30 // 系统提示索引最多列 30 条，防提示随记忆数线性膨胀
	// entryOverheadBytes 估算单条记忆渲染开销：标题行、分隔符与转义余量。
	entryOverheadBytes = 64
)

// maxEntries 是记忆总条数上限，防无限增长拖垮检索与备份。
// 用变量而非常量仅为测试可收紧上限验证拒绝逻辑。
var maxEntries = 500

// maxMemoryBytes 是全部记忆渲染后的总容量上限（正文与标题字节 + 每条固定开销）。
// 所有记忆每轮都会全量注入，写入时守住容量可确保新记忆不会把旧记忆挤出上下文。
// 用变量而非常量仅为测试可收紧上限验证拒绝逻辑。
var maxMemoryBytes = 40 * 1024

// 写入侧上限：超限一律拒绝而不是截断，截断会让调用方以为原样保存成功。
// 标题进系统提示索引并作主键，按字符数计，正文按字节计。
const (
	maxTitleRunes = 100
	maxBodyBytes  = 32 * 1024
	// injectedBodyBudget 是注入对话时单条正文的上限（字节）：写入上限为 maxBodyBytes，
	// 边界标签转义膨胀后可能超出该值，注入时按此预算截断。
	injectedBodyBudget = maxBodyBytes
	// injectedTotalBudget 是整个 <relevant_memories> 块的字节上限（含标题、
	// 截断标记与包裹标签），防止标签转义膨胀突破注入预算。
	injectedTotalBudget = 56 * 1024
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
	Title string // 标题，兼作记忆标识
	Body  string // 正文（markdown）
}

// MemorySummary 是记忆列表的轻量条目：只含标题与正文开头摘要，
// 不把完整正文带进每 2 秒轮询快照；编辑时按标题经 GetMemory 读取正文。
type MemorySummary struct {
	Title   string // 标题，兼作记忆标识
	Preview string // 正文开头摘要（约 200 字符）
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

// NewMemorySystem 打开纯文件记忆库（dataDir/.memory/MEMORY.md，单文件按标题分节）。
func NewMemorySystem(memoryDir string, loggers ...*slog.Logger) *MemorySystem {
	log := logkit.Or(loggers...)
	st, err := openStore(memoryDir, log)
	if err != nil {
		log.Error("memory: open store failed, memory disabled", "dir", memoryDir, "error", err)
		return &MemorySystem{}
	}
	log.Info("memory: store opened", "dir", memoryDir)
	return &MemorySystem{st: st, log: log}
}

// Close 关闭记忆存储（进程退出时由 Shutdown 调用，测试用它统一释放生命周期）。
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

// SaveMemory 新建或覆盖一条记忆：标题即标识，同标题原地覆盖正文，文件顺序保持不变。
// 要换标题只能删旧建新，由调用方显式分两步完成。
// title/body 先遮蔽凭据再落盘，凭据形态不得进入记忆文件。
// 标题超过 maxTitleRunes 个字符、正文超过 maxBodyBytes 字节时返回错误，不写入。
func (ms *MemorySystem) SaveMemory(title, body string) error {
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
	if err := ms.st.save(title, body, maxEntries, maxMemoryBytes); err != nil {
		if errors.Is(err, ErrLimitReached) {
			return fmt.Errorf("%w：记忆数量已达上限（%d 条），请先删除不需要的记忆", ErrLimitReached, maxEntries)
		}
		if errors.Is(err, ErrCapacityReached) {
			return fmt.Errorf("%w：记忆总容量已达上限（%d KB），请合并或删除不需要的记忆", ErrCapacityReached, maxMemoryBytes/1024)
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

// ListEntries 列出全部记忆（文件顺序，含完整正文；内部/测试用）。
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

// ListSummaries 列出全部记忆的轻量摘要（文件顺序，UI 轮询用）。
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
// 文件顺序的前 maxIndex 条，每行「- title」，防提示随记忆数线性膨胀。
func (ms *MemorySystem) ReadIndex() string {
	titles := ms.listTitles(maxIndex)
	lines := make([]string, 0, len(titles))
	for _, title := range titles {
		lines = append(lines, "- "+escapeMemoryBoundaryTags(title))
	}
	return strings.Join(lines, "\n")
}

// listTitles 返回文件顺序的前 limit 条记忆标题（limit<=0 = 全部）。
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
// 标题查找忽略大小写与首尾空白，由 store.titleKey 统一处理。
func normTitle(title string) string {
	return textutil.RedactSecretPatterns(strings.TrimSpace(title))
}

// LoadMemories 组装每回合注入的 <relevant_memories> 块。
// 所有记忆与当前用户输入无关，按文件顺序全部注入，不再按关键词检索过滤。
// 标题与正文中的边界标签会被转义，总长度不超过 injectedTotalBudget
// （标签转义膨胀超出预算时按条目截断）。
func (ms *MemorySystem) LoadMemories() string {
	ms.mu.RLock()
	defer ms.mu.RUnlock()
	if ms.disabled || ms.st == nil {
		return ""
	}
	entries, err := ms.st.List()
	if err != nil {
		ms.logger().Warn("memory: list failed", "error", err)
		return ""
	}
	return renderMemoriesBlock(entries)
}

// renderMemoriesBlock 把记忆按文件顺序渲染为注入块；空列表返回空串。
func renderMemoriesBlock(entries []MemoryEntry) string {
	if len(entries) == 0 {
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
