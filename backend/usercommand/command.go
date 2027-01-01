// Package usercommand 管理用户自定义斜杠命令目录（dataDir/commands/*.md）。
// 每个 Markdown 文件以 YAML 风格 frontmatter 声明 name / description / argument-hint，
// 正文为斜杠命令展开后的提示词模板。
package usercommand

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"desktop-agent/backend/errcode"
	"desktop-agent/backend/fileutil"
)

const (
	// maxCommandFileSize 是单个命令文件的读取上限。
	maxCommandFileSize = 1 << 20 // 1MB
	// maxCommandNameLen 是命令名最大长度。
	maxCommandNameLen = 64
)

// Command 是用户自定义斜杠命令。
type Command struct {
	Name         string
	Description  string
	ArgumentHint string
	// Body 是去除 frontmatter 后的正文模板（展开时使用）。
	Body string
	// Content 是磁盘上的完整文件内容（含 frontmatter）。
	Content string
}

// Info 是命令的只读元信息（UI 展示与补全用）。
type Info struct {
	Name         string
	Description  string
	ArgumentHint string
}

// SlashCommandInfo 是用户自定义斜杠命令快照元信息。
type SlashCommandInfo struct {
	Name        string
	Description string
}

// Catalog 是用户命令目录的只读/写入入口。
// 所有可变状态都在磁盘上，结构体本身只保存目录与日志器。
type Catalog struct {
	dir string
	log *slog.Logger
}

// NewCatalog 创建用户命令目录视图；dir 通常为 dataDir/commands。
func NewCatalog(dir string, loggers ...*slog.Logger) *Catalog {
	log := slog.Default()
	for _, l := range loggers {
		if l != nil {
			log = l
			break
		}
	}
	return &Catalog{dir: dir, log: log}
}

