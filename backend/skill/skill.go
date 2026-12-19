package skill

import (
	"desktop-agent/backend/fileutil"
	logkit "desktop-agent/backend/logger"
	"desktop-agent/backend/workspace"
	"fmt"
	"html"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// maxResourceSize 是单个技能资源文件的大小上限（与 read_file 工具的 50MB 一致）。
// 资源内容会整体读入内存并返回给模型，不设上限时一个大文件即可撑爆内存与上下文。
const maxResourceSize = 50 << 20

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
	log         *slog.Logger           // 注入日志器
	skillsDir   string                 // skills/ 目录路径
	registry    map[string]Skill       // 技能注册表（按名称索引，名称即目录名）
	frontmatter map[string]Frontmatter // 各技能已解析的 SKILL.md frontmatter（scan 时缓存，避免 LoadSkill 重复解析）
	enabledFn   func(string) bool      // 启用判定（nil 表示全部启用）

	// mu 保护 registry、enabledFn，UI 写技能与回合、cron 并发读取会触发 map 并发读写 fatal panic（Go map 非并发安全）。
	mu sync.RWMutex
}

// NewSkillCatalog 创建 SkillCatalog 并扫描 skills/ 目录。
func NewSkillCatalog(skillsDir string, loggers ...*slog.Logger) *SkillCatalog {
	c := &SkillCatalog{
		log:         logkit.Or(loggers...),
		skillsDir:   skillsDir,
		registry:    map[string]Skill{},
		frontmatter: map[string]Frontmatter{},
	}
	c.mu.Lock()
	c.scan()
	c.mu.Unlock()
	return c
}

// logger 返回注入的日志器；未注入时回退默认日志器。
func (c *SkillCatalog) logger() *slog.Logger { return logkit.Or(c.log) }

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

// scan 遍历 skills/ 目录，重建注册表（调用方需持有写锁）。
// 严格模式：SKILL.md 必须有合规 frontmatter 且 name 与目录名一致，
// 不合规的目录跳过并记录 warn（单个坏技能不拖垮整个技能系统），
// 与 adk-go fileSystemSource 的行为一致。
func (c *SkillCatalog) scan() {
	c.registry = map[string]Skill{}
	c.frontmatter = map[string]Frontmatter{}
	if _, err := os.Stat(c.skillsDir); os.IsNotExist(err) {
		return
	}

	entries, err := os.ReadDir(c.skillsDir)
	if err != nil {
		return
	}

	// os.ReadDir 保证按文件名排序返回，直接顺序遍历。
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dirName := e.Name()
		s, fm, err := readSkillDir(filepath.Join(c.skillsDir, dirName))
		if err != nil {
			c.logger().Warn("skill: skip invalid skill directory", "dir", dirName, "error", err)
			continue
		}
		if s.Name != dirName {
			c.logger().Warn("skill: name in SKILL.md does not match directory name, skipped",
				"name", s.Name, "dir", dirName)
			continue
		}
		c.registry[s.Name] = s
		c.frontmatter[s.Name] = fm
	}
}

// readSkillDir 读取并严格解析一个技能目录的 SKILL.md，连同已解析的 frontmatter 返回。
func readSkillDir(dirPath string) (Skill, Frontmatter, error) {
	data, err := os.ReadFile(filepath.Join(dirPath, "SKILL.md"))
	if err != nil {
		return Skill{}, Frontmatter{}, err
	}
	fm, instructions, err := ParseSKILLMD(data)
	if err != nil {
		return Skill{}, Frontmatter{}, fmt.Errorf("SKILL.md: %w", err)
	}
	return Skill{
		Name:         fm.Name,
		Description:  fm.Description,
		Content:      string(data),
		Instructions: instructions,
	}, *fm, nil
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

// LoadSkill 按名称返回技能的 frontmatter 与指令正文，被禁用的技能与不存在的技能一律返回错误（不泄露禁用状态差异）。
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
	fm := c.frontmatter[name]
	return &fm, s.Instructions, nil
}

// LoadResource 读取技能目录内的资源文件（references/、assets/、scripts/）。
// resourcePath 是相对技能目录的路径，只允许三个白名单子目录，
// 且在技能目录根上做词法 + 物理路径校验（挡住 .. 穿越与指向目录外的链接），
// 文件大小不得超过 maxResourceSize。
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

	// 词法前缀检查挡不住链接，技能目录内的符号链接或 junction 可把白名单子目录下的路径指到技能目录外。
	// 逐段检查链接（不依赖对 junction 不可靠的 EvalSymlinks），
	// 再用 SafePath 在技能目录根上做词法与物理校验兜底，根按真实路径解析，技能目录本身是链接时仍可用。
	skillRoot := filepath.Join(c.skillsDir, name)
	relPath := filepath.FromSlash(cleanPath)
	if workspace.HasLinkComponent(skillRoot, filepath.Join(skillRoot, relPath)) {
		return nil, fmt.Errorf("resource path %q must not pass through a link", resourcePath)
	}
	abs, err := workspace.SafePath(skillRoot, relPath)
	if err != nil {
		return nil, fmt.Errorf("resource path %q escapes the skill directory", resourcePath)
	}
	st, err := os.Stat(abs)
	if err != nil {
		return nil, err
	}
	if st.IsDir() {
		return nil, fmt.Errorf("resource path %q is a directory", resourcePath)
	}
	if st.Size() > maxResourceSize {
		return nil, fmt.Errorf("resource %q is %d bytes, exceeds the %d MB limit", resourcePath, st.Size(), maxResourceSize>>20)
	}
	return os.ReadFile(abs)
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

// Get 返回单个技能的完整内容（含原始 SKILL.md），用于编辑，不存在返回 false。
func (c *SkillCatalog) Get(name string) (Skill, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	s, ok := c.registry[name]
	return s, ok
}

// WriteSkill 写入完整 SKILL.md 内容并重建注册表。
// srcName 非空表示编辑既有技能，解析出的 name 与 srcName 不同时是改名：先校验新名不撞既有技能，写盘成功后再删旧目录。
// srcName 为空表示新建，同名已存在时报错。
// 目录名固定为 frontmatter.name（校验规则保证它是安全路径片段），杜绝经由名称参数注入路径。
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
	// 新建撞名，或改名撞上另一个技能，拒绝覆盖。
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
	// 编辑改名：新内容已落盘，再删旧目录（失败只警告，不回滚新技能）。
	if srcName != "" && srcName != target {
		if err := os.RemoveAll(filepath.Join(c.skillsDir, srcName)); err != nil {
			c.logger().Warn("skill: remove old directory failed after rename", "old", srcName, "error", err)
		}
	}
	c.scan()
	return nil
}

// DeleteSkill 删除一个技能目录（含其 SKILL.md 与资源），不存在返回 os.ErrNotExist。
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
