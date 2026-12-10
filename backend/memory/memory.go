package memory

// 跨会话知识的持久化。三条路径：
//   - 读：LoadMemories 每轮选最多 5 条注入用户消息，系统提示常驻 MEMORY.md 索引；
//   - 显式写：主模型调 memory_write 工具（SaveMemory / DeleteMemory）当场落盘或删除；
//   - 后台写：ExtractMemories 定期从对话抽取、ConsolidateMemories 合并去重。
// 写入口全部由 opsMu 串行化；索引在批量写结束后统一重建一次。
// 显式写入成功的回合由 agent 跳过后台提取，避免旧快照覆盖或复活已删记忆。

import (
	"context"
	"desktop-agent/backend/fileutil"
	"desktop-agent/backend/textutil"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/shared"
)

// consolidateThreshold 触发记忆合并去重的最小记忆文件数。
const consolidateThreshold = 10

const (
	// 选择侧：注入最近几条用户消息、送给辅助 LLM 的字节预算
	selectionUserWindow = 3
	selectionBudget     = 2000
	// 提取侧：取最后几条**有文本的对话行**、送给辅助 LLM 的字节预算。
	// 按行而非按原始消息计数：工具密集的回合里 tool 消息会挤占窗口，
	// 把真正含用户偏好的 user/assistant 行挤出提取 prompt。
	extractionLineWindow = 10
	extractionBudget     = 4000
)

// jsonArrayNonGreedy 非贪婪匹配 JSON 数组（用于 selectRelevantMemories）。
var jsonArrayNonGreedy = regexp.MustCompile(`(?s)\[.*?\]`)

// jsonArrayGreedy 贪婪匹配 JSON 数组（用于 ExtractMemories/ConsolidateMemories）。
var jsonArrayGreedy = regexp.MustCompile(`(?s)\[.*\]`)

// MemoryFile 对应 .memory/ 目录下一个记忆文件的元数据和内容。
type MemoryFile struct {
	Filename    string // 文件名（如 user-preference-tabs.md）
	Name        string // 记忆名称（来自 frontmatter）
	Description string // 记忆描述（来自 frontmatter）
	Body        string // 记忆正文（markdown）

	// raw 是原始文件全文（含 frontmatter）：供 LoadMemories 注入
	// <relevant_memories> 块，复用选择阶段的读盘结果，不导出。
	raw string
}

// MemoryItem 是 LLM 返回的记忆提取/合并结果的 JSON 结构。
type MemoryItem struct {
	Name        string `json:"name"`        // 短 kebab-case 标识符
	Description string `json:"description"` // 一行摘要
	Body        string `json:"body"`        // 完整内容（markdown）
}

// MemorySystem 管理记忆文件的读写、索引和 LLM 交互。
type MemorySystem struct {
	memoryDir   string // .memory/ 目录路径
	memoryIndex string // .memory/MEMORY.md 索引文件路径

	// opsMu 串行化复合文件操作（ConsolidateMemories 的快照-移动-写回、
	// SaveMemory 的写+删旧+重建索引、ExtractMemories 的读+写回）：
	// 主回合、cron 子代理与 UI 编辑并发操作时防止记忆丢失或重复。
	opsMu sync.Mutex

	mu     sync.RWMutex  // 保护 client/model：配置热切换与回合内记忆调用并发
	client openai.Client // LLM 客户端（用于记忆选择/提取/合并）
	model  string        // 当前选中模型名

	// metaMu 保护 meta 元数据缓存（文件名 → 元数据，不含正文）：
	// UI 轮询的 ListFiles 只读缓存，不逐文件落盘；缓存由启动扫描建立，
	// 写/删路径经 rebuildIndex 同步刷新，正文编辑时经 GetMemory 按需读取。
	metaMu sync.RWMutex
	meta   map[string]MemoryFile
}