// List 扫描目录下的 *.md 命令文件并按 Name 排序返回。
// 非法名称、重名、损坏 frontmatter 或超限文件会被跳过并记录警告。
func (c *Catalog) List() []Command {
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		if !os.IsNotExist(err) {
			c.log.Warn("读取用户命令目录失败", "dir", c.dir, "error", err)
		}
		return nil
	}

	seen := map[string]string{}
	var out []Command
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || strings.HasPrefix(name, ".") ||
			!strings.EqualFold(filepath.Ext(name), ".md") {
			continue
		}
		path := filepath.Join(c.dir, name)
		st, err := os.Lstat(path)
		if err != nil || !st.Mode().IsRegular() {
			continue
		}

		data, err := readFileLimited(path, maxCommandFileSize)
		if err != nil {
			c.log.Warn("跳过无法读取的用户命令", "file", name, "error", err)
			continue
		}
		doc, err := parseMarkdownDoc(string(data))
		if err != nil {
			c.log.Warn("跳过 frontmatter 损坏的用户命令", "file", name, "error", err)
			continue
		}

		cmdName := strings.TrimSpace(doc.frontmatter["name"])
		if cmdName == "" {
			cmdName = strings.TrimSuffix(name, filepath.Ext(name))
		}
		if !validCommandName(cmdName) {
			c.log.Warn("跳过名称非法的用户命令", "file", name, "name", cmdName)
			continue
		}
		if prev, dup := seen[cmdName]; dup {
			c.log.Warn("跳过重名的用户命令", "file", name, "name", cmdName, "previous", prev)
			continue
		}
		seen[cmdName] = name

		out = append(out, Command{
			Name:         cmdName,
			Description:  strings.TrimSpace(doc.frontmatter["description"]),
			ArgumentHint: strings.TrimSpace(doc.frontmatter["argument-hint"]),
			Body:         doc.body,
			Content:      string(data),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Get 按名称查找命令。
func (c *Catalog) Get(name string) (Command, bool) {
	for _, cmd := range c.List() {
		if cmd.Name == name {
			return cmd, true
		}
	}
	return Command{}, false
}

// Infos 返回命令元信息列表（按 Name 排序）。
func (c *Catalog) Infos() []Info {
	cmds := c.List()
	out := make([]Info, 0, len(cmds))
	for _, cmd := range cmds {
		out = append(out, Info{
			Name:         cmd.Name,
			Description:  cmd.Description,
			ArgumentHint: cmd.ArgumentHint,
		})
	}
	return out
}

// Save 校验并保存命令文件。
// 新建时 srcName 为空；编辑时 srcName 为旧命令名，若 frontmatter.name 改变则先写新文件再删除旧文件。
// 写入失败不会破坏旧文件。
func (c *Catalog) Save(srcName, content string) error {
	if len(content) > maxCommandFileSize {
		return errcode.Errorf(errcode.ErrCommandContentExceedsMbLimit, maxCommandFileSize>>20)
	}
	doc, err := parseMarkdownDoc(content)
	if err != nil {
		return errcode.Errorf(errcode.ErrMalformedCommandFrontmatter, err)
	}
	if !doc.hasFrontmatter {
		return errcode.Errorf(errcode.ErrCommandFilesMustStartWithYamlFrontmatter)
	}
	name := strings.TrimSpace(doc.frontmatter["name"])
	if name == "" {
		return errcode.Errorf(errcode.ErrFrontmatterMustContainANameField)
	}
	if !validCommandName(name) {
		return errcode.Errorf(errcode.ErrInvalidCommandNameOnlyLowercaseLettersDigitsAndHyphens164CharsStartingAndEndingWithALetterOrDigit, name)
	}

	oldName := strings.TrimSpace(srcName)
	if oldName != "" {
		if !validCommandName(oldName) {
			return errcode.Errorf(errcode.ErrOriginalCommandNameIsInvalid, oldName)
		}
		oldPath := c.pathFor(oldName)
		if st, err := os.Lstat(oldPath); err != nil || !st.Mode().IsRegular() {
			return errcode.Errorf(errcode.ErrOriginalCommandDoesNotExist, oldName)
		}
	}

	target := c.pathFor(name)
	if err := fileutil.WriteString(target, content); err != nil {
		return errcode.Errorf(errcode.ErrFailedToWriteCommand, name, err)
	}
	if oldName != "" && oldName != name {
		if err := os.Remove(c.pathFor(oldName)); err != nil {
			// 回滚刚写入的新文件，保证旧文件不被误删且不残留半成品命令。
			_ = os.Remove(target)
			return errcode.Errorf(errcode.ErrFailedToDeleteOldCommand, oldName, err)
		}
	}
	return nil
}

// Delete 删除指定名称的命令文件；不存在时返回错误。
func (c *Catalog) Delete(name string) error {
	if !validCommandName(name) {
		return errcode.Errorf(errcode.ErrCommandNameIsInvalid, name)
	}
	path := c.pathFor(name)
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		return errcode.Errorf(errcode.ErrCommandDoesNotExist, name)
	}
	if err := os.Remove(path); err != nil {
		return errcode.Errorf(errcode.ErrFailedToDeleteCommand, name, err)
	}
	return nil
}

// Expand 解析以 "/" 开头的输入并展开匹配的用户命令。
// 命令名取第一个空白前的 token（去掉前导 "/"）；未匹配返回 ("", false)。
func (c *Catalog) Expand(input string) (string, bool) {
	trimmed := strings.TrimSpace(input)
	if !strings.HasPrefix(trimmed, "/") || len(trimmed) < 2 {
		return "", false
	}
	rest := trimmed[1:]
	token, argText := rest, ""
	if idx := strings.IndexAny(rest, " \t\n"); idx >= 0 {
		token = rest[:idx]
		argText = strings.TrimSpace(rest[idx:])
	}
	if token == "" {
		return "", false
	}
	cmd, ok := c.Get(token)
	if !ok {
		return "", false
	}
	args := splitCommandArgs(argText)
	return expandTemplate(cmd.Body, argText, args), true
}

func (c *Catalog) pathFor(name string) string {
	return filepath.Join(c.dir, name+".md")
}

// validCommandName 校验 kebab-case 名称：小写字母/数字/连字符，长度 1-64，首尾为字母或数字。
func validCommandName(name string) bool {
	if len(name) == 0 || len(name) > maxCommandNameLen {
		return false
	}
	for i := 0; i < len(name); i++ {
		ch := name[i]
		isAlnum := (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9')
		if isAlnum {
			continue
		}
		if ch == '-' && i > 0 && i < len(name)-1 {
			continue
		}
		return false
	}
	first := name[0]
	last := name[len(name)-1]
	isAlnum := func(ch byte) bool {
		return (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9')
	}
	return isAlnum(first) && isAlnum(last)
}

// commandDoc 是解析后的命令 Markdown 文档。
type commandDoc struct {
	frontmatter    map[string]string
	body           string
	hasFrontmatter bool
}

// parseMarkdownDoc 解析简化的 YAML frontmatter 与正文。
// 只支持单行 `key: value`（值可带成对引号）；若文件以 "---" 开头但缺少闭合分隔符，
// 或 frontmatter 行缺少冒号，则返回错误。
func parseMarkdownDoc(content string) (commandDoc, error) {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	doc := commandDoc{frontmatter: map[string]string{}}
	if !strings.HasPrefix(content, "---\n") {
		doc.body = strings.TrimSpace(content)
		return doc, nil
	}
	doc.hasFrontmatter = true
	rest := content[len("---\n"):]

	var header, body string
	switch {
	case rest == "---":
		header, body = "", ""
	case strings.HasPrefix(rest, "---\n"):
		header, body = "", rest[len("---\n"):]
	default:
		idx := strings.Index(rest, "\n---")
		if idx < 0 {
			return commandDoc{}, errcode.Errorf(errcode.ErrFrontmatterIsMissingTheClosingDelimiter)
		}
		header = rest[:idx]
		after := rest[idx+len("\n---"):]
		if after != "" && !strings.HasPrefix(after, "\n") {
			return commandDoc{}, errcode.Errorf(errcode.ErrMalformedFrontmatterClosingDelimiter)
		}
		body = strings.TrimPrefix(after, "\n")
	}
	doc.body = strings.TrimSpace(body)

	for _, raw := range strings.Split(header, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		colon := strings.Index(line, ":")
		if colon <= 0 {
			return commandDoc{}, errcode.Errorf(errcode.ErrMalformedFrontmatterLine, line)
		}
		key := strings.TrimSpace(line[:colon])
		val := strings.TrimSpace(line[colon+1:])
		if len(val) >= 2 {
			if (val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'') {
				val = val[1 : len(val)-1]
			}
		}
		if key != "" {
			doc.frontmatter[key] = val
		}
	}
	return doc, nil
}

// readFileLimited 有界读取文件，超过 limit 时返回错误。
func readFileLimited(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errcode.Errorf(errcode.ErrFileExceedsMbLimit, limit>>20)
	}
	return data, nil
}

// expandTemplate 单次扫描模板并替换 $ARGUMENTS / ${ARGUMENTS} / $1..$N；
// 替换值不再回扫，避免用户参数中的占位符被二次展开。
// 模板没有占位符且带参数时，将参数追加到末尾。
func expandTemplate(body, argText string, args []string) string {
	hadPlaceholder := false
	var sb strings.Builder
	sb.Grow(len(body))
	for i := 0; i < len(body); {
		if body[i] != '$' {
			sb.WriteByte(body[i])
			i++
			continue
		}
		if strings.HasPrefix(body[i:], "${") {
			if end := strings.IndexByte(body[i+2:], '}'); end >= 0 {
				token := body[i+2 : i+2+end]
				if token == "ARGUMENTS" {
					hadPlaceholder = true
					sb.WriteString(argText)
					i += len(token) + 3
					continue
				}
			}
		}
		if strings.HasPrefix(body[i:], "$ARGUMENTS") {
			hadPlaceholder = true
			sb.WriteString(argText)
			i += len("$ARGUMENTS")
			continue
		}
		j := i + 1
		for j < len(body) && body[j] >= '0' && body[j] <= '9' {
			j++
		}
		if j > i+1 {
			idx, err := strconv.Atoi(body[i+1 : j])
			if err == nil && idx >= 1 {
				hadPlaceholder = true
				if idx <= len(args) {
					sb.WriteString(args[idx-1])
				}
				i = j
				continue
			}
		}
		sb.WriteByte(body[i])
		i++
	}
	if !hadPlaceholder && argText != "" {
		prefix := strings.TrimRight(sb.String(), "\n")
		if prefix == "" {
			return argText
		}
		return prefix + "\n\n" + argText
	}
	return sb.String()
}

// splitCommandArgs 按空白拆分参数，支持单/双引号包裹（引号内保留空白）。
func splitCommandArgs(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	var out []string
	var sb strings.Builder
	quote := byte(0)
	flush := func() {
		if sb.Len() > 0 {
			out = append(out, sb.String())
			sb.Reset()
		}
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
				continue
			}
			sb.WriteByte(ch)
			continue
		}
		switch ch {
		case '"', '\'':
			quote = ch
		case ' ', '\t', '\n':
			flush()
		default:
			sb.WriteByte(ch)
		}
	}
	flush()
	return out
}
