package skill

// Skill 系统：SKILL.md 严格 frontmatter（agentskills.io 规范，对齐
// adk-go skilltoolset），目录结构支持 references/、assets/、scripts/ 资源。
// 手写的宽松 frontmatter 解析（ParseFrontmatter/SanitizeFrontmatterValue/
// Slugify）保留给 memory 包复用，技能链路一律走严格解析。

import (
	"desktop-agent/backend/fileutil"
	"fmt"
	"html"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode"
)

// Skill 对应 skills/ 目录下一个技能的元数据和内容。
type Skill struct {
	Name         string // 技能名称（frontmatter.name，与目录名一致）
	Description  string // 技能描述（frontmatter.description）
	Content      string // SKILL.md 完整原始内容（编辑用）
	Instructions string // SKILL.md 指令正文（frontmatter 之后的部分）
}

// SkillCatalog 管理技能注册表，提供扫描、列表和加载功能。
// 支持外部注入「启用判定」回调（config.Config.IsSkillEnabled），
// 被禁用的技能不出现在清单中，也无法通过 load_skill 加载。
type SkillCatalog struct {
	skillsDir string            // skills/ 目录路径
	registry  map[string]Skill  // 技能注册表（按名称索引，名称即目录名）
	enabledFn func(string) bool // 启用判定（nil 表示全部启用）

	// mu 保护 registry/enabledFn：UI 写技能与回合/cron 并发读取
	// 会触发 map 并发读写 fatal panic（Go map 非并发安全）。
	mu sync.RWMutex
}

// NewSkillCatalog 创建 SkillCatalog 并扫描 skills/ 目录。
func NewSkillCatalog(skillsDir string) *SkillCatalog {
	c := &SkillCatalog{
		skillsDir: skillsDir,
		registry:  map[string]Skill{},
	}
	c.mu.Lock()
	c.scan()
	c.mu.Unlock()
	return c
}

// SetEnabledFn 注入启用判定回调（nil 清除）。
func (c *SkillCatalog) SetEnabledFn(fn func(string) bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.enabledFn = fn
}

// isDisabled 判断技能是否被禁用（调用方需持有 mu）。
func (c *SkillCatalog) isDisabled(name string) bool {
	return c.enabledFn != nil && !c.enabledFn(name)
}

// ParseFrontmatter 宽松解析 SKILL.md 头部 frontmatter，返回元数据和正文。
// 仅 memory 包使用（记忆文件是宽松的 name/description 两值结构）；
// 技能链路使用 frontmatter.go 的严格解析。
func ParseFrontmatter(text string) (map[string]string, string) {
	if !strings.HasPrefix(text, "---") {
		return nil, text
	}
	parts := strings.SplitN(text, "---", 3)
	if len(parts) < 3 {
		return nil, text
	}
	meta := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(parts[1]), "\n") {
		idx := strings.Index(line, ":")
		if idx < 0 {
			continue
		}
		k := strings.TrimSpace(line[:idx])
		v := strings.TrimSpace(line[idx+1:])
		v = strings.Trim(v, `"'`)
		meta[k] = v
	}
	return meta, strings.TrimSpace(parts[2])
}

// scan 遍历 skills/ 目录，重建注册表（调用方需持有写锁）。
// 严格模式：SKILL.md 必须有合规 frontmatter 且 name 与目录名一致，
// 不合规的目录跳过并记录 warn（单个坏技能不拖垮整个技能系统），
// 与 adk-go fileSystemSource 的行为一致。
func (c *SkillCatalog) scan() {
	c.registry = map[string]Skill{}
	if _, err := os.Stat(c.skillsDir); os.IsNotExist(err) {
		return
	}

	entries, err := os.ReadDir(c.skillsDir)
	if err != nil {
		return
	}

	// os.ReadDir 保证按文件名排序返回，直接顺序遍历
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dirName := e.Name()
		s, err := readSkillDir(filepath.Join(c.skillsDir, dirName))
		if err != nil {
			slog.Warn("skill: skip invalid skill directory", "dir", dirName, "error", err)
			continue
		}
		if s.Name != dirName {
			slog.Warn("skill: name in SKILL.md does not match directory name, skipped",
				"name", s.Name, "dir", dirName)
			continue
		}
		c.registry[s.Name] = s
	}
}