// NewMemorySystem 创建 MemorySystem 并确保目录存在。
// 启动时扫描 .memory/ 重建元数据缓存与 MEMORY.md 索引：
// 手工放入的记忆文件重启后也能进入索引。
func NewMemorySystem(memoryDir, memoryIndex string, client openai.Client, model string) *MemorySystem {
	_ = fileutil.MkdirAll(memoryDir)
	ms := &MemorySystem{
		memoryDir:   memoryDir,
		memoryIndex: memoryIndex,
		client:      client,
		model:       model,
		meta:        map[string]MemoryFile{},
	}
	ms.rebuildIndex()
	return ms
}

// SetLLM 同步当前选中模型的客户端与模型名（配置热切换时调用）。
// 记忆选择/提取/合并都是辅助 LLM 调用，必须跟随用户切换的模型与供应商，
// 否则切到另一个供应商后记忆链路仍在打旧端点。
func (ms *MemorySystem) SetLLM(client openai.Client, model string) {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	ms.client, ms.model = client, model
}

// llm 返回一致的 (客户端, 模型名) 快照。
func (ms *MemorySystem) llm() (openai.Client, string) {
	ms.mu.RLock()
	defer ms.mu.RUnlock()
	return ms.client, ms.model
}

// slugify 把记忆名称转成安全的文件名：委托共享的 textutil.Slugify
// （空名回退 "memory"，超长名截到 80 个 rune），安全语义与技能目录一致。
func slugify(name string) string {
	return textutil.Slugify(name, "memory", 80)
}

// WriteMemoryFile 写入一个记忆文件，返回文件路径；写失败返回空串。
// 不含索引重建：调用方需持有 opsMu，并在批量写入结束后统一调用
// rebuildIndex——循环内逐条重建会把 N 条记忆放大成 N 次全量扫描。
func (ms *MemorySystem) WriteMemoryFile(name, description, body string) string {
	slug := slugify(name)
	filename := slug + ".md"
	path := filepath.Join(ms.memoryDir, filename)
	content := memoryFileContent(name, description, body)
	if err := fileutil.WriteFile(path, []byte(content)); err != nil {
		slog.Warn("memory: write file failed", "name", name, "error", err)
		return ""
	}
	return path
}

// memoryFileContent 组装记忆文件内容：frontmatter（name/description
// 两值消毒防结构破坏）+ 空行 + 正文。
func memoryFileContent(name, description, body string) string {
	return fmt.Sprintf("---\nname: %s\ndescription: %s\n---\n\n%s\n",
		textutil.SanitizeFrontmatterValue(name), textutil.SanitizeFrontmatterValue(description), body)
}

// rebuildIndex 重建 MEMORY.md 索引文件，并同步元数据缓存
// （一次扫描两用：轮询侧 ListFiles 只读缓存，不再逐文件落盘）。
func (ms *MemorySystem) rebuildIndex() {
	files := ms.listMemoryFiles()

	var lines []string
	for _, f := range files {
		// 描述缺失时用正文首行兜底（仅索引展示；元数据保持真实值）
		desc := f.Description
		if desc == "" {
			desc = firstLine(f.Body, 80)
		}
		lines = append(lines, fmt.Sprintf("- [%s](%s) — %s", f.Name, f.Filename, desc))
	}

	var content string
	if len(lines) > 0 {
		content = strings.Join(lines, "\n") + "\n"
	}
	if err := fileutil.WriteFile(ms.memoryIndex, []byte(content)); err != nil {
		slog.Warn("memory: index rebuild failed", "error", err)
	}

	meta := make(map[string]MemoryFile, len(files))
	for _, f := range files {
		meta[f.Filename] = MemoryFile{
			Filename:    f.Filename,
			Name:        f.Name,
			Description: f.Description,
		}
	}
	ms.metaMu.Lock()
	ms.meta = meta
	ms.metaMu.Unlock()
}

// getMetaOr 从 frontmatter 元数据中取值，不存在时返回 fallback。
func getMetaOr(m map[string]string, key, fallback string) string {
	if v, ok := m[key]; ok && v != "" {
		return v
	}
	return fallback
}

