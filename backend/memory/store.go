package memory

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"desktop-agent/backend/fileutil"
	logkit "desktop-agent/backend/logger"
)

// memoryFileName 是纯文件记忆库的唯一数据文件：全部记忆按标题分节存于此文件，
// 目录内该文件即权威数据，可直接用文本编辑器查看或修改，不维护数据库或索引。
const memoryFileName = "MEMORY.md"

// store 是纯文件记忆存储：单文件 MEMORY.md 内按 `## 标题` 分节保存全部记忆。
type store struct {
	dir string
	log *slog.Logger
	// writeMu 串行化进程内写操作，保证条数/总容量上限判定与整文件替换不会交错。
	// 原子写入（fileutil.WriteFile）让并发读取始终看到完整的旧文件或新文件。
	writeMu sync.Mutex
}

func (s *store) logger() *slog.Logger { return logkit.Or(s.log) }

// path 返回记忆文件路径。
func (s *store) path() string { return filepath.Join(s.dir, memoryFileName) }

// openStore 打开纯文件记忆目录；目录不存在时创建，并确认 MEMORY.md（若已存在）是普通文件。
func openStore(dir string, loggers ...*slog.Logger) (*store, error) {
	if err := fileutil.MkdirAll(dir); err != nil {
		return nil, fmt.Errorf("创建记忆目录失败: %w", err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("检查记忆目录失败: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("记忆目录不是目录: %s", dir)
	}
	s := &store{dir: dir, log: logkit.Or(loggers...)}
	if fileInfo, err := os.Lstat(s.path()); err == nil {
		if !fileInfo.Mode().IsRegular() {
			return nil, fmt.Errorf("记忆文件不是普通文件: %s", s.path())
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("检查记忆文件失败: %w", err)
	}
	return s, nil
}

// Close 关闭存储；纯文件存储不持有文件句柄，保留方法满足生命周期契约。
func (s *store) Close() error { return nil }

// titleKey 是标题的查找键：忽略大小写与首尾空白（支持 Unicode）。
func titleKey(title string) string {
	return strings.ToLower(strings.TrimSpace(title))
}

// wouldStartSection 判断一行是否会被解析为记忆分节标题（允许前面有若干反斜杠）。
func wouldStartSection(line string) bool {
	i := 0
	for i < len(line) && line[i] == '\\' {
		i++
	}
	return strings.HasPrefix(line[i:], "## ")
}

// escapeMemoryBody 把正文中以 `## ` 开头（含前置反斜杠）的行加一个反斜杠，
// 避免编辑后重新解析时被误认成新的记忆分节，同时保持正文可读。
func escapeMemoryBody(body string) string {
	if body == "" {
		return ""
	}
	lines := strings.Split(body, "\n")
	for i, line := range lines {
		if wouldStartSection(line) {
			lines[i] = "\\" + line
		}
	}
	return strings.Join(lines, "\n")
}

// unescapeMemoryBody 还原 escapeMemoryBody 的转义。
func unescapeMemoryBody(body string) string {
	if body == "" {
		return ""
	}
	lines := strings.Split(body, "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, "\\") && wouldStartSection(line[1:]) {
			lines[i] = line[1:]
		}
	}
	return strings.Join(lines, "\n")
}

type markdownLine struct {
	start int
	next  int
	text  string
}

// splitDocumentLines 记录每行在原文中的字节位置，供按原样截取正文。
func splitDocumentLines(text string) []markdownLine {
	var lines []markdownLine
	for start := 0; start < len(text); {
		idx := strings.IndexByte(text[start:], '\n')
		if idx < 0 {
			lines = append(lines, markdownLine{start: start, next: len(text), text: text[start:]})
			break
		}
		end := start + idx
		lines = append(lines, markdownLine{start: start, next: end + 1, text: text[start:end]})
		start = end + 1
	}
	return lines
}

// parseMemoryDocument 解析 MEMORY.md：按 `## 标题` 分节，其余内容为正文
// （去掉标题后固定的一行空行与写文件时固定追加的结尾空行）。
// 分节顺序即文件顺序，不存额外元数据。
func parseMemoryDocument(data []byte) []MemoryEntry {
	text := strings.TrimPrefix(string(data), "\xef\xbb\xbf")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	lines := splitDocumentLines(text)
	type heading struct {
		line  int
		start int
		title string
	}
	var headings []heading
	for i, line := range lines {
		if strings.HasPrefix(line.text, "## ") {
			headings = append(headings, heading{
				line:  i,
				start: line.start,
				title: strings.TrimSpace(line.text[3:]),
			})
		}
	}
	entries := make([]MemoryEntry, 0, len(headings))
	for i, h := range headings {
		if h.title == "" {
			continue
		}
		sectionEnd := len(text)
		if i+1 < len(headings) {
			sectionEnd = headings[i+1].start
		}
		cursor := lines[h.line].next
		// 跳过标题与正文之间的一个固定空行分隔符。
		if cursor < sectionEnd && text[cursor] == '\n' {
			cursor++
		}
		body := text[cursor:sectionEnd]
		// 每个分节写入时固定以两个换行结尾，读取时剥掉它们以还原原始正文。
		body = strings.TrimSuffix(body, "\n")
		body = strings.TrimSuffix(body, "\n")
		entries = append(entries, MemoryEntry{
			Title: h.title,
			Body:  unescapeMemoryBody(body),
		})
	}
	return entries
}

// renderMemoryDocument 把记忆渲染为单文件 MEMORY.md 的 canonical 文本。
func renderMemoryDocument(entries []MemoryEntry) []byte {
	if len(entries) == 0 {
		return nil
	}
	var b strings.Builder
	for _, e := range entries {
		b.WriteString("## ")
		b.WriteString(e.Title)
		b.WriteString("\n\n")
		b.WriteString(escapeMemoryBody(e.Body))
		b.WriteString("\n\n")
	}
	return []byte(b.String())
}

// entries 读取 MEMORY.md 并返回合并重名标题后的全部记忆（保持文件顺序）。
// 文件不存在视为空库；MEMORY.md 是符号链接或目录时返回错误，避免越界或误写。
func (s *store) entries() ([]MemoryEntry, error) {
	path := s.path()
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("记忆文件不是普通文件: %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	parsed := parseMemoryDocument(data)
	seen := make(map[string]bool, len(parsed))
	out := make([]MemoryEntry, 0, len(parsed))
	for _, e := range parsed {
		key := titleKey(e.Title)
		if seen[key] {
			s.logger().Warn("memory: duplicate title skipped", "title", e.Title, "file", memoryFileName)
			continue
		}
		seen[key] = true
		out = append(out, e)
	}
	return out, nil
}

// save 新建或覆盖一条记忆并原子重写 MEMORY.md。同标题原地覆盖正文，保持原有顺序；
// 新标题追加到文件末尾。maxEntries>0 时新建达到总条数上限返回 ErrLimitReached（覆盖不受限）；
// maxBytes>0 时全部记忆的估算渲染容量超过上限返回 ErrCapacityReached（覆盖时替换旧条目容量）。
func (s *store) save(title, body string, maxEntries, maxBytes int) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	entries, err := s.entries()
	if err != nil {
		return err
	}
	key := titleKey(title)
	existing := -1
	for i, e := range entries {
		if titleKey(e.Title) == key {
			existing = i
			break
		}
	}
	if maxEntries > 0 && existing < 0 && len(entries) >= maxEntries {
		return ErrLimitReached
	}
	if maxBytes > 0 {
		used := 0
		for i, e := range entries {
			if i == existing {
				continue
			}
			used += len(e.Title) + len(e.Body) + entryOverheadBytes
		}
		if used+len(title)+len(body)+entryOverheadBytes > maxBytes {
			return ErrCapacityReached
		}
	}

	entry := MemoryEntry{Title: title, Body: body}
	if existing >= 0 {
		entries[existing] = entry
	} else {
		entries = append(entries, entry)
	}
	return fileutil.WriteFile(s.path(), renderMemoryDocument(entries))
}

// Delete 按标题删除一条记忆并原子重写 MEMORY.md，返回是否确实删掉了条目。
// 删除最后一条后移除 MEMORY.md，让目录保持空库状态。
func (s *store) Delete(title string) (bool, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	entries, err := s.entries()
	if err != nil {
		return false, err
	}
	key := titleKey(title)
	kept := make([]MemoryEntry, 0, len(entries))
	deleted := false
	for _, e := range entries {
		if titleKey(e.Title) == key {
			deleted = true
			continue
		}
		kept = append(kept, e)
	}
	if !deleted {
		return false, nil
	}
	if len(kept) == 0 {
		if err := os.Remove(s.path()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
		return true, nil
	}
	if err := fileutil.WriteFile(s.path(), renderMemoryDocument(kept)); err != nil {
		return false, err
	}
	return true, nil
}

// List 返回全部记忆（文件顺序）。
func (s *store) List() ([]MemoryEntry, error) { return s.entries() }

// summaryChars 是列表摘要截取的字符数上限。
const summaryChars = 200

// truncateRunes 按字符数截断字符串（不破坏 UTF-8）。
func truncateRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// ListSummaries 返回全部记忆的轻量摘要（文件顺序）。
func (s *store) ListSummaries() ([]MemorySummary, error) {
	entries, err := s.entries()
	if err != nil {
		return nil, err
	}
	out := make([]MemorySummary, 0, len(entries))
	for _, e := range entries {
		out = append(out, MemorySummary{
			Title:   e.Title,
			Preview: truncateRunes(e.Body, summaryChars),
		})
	}
	return out, nil
}

// Titles 返回记忆标题（文件顺序；limit<=0 不限条数）。
func (s *store) Titles(limit int) ([]string, error) {
	entries, err := s.entries()
	if err != nil {
		return nil, err
	}
	if limit > 0 && len(entries) > limit {
		entries = entries[:limit]
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Title)
	}
	return out, nil
}

// Get 按标题读取单条记忆。
func (s *store) Get(title string) (MemoryEntry, bool) {
	entries, err := s.entries()
	if err != nil {
		s.logger().Warn("memory: list failed", "error", err)
		return MemoryEntry{}, false
	}
	key := titleKey(title)
	for _, e := range entries {
		if titleKey(e.Title) == key {
			return e, true
		}
	}
	return MemoryEntry{}, false
}