// readSkillDir 读取并严格解析一个技能目录的 SKILL.md。
func readSkillDir(dirPath string) (Skill, error) {
	data, err := os.ReadFile(filepath.Join(dirPath, "SKILL.md"))
	if err != nil {
		return Skill{}, err
	}
	fm, instructions, err := ParseSKILLMD(data)
	if err != nil {
		return Skill{}, fmt.Errorf("SKILL.md: %w", err)
	}
	return Skill{
		Name:         fm.Name,
		Description:  fm.Description,
		Content:      string(data),
		Instructions: instructions,
	}, nil
}

// ListXML 返回启用中技能的 <available_skills> XML（系统提示注入用）。
// 无启用技能时返回空串。
func (c *SkillCatalog) ListXML() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if len(c.registry) == 0 {
		return ""
	}
	names := make([]string, 0, len(c.registry))
	for n := range c.registry {
		if c.isDisabled(n) {
			continue
		}
		names = append(names, n)
	}
	if len(names) == 0 {
		return ""
	}
	sort.Strings(names)

	var sb strings.Builder
	sb.WriteString("<available_skills>\n")
	for _, n := range names {
		s := c.registry[n]
		sb.WriteString("<skill>\n")
		sb.WriteString("<name>\n")
		sb.WriteString(html.EscapeString(s.Name))
		sb.WriteString("\n</name>\n")
		sb.WriteString("<description>\n")
		sb.WriteString(html.EscapeString(s.Description))
		sb.WriteString("\n</description>\n")
		sb.WriteString("</skill>\n")
	}
	sb.WriteString("</available_skills>")
	return sb.String()
}

// LoadSkill 按名称返回技能的 frontmatter 与指令正文；被禁用的技能
// 与不存在的技能一律返回错误（不泄露禁用状态差异）。
func (c *SkillCatalog) LoadSkill(name string) (*Frontmatter, string, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	s, ok := c.registry[name]
	if !ok {
		return nil, "", fmt.Errorf("skill not found: %s", name)
	}
	if c.isDisabled(name) {
		return nil, "", fmt.Errorf("skill '%s' is disabled", name)
	}
	fm, _, err := ParseSKILLMD([]byte(s.Content))
	if err != nil {
		return nil, "", fmt.Errorf("parse SKILL.md: %w", err)
	}
	return fm, s.Instructions, nil
}

// LoadResource 读取技能目录内的资源文件（references/、assets/、scripts/）。
// resourcePath 是相对技能目录的路径；防路径穿越，只允许三个白名单子目录。
func (c *SkillCatalog) LoadResource(name, resourcePath string) ([]byte, error) {
	c.mu.RLock()
	_, ok := c.registry[name]
	disabled := c.isDisabled(name)
	c.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("skill not found: %s", name)
	}
	if disabled {
		return nil, fmt.Errorf("skill '%s' is disabled", name)
	}

	cleanPath := path.Clean(resourcePath)
	if !strings.HasPrefix(cleanPath, "references/") && !strings.HasPrefix(cleanPath, "assets/") &&
		!strings.HasPrefix(cleanPath, "scripts/") {
		return nil, fmt.Errorf("resource path %q must be within 'references/', 'assets/', or 'scripts/'", resourcePath)
	}
	return os.ReadFile(filepath.Join(c.skillsDir, name, filepath.FromSlash(cleanPath)))
}

// ListResources 列出技能目录内的全部资源文件（相对技能目录的路径，
// 含子目录），按路径排序。无资源返回空。
func (c *SkillCatalog) ListResources(name string) ([]string, error) {
	c.mu.RLock()
	_, ok := c.registry[name]
	disabled := c.isDisabled(name)
	c.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("skill not found: %s", name)
	}
	if disabled {
		return nil, fmt.Errorf("skill '%s' is disabled", name)
	}

	var resources []string
	for _, dir := range []string{"references", "assets", "scripts"} {
		root := filepath.Join(c.skillsDir, name, dir)
		err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				if os.IsNotExist(err) {
					return nil
				}
				return err
			}
			if !d.IsDir() {
				rel, err := filepath.Rel(filepath.Join(c.skillsDir, name), p)
				if err != nil {
					return err
				}
				resources = append(resources, filepath.ToSlash(rel))
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Strings(resources)
	return resources, nil
}

// Get 返回单个技能的完整内容（含原始 SKILL.md），用于编辑；不存在返回 false。
func (c *SkillCatalog) Get(name string) (Skill, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	s, ok := c.registry[name]
	return s, ok
}