// firstLine 取字符串首行，按字节上限截断。
// 截断走 utf8Truncate 回退到合法 UTF-8 边界：
// 中文等多字节字符不在字节中间截断，不产生乱码尾部。
func firstLine(s string, max int) string {
	line := s
	if idx := strings.Index(s, "\n"); idx >= 0 {
		line = s[:idx]
	}
	return utf8Truncate(line, max)
}

// utf8Truncate 按字节上限截断字符串，切到多字节字符中间时回退到
// 合法 UTF-8 边界：中文等多字节字符场景不产生乱码尾部。
func utf8Truncate(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	s = s[:maxBytes]
	for len(s) > 0 {
		r, size := utf8.DecodeLastRuneInString(s)
		if r != utf8.RuneError || size != 1 {
			break // 末尾已是完整 rune
		}
		s = s[:len(s)-1] // 末尾是不完整序列：回退一字节
	}
	return s
}

// utf8Tail 保留字符串尾部最多 maxBytes 字节，并向前退到完整 rune 边界。
// 与 utf8Truncate（保留头部）对称：提取侧预算不足时应丢最早的对话，
// 而不是把刚发生的用户偏好截掉。
func utf8Tail(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	s = s[len(s)-maxBytes:]
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		if r != utf8.RuneError || size != 1 {
			break // 开头已是完整 rune
		}
		s = s[1:] // 开头是续字节：向后退一字节到完整边界
	}
	return s
}

// ReadIndex 读取 MEMORY.md 索引文件内容（系统提示的记忆目录段）。
func (ms *MemorySystem) ReadIndex() string {
	data, err := os.ReadFile(ms.memoryIndex)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// parseMemoryFile 读取并解析一个记忆文件：读盘 → 解析 frontmatter →
// 构造 MemoryFile（含正文 Body 与原始全文 raw）；读盘失败返回 false。
func parseMemoryFile(path, filename string) (MemoryFile, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return MemoryFile{}, false
	}
	raw := string(data)
	meta, body := textutil.ParseFrontmatter(raw)
	stem := strings.TrimSuffix(filename, ".md")
	return MemoryFile{
		Filename:    filename,
		Name:        getMetaOr(meta, "name", stem),
		Description: getMetaOr(meta, "description", ""),
		Body:        body,
		raw:         raw,
	}, true
}

// ListFiles 列出所有记忆文件的元数据（按文件名排序，UI 轮询展示用）。
// 只读内存元数据缓存，不逐文件落盘——每 2 秒的轮询不再产生 N 次磁盘读；
// 缓存由启动扫描建立、写/删路径经 rebuildIndex 同步刷新。
func (ms *MemorySystem) ListFiles() []MemoryFile {
	ms.metaMu.RLock()
	defer ms.metaMu.RUnlock()
	out := make([]MemoryFile, 0, len(ms.meta))
	for _, f := range ms.meta {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Filename < out[j].Filename })
	return out
}

// GetMemory 按文件名读取单个记忆文件的完整内容（编辑用）；不存在返回 false。
// 只读目标文件，不再为找一个文件扫描全部记忆。
func (ms *MemorySystem) GetMemory(filename string) (MemoryFile, bool) {
	clean := filepath.Base(filename)
	if clean == "" || clean == "MEMORY.md" || !strings.HasSuffix(clean, ".md") {
		return MemoryFile{}, false
	}
	return parseMemoryFile(filepath.Join(ms.memoryDir, clean), clean)
}

// SaveMemory 新建或覆盖一个记忆文件，并重建索引。
// filename 为空表示新建（按 name 生成 slug 文件名）；非空表示编辑既有文件。
// 仅当编辑且改名导致 slug 变化时删除旧文件，避免残留。文件名经 slugify /
// filepath.Base 双重校验，防止任意路径写逃出 .memory/。
// 编辑改名撞上既有记忆时返回冲突错误，拒绝静默覆盖（否则被撞记忆永久丢失）。
func (ms *MemorySystem) SaveMemory(filename, name, description, body string) (string, error) {
	// 写 + 删旧 + 重建索引是复合操作：与主回合/CRON 的记忆操作整段互斥
	ms.opsMu.Lock()
	defer ms.opsMu.Unlock()

	target := slugify(name) + ".md"
	// 编辑既有记忆且 name 变化导致 slug 不同：先预检冲突、写完再删旧文件。
	renamed := filename != "" && filepath.Base(filename) != target
	if renamed {
		if _, err := os.Stat(filepath.Join(ms.memoryDir, target)); err == nil {
			return "", fmt.Errorf("记忆 %s 已存在，改名冲突", target)
		}
	}
	path := filepath.Join(ms.memoryDir, target)
	content := memoryFileContent(name, description, body)
	if err := fileutil.WriteFile(path, []byte(content)); err != nil {
		return "", err
	}
	if renamed {
		old := filepath.Join(ms.memoryDir, filepath.Base(filename))
		if filepath.Base(filename) != "MEMORY.md" {
			_ = os.Remove(old)
		}
	}
	ms.rebuildIndex()
	return target, nil
}

// DeleteMemory 删除一个记忆文件并重建索引；文件名非法或不存在返回错误。
func (ms *MemorySystem) DeleteMemory(filename string) error {
	// 删除 + 重建索引是复合操作：与 Consolidate/SaveMemory 互斥
	ms.opsMu.Lock()
	defer ms.opsMu.Unlock()

	clean := filepath.Base(filename)
	if clean == "" || clean == "MEMORY.md" || !strings.HasSuffix(clean, ".md") {
		return os.ErrInvalid
	}
	path := filepath.Join(ms.memoryDir, clean)
	if _, err := os.Stat(path); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	ms.rebuildIndex()
	return nil
}

// memoryNames 列出 .memory/ 下全部记忆文件名（跳过子目录、MEMORY.md 索引
// 与非 .md 文件），按文件名排序。rebuildIndex 与 listMemoryFiles 共用。
func (ms *MemorySystem) memoryNames() []string {
	entries, err := os.ReadDir(ms.memoryDir)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() || e.Name() == "MEMORY.md" || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names
}

// listMemoryFiles 列出所有记忆文件（按文件名排序）。
func (ms *MemorySystem) listMemoryFiles() []MemoryFile {
	names := ms.memoryNames()
	var result []MemoryFile
	for _, name := range names {
		if f, ok := parseMemoryFile(filepath.Join(ms.memoryDir, name), name); ok {
			result = append(result, f)
		}
	}
	return result
}

// callLLM 发起一次辅助 LLM 调用（记忆选择/提取/合并共用）：
// 取当前模型的客户端快照，抑制推理输出，返回 (回复文本, 是否成功)。
// 空 choices 防御：异常端点返回 200 + 空 choices 时不得 panic，
// 返回 false 由调用方走各自回退。
func (ms *MemorySystem) callLLM(ctx context.Context, prompt string, maxTokens int64) (string, bool) {
	client, model := ms.llm()
	resp, err := client.Chat.Completions.New(ctx, openai.ChatCompletionNewParams{
		Model: openai.ChatModel(model),
		Messages: []openai.ChatCompletionMessageParamUnion{
			openai.UserMessage(prompt),
		},
		MaxTokens:       openai.Int(maxTokens),
		ReasoningEffort: shared.ReasoningEffortNone,
	},
		option.WithJSONSet("reasoning_effort", "none"),
		option.WithJSONSet("chat_template_kwargs", map[string]interface{}{
			"enable_thinking": false,
		}),
	)
	if err != nil || len(resp.Choices) == 0 {
		return "", false
	}
	return strings.TrimSpace(resp.Choices[0].Message.Content), true
}