// WriteSkill 写入完整 SKILL.md 内容并重建注册表。
// srcName 非空表示编辑既有技能（srcName 为其当前名称）：
// 内容解析出的 name 与 srcName 不同时是改名——先校验新名不撞既有技能，
// 写盘成功后再删除旧目录；srcName 为空表示新建，同名已存在时报错。
// 目录名固定为 frontmatter.name（校验规则保证它是安全路径片段），
// 消灭了经由名称参数注入路径的可能。
func (c *SkillCatalog) WriteSkill(srcName, content string) error {
	fm, _, err := ParseSKILLMD([]byte(content))
	if err != nil {
		return err
	}
	target := fm.Name

	c.mu.Lock()
	defer c.mu.Unlock()
	// srcName 是「要改名的既有技能」，必须命中注册表。
	// DeleteSkill 同理，避免把任意路径送进 os.RemoveAll。
	if srcName != "" {
		if _, ok := c.registry[srcName]; !ok {
			return fmt.Errorf("待编辑技能不存在：%s", srcName)
		}
	}
	// 新建撞名，或改名撞上另一个技能：拒绝覆盖
	if _, exists := c.registry[target]; exists && srcName != target {
		return fmt.Errorf("已存在同名技能：%s", target)
	}
	dirPath := filepath.Join(c.skillsDir, target)
	if err := fileutil.MkdirAll(dirPath); err != nil {
		return err
	}
	if err := fileutil.WriteFile(filepath.Join(dirPath, "SKILL.md"), []byte(strings.TrimRight(content, "\n")+"\n")); err != nil {
		return err
	}
	// 编辑改名：新内容已落盘，再删旧目录（失败只警告，不回滚新技能）
	if srcName != "" && srcName != target {
		if err := os.RemoveAll(filepath.Join(c.skillsDir, srcName)); err != nil {
			slog.Warn("skill: remove old directory failed after rename", "old", srcName, "error", err)
		}
	}
	c.scan()
	return nil
}

// DeleteSkill 删除一个技能目录（含其 SKILL.md 与资源）；不存在返回 os.ErrNotExist。
// 目录名即技能名，注册表存在性天然拦住任意路径删除。
func (c *SkillCatalog) DeleteSkill(name string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.registry[name]; !ok {
		return os.ErrNotExist
	}
	if err := os.RemoveAll(filepath.Join(c.skillsDir, name)); err != nil {
		return err
	}
	c.scan()
	return nil
}

// Slugify 把名称转成安全的 slug（目录/文件名用）：小写化后仅保留
// 字母/数字/下划线/连字符，其余字符（含空格、路径分隔符、"." 与控制
// 字符）一律折叠成连字符；去除尾部连字符；空名回退 fallback，
// 超长按 rune 截到 maxLen（按 rune 截，不切坏 UTF-8）。
// 名称来自 LLM 输出或用户输入，必须按不可信输入做白名单处理，
// 防止经 filepath.Join 逃出目标目录造成任意路径写。
// 技能目录名已由 frontmatter 校验规则保证安全，此函数仅供 memory 复用。
func Slugify(name, fallback string, maxLen int) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' {
			b.WriteRune(r)
			dash = false
			continue
		}
		if b.Len() > 0 && !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	runes := []rune(b.String())
	for len(runes) > 0 && runes[len(runes)-1] == '-' {
		runes = runes[:len(runes)-1]
	}
	if len(runes) == 0 {
		return fallback
	}
	if len(runes) > maxLen {
		runes = runes[:maxLen]
	}
	return string(runes)
}

// SanitizeFrontmatterValue 消毒写入 frontmatter 的单行值：
// 换行（\r\n/\r/\n）会破坏「key: value」行结构，"---" 会提前终止
// frontmatter 块，一律替换为空格/破折号；首尾空白去除。
// 仅供 memory 包复用（技能走严格 YAML 解析，不存在此问题）。
func SanitizeFrontmatterValue(s string) string {
	return strings.TrimSpace(strings.NewReplacer(
		"\r\n", " ",
		"\r", " ",
		"\n", " ",
		"---", "—",
	).Replace(s))
}

// SkillEntry 是技能的只读快照（UI 展示用，不含完整内容）。
type SkillEntry struct {
	Name        string
	Description string
	Enabled     bool
}

// Entries 返回全部技能的名称、描述与启用状态（按名称排序）。
func (c *SkillCatalog) Entries() []SkillEntry {
	c.mu.RLock()
	defer c.mu.RUnlock()
	names := make([]string, 0, len(c.registry))
	for n := range c.registry {
		names = append(names, n)
	}
	sort.Strings(names)
	entries := make([]SkillEntry, 0, len(names))
	for _, n := range names {
		entries = append(entries, SkillEntry{
			Name:        c.registry[n].Name,
			Description: c.registry[n].Description,
			Enabled:     !c.isDisabled(n),
		})
	}
	return entries
}