// recentUserText 收集消息中全部非空用户消息文本（时间正序），
// 只保留最近 3 条。
func recentUserText(messages []openai.ChatCompletionMessageParamUnion) []string {
	var texts []string
	for _, m := range messages {
		if m.OfUser == nil {
			continue
		}
		if text := messageText(m); text != "" {
			texts = append(texts, text)
		}
	}
	if len(texts) > selectionUserWindow {
		texts = texts[len(texts)-selectionUserWindow:]
	}
	return texts
}

// keywordFallback 关键词匹配兜底：近期对话中超过 3 字符的词命中
// 记忆名称或描述即选中（大小写不敏感），最多选 maxItems 条。
func keywordFallback(files []MemoryFile, recent string, maxItems int) []MemoryFile {
	var keywords []string
	for _, w := range strings.Fields(recent) {
		if len(w) > 3 {
			keywords = append(keywords, strings.ToLower(w))
		}
	}
	var selected []MemoryFile
	for _, f := range files {
		haystack := strings.ToLower(f.Name + " " + f.Description)
		for _, kw := range keywords {
			if strings.Contains(haystack, kw) {
				selected = append(selected, f)
				if len(selected) >= maxItems {
					return selected
				}
				break
			}
		}
	}
	return selected
}

// selectRelevantMemories 用 LLM 选择与当前对话相关的记忆，回退关键词匹配。
// ctx 取消时 LLM 调用失败，自然走关键词兜底。
// 返回选中的记忆文件（含正文），LoadMemories 直接注入，不再二次读盘。
func (ms *MemorySystem) selectRelevantMemories(ctx context.Context, messages []openai.ChatCompletionMessageParamUnion, maxItems int) []MemoryFile {
	files := ms.listMemoryFiles()
	if len(files) == 0 {
		return nil
	}

	recent := utf8Truncate(strings.Join(recentUserText(messages), " "), selectionBudget)
	if strings.TrimSpace(recent) == "" {
		return nil
	}

	var catalogLines []string
	for i, f := range files {
		catalogLines = append(catalogLines, fmt.Sprintf("%d: %s — %s", i, f.Name, f.Description))
	}
	catalog := strings.Join(catalogLines, "\n")

	prompt := "Given the recent conversation and the memory catalog below, " +
		"select the indices of memories that are clearly relevant. " +
		"Return ONLY a JSON array of integers, e.g. [0, 3]. " +
		"If none are relevant, return [].\n\n" +
		"Recent conversation:\n" + recent + "\n\n" +
		"Memory catalog:\n" + catalog

	if text, ok := ms.callLLM(ctx, prompt, 200); ok {
		if match := jsonArrayNonGreedy.FindString(text); match != "" {
			var indices []int
			if json.Unmarshal([]byte(match), &indices) == nil {
				var selected []MemoryFile
				seen := make(map[int]bool)
				for _, idx := range indices {
					// LLM 可能返回重复索引：去重，避免同一记忆重复注入
					if seen[idx] {
						continue
					}
					seen[idx] = true
					if idx >= 0 && idx < len(files) {
						selected = append(selected, files[idx])
						if len(selected) >= maxItems {
							break
						}
					}
				}
				return selected
			}
		}
	}

	// 回退：关键词匹配
	return keywordFallback(files, recent, maxItems)
}

// loadMemories 组装 <relevant_memories> 块（ctx 取消时为空）。
// 记忆正文已在选择阶段读出（raw），此处直接拼接，不再二次读盘。
func (ms *MemorySystem) LoadMemories(ctx context.Context, messages []openai.ChatCompletionMessageParamUnion) string {
	selected := ms.selectRelevantMemories(ctx, messages, 5)
	if len(selected) == 0 {
		return ""
	}
	parts := []string{"<relevant_memories>"}
	for _, f := range selected {
		if f.raw != "" {
			parts = append(parts, f.raw)
		}
	}
	parts = append(parts, "</relevant_memories>")
	return strings.Join(parts, "\n\n")
}

// ExtractMemories 从对话中提取记忆并写入文件（ctx 取消时 LLM 调用失败即返回）。
func (ms *MemorySystem) ExtractMemories(ctx context.Context, messages []openai.ChatCompletionMessageParamUnion) {
	// 读现有记忆 + 写回是复合操作：与 Consolidate/UI 编辑整段互斥
	ms.opsMu.Lock()
	defer ms.opsMu.Unlock()

	lines := dialogueLines(messages)
	if len(lines) > extractionLineWindow {
		lines = lines[len(lines)-extractionLineWindow:]
	}
	dialogue := strings.Join(lines, "\n")
	if strings.TrimSpace(dialogue) == "" {
		return
	}

	existing := ms.listMemoryFiles()
	existingDesc := "(none)"
	if len(existing) > 0 {
		var lines []string
		for _, m := range existing {
			lines = append(lines, fmt.Sprintf("- %s: %s", m.Name, m.Description))
		}
		existingDesc = strings.Join(lines, "\n")
	}

	// 对话原文可能含用户贴出的 API Key / token：送进辅助 LLM 之前先遮蔽，
	// 否则密钥会被写进记忆文件并永久保存在数据目录。
	// 预算不足时保留**最近**的对话：记忆提取看重刚发生的偏好，
	// 用保留头部的截断会把它们先丢掉。截断可能从半行开始，LLM 可容忍。
	dialogue = textutil.RedactSecretPatterns(utf8Tail(dialogue, extractionBudget))

	prompt := "Extract user preferences, constraints, or project facts from this dialogue.\n" +
		"Return a JSON array. Each item: {name, description, body}.\n" +
		"- name: short kebab-case identifier (e.g. 'user-preference-tabs')\n" +
		"- description: one-line summary for index lookup\n" +
		"- body: full detail in markdown\n" +
		"Never store credentials, API keys, tokens, passwords, or transient debugging state.\n" +
		"If nothing new or already covered by existing memories, return [].\n\n" +
		"Existing memories:\n" + existingDesc + "\n\n" +
		"Dialogue:\n" + dialogue

	text, ok := ms.callLLM(ctx, prompt, 800)
	if !ok {
		return
	}
	items, ok := parseMemoryItems(text)
	if !ok {
		return
	}
	count := ms.writeMemoryItems(items)
	// 批量写入结束后统一重建一次索引（循环内逐条重建是 O(N²) 读盘）
	ms.rebuildIndex()
	if count > 0 {
		slog.Info("memory: new memories extracted", "count", count)
	}
}

// parseMemoryItems 从 LLM 输出中解析记忆条目数组；无法解析时 ok=false。
func parseMemoryItems(text string) ([]MemoryItem, bool) {
	match := jsonArrayGreedy.FindString(text)
	if match == "" {
		return nil, false
	}
	var items []MemoryItem
	if json.Unmarshal([]byte(match), &items) != nil {
		return nil, false
	}
	return items, true
}

// writeMemoryItems 规范化并写入一批记忆条目，返回成功写入数：
// name 空回退时间戳名，Description 与 Body 均非空才写。
// 调用方需持有 opsMu，并在批次结束后统一重建索引。
func (ms *MemorySystem) writeMemoryItems(items []MemoryItem) int {
	count := 0
	for _, mem := range items {
		name := mem.Name
		if name == "" {
			name = fmt.Sprintf("memory_%d", time.Now().Unix())
		}
		if mem.Description != "" && mem.Body != "" {
			// 生成内容二次遮蔽：模型可能在 JSON 里复述被要求忽略的凭据。
			// ExtractMemories 与 ConsolidateMemories 都经此路径落盘。
			if path := ms.WriteMemoryFile(name,
				textutil.RedactSecretPatterns(mem.Description),
				textutil.RedactSecretPatterns(mem.Body)); path != "" {
				count++
			}
		}
	}
	return count
}

// ConsolidateMemories 用 LLM 合并去重记忆（≥阈值时触发；ctx 取消时跳过，不清空旧数据）。
func (ms *MemorySystem) ConsolidateMemories(ctx context.Context) {
	// 快照-移动-写回是复合操作：与主回合/UI 的并发记忆操作整段互斥，
	// 防止移动窗口内的并发写导致记忆丢失或重复
	ms.opsMu.Lock()
	defer ms.opsMu.Unlock()

	files := ms.listMemoryFiles()
	if len(files) < consolidateThreshold {
		return
	}

	var blocks []string
	for _, f := range files {
		blocks = append(blocks, fmt.Sprintf("## %s\nname: %s\ndescription: %s\n%s",
			f.Filename, f.Name, f.Description, f.Body))
	}
	catalog := utf8Truncate(strings.Join(blocks, "\n\n"), 16000)

	prompt := "Consolidate the following memory files. Rules:\n" +
		"1. Merge duplicates into one\n" +
		"2. Remove outdated/contradicted memories\n" +
		"3. Keep the total under 30 memories\n" +
		"4. Preserve important user preferences above all\n" +
		"Return a JSON array. Each item: {name, description, body}.\n\n" +
		catalog

	text, ok := ms.callLLM(ctx, prompt, 3000)
	if !ok {
		return
	}
	items, ok := parseMemoryItems(text)
	if !ok {
		return
	}
	// 空数组 = 提取失败信号（模型输出空/无有效条目），不是「应清空全部记忆」
	// 的指令——先移后写的全量重建在此直接中止，避免记忆被永久清空。
	if len(items) == 0 {
		return
	}

	// 旧内存文件移入带时间戳的备份目录（rename 快且天然保留恢复路径），
	// 而非直接删除：LLM 输出幻觉/写回失败时旧记忆可找回。
	backupDir := filepath.Join(ms.memoryDir, ".backup", fmt.Sprint(time.Now().Unix()))
	moved := 0
	entries, _ := os.ReadDir(ms.memoryDir)
	for _, e := range entries {
		if e.IsDir() || e.Name() == "MEMORY.md" {
			continue
		}
		if strings.HasSuffix(e.Name(), ".md") {
			if fileutil.MkdirAll(backupDir) != nil {
				return // 备份目录建不起来：保守中止，不清空
			}
			if os.Rename(filepath.Join(ms.memoryDir, e.Name()), filepath.Join(backupDir, e.Name())) == nil {
				moved++
			}
		}
	}

	ms.writeMemoryItems(items)
	// 批量写入结束后统一重建一次索引（先移后写的全量重建同样避免
	// 循环内逐条重建）
	ms.rebuildIndex()

	slog.Info("memory: consolidated",
		"before", len(files), "after", len(items), "backup", backupDir, "moved", moved)
}

// messageRole 返回消息的角色字符串（user/assistant/system/tool）。
func messageRole(m openai.ChatCompletionMessageParamUnion) string {
	switch {
	case m.OfUser != nil:
		return "user"
	case m.OfAssistant != nil:
		return "assistant"
	case m.OfSystem != nil:
		return "system"
	case m.OfTool != nil:
		return "tool"
	}
	return "?"
}

// dialogueLines 把消息历史转成 "role: text" 对话行，跳过无文本的消息。
// tool 消息刻意不送进辅助 LLM：工具输出可能很长且含主机信息，送进去
// 只会挤兑预算；它们也不占用提取窗口配额——窗口按有效对话行计。
func dialogueLines(messages []openai.ChatCompletionMessageParamUnion) []string {
	var lines []string
	for _, m := range messages {
		content := messageText(m)
		if strings.TrimSpace(content) == "" {
			continue
		}
		lines = append(lines, messageRole(m)+": "+content)
	}
	return lines
}

// messageText 只从 user/assistant 提取文本（tool 内容不进辅助 LLM）。
func messageText(m openai.ChatCompletionMessageParamUnion) string {
	if m.OfUser != nil {
		if s := m.OfUser.Content.OfString; s.Valid() {
			return s.Value
		}
		return ""
	}
	if m.OfAssistant != nil {
		if s := m.OfAssistant.Content.OfString; s.Valid() {
			return s.Value
		}
		return ""
	}
	return ""
}
