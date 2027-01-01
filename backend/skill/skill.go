package skill

import (
	"fmt"
	"html"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"desktop-agent/backend/errcode"
	"desktop-agent/backend/fileutil"
	logkit "desktop-agent/backend/logger"
	"desktop-agent/backend/workspace"
)

// maxResourceSize 是单个技能资源文件的大小上限（与 read_file 工具的 50MB 一致）。
// 资源内容会整体读入内存并返回给模型，不设上限时一个大文件即可撑爆内存与上下文。
const maxResourceSize = 50 << 20

// Skill 对应 skills/ 目录下一个技能的元数据和内容。
// Frontmatter 内嵌：Name/Description 等元数据只存一份，不再与并行 map 重复维护。
type Skill struct {
	Frontmatter
	Content      string // SKILL.md 完整原始内容（编辑用）
	Instructions string // SKILL.md 指令正文（frontmatter 之后的部分）
}

// SkillCatalog 管理技能注册表，提供扫描、列表和加载功能。
// 支持外部注入「启用判定」回调（config.Config.IsSkillEnabled），
// 被禁用的技能不出现在清单中，也无法通过 load_skill 加载。
// 技能来源分三类：用户自己的 skills/ 目录（可编辑、删除）、
// 嵌入并落盘的内置技能（只读）与外部（插件）注册的技能（只读）。
// 同名时优先级：用户 > 内置 > 插件。
type SkillCatalog struct {
	log       *slog.Logger
	skillsDir string                   // 用户 skills/ 目录路径
	registry  map[string]Skill         // 用户技能注册表（按名称索引，名称即目录名）
	builtin   map[string]readOnlySkill // 内置技能：技能名 → 技能与落盘目录
	external  map[string]readOnlySkill // 外部（插件）技能：技能名 → 技能与所在目录
	enabledFn func(string) bool        // 启用判定（nil 表示全部启用）

	// mu 保护 registry/builtin/external/enabledFn，UI 写技能与回合、cron 并发读取会触发 map 并发读写 fatal panic（Go map 非并发安全）。
	mu sync.RWMutex
}

// readOnlySkill 是一条只读来源技能（内置或插件）：owner 为来源标识（"builtin" 或 "plugin:name"），dir 为技能目录。
type readOnlySkill struct {
	owner string
	dir   string
	skill Skill
}

// skillSource 标识技能来源，决定名称冲突时的优先级与只读判定。
type skillSource int

const (
	sourceUser     skillSource = iota // 用户 skills/ 目录，可编辑
	sourceBuiltin                     // 内置嵌入技能，只读
	sourceExternal                    // 插件注册技能，只读
)

// ExternalSkill 是外部（插件）注册一个技能的输入。
// Name 是技能自身名称，Dir 是技能目录。
type ExternalSkill struct {
	Name  string
	Dir   string
	Skill Skill
}

// SetExternalSkills 整体替换全部外部技能（按 owner 分组）。
// 技能沿用自身名称，不加命名空间：用户技能 > 内置技能 > 插件技能；
// 多个插件提供同名技能时按 owner 排序后写覆盖先写。外部技能在 UI 中只读。
func (c *SkillCatalog) SetExternalSkills(groups map[string][]ExternalSkill) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	next := make(map[string]readOnlySkill)
	owners := make([]string, 0, len(groups))
	for owner := range groups {
		owners = append(owners, owner)
	}
	sort.Strings(owners)
	for _, owner := range owners {
		for _, es := range groups[owner] {
			if es.Name == "" {
				return errcode.Errorf(errcode.ErrExternalSkillNameIsRequired)
			}
			s := es.Skill
			s.Frontmatter.Name = es.Name
			next[es.Name] = readOnlySkill{owner: owner, dir: es.Dir, skill: s}
		}
	}
	c.external = next
	return nil
}

// ClearExternalSkills 移除全部外部技能（退出/重扫前清空用）。
func (c *SkillCatalog) ClearExternalSkills() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.external = make(map[string]readOnlySkill)
}

// lookupLocked 按名称查找生效技能（用户 > 内置 > 外部）；调用方须持有读/写锁。
// 返回技能、技能目录与来源。
func (c *SkillCatalog) lookupLocked(name string) (Skill, string, skillSource, bool) {
	if s, ok := c.registry[name]; ok {
		return s, filepath.Join(c.skillsDir, name), sourceUser, true
	}
	if b, ok := c.builtin[name]; ok {
		return b.skill, b.dir, sourceBuiltin, true
	}
	if es, ok := c.external[name]; ok {
		return es.skill, es.dir, sourceExternal, true
	}
	return Skill{}, "", sourceUser, false
}

// effectiveNamesLocked 返回生效技能名及来源（同名低优先级被遮蔽），调用方须持有读/写锁。
func (c *SkillCatalog) effectiveNamesLocked() map[string]skillSource {
	names := make(map[string]skillSource, len(c.registry)+len(c.builtin)+len(c.external))
	// 按优先级从低到高写入，高优先级覆盖低优先级。
	for n := range c.external {
		names[n] = sourceExternal
	}
	for n := range c.builtin {
		names[n] = sourceBuiltin
	}
	for n := range c.registry {
		names[n] = sourceUser
	}
	return names
}

// NewSkillCatalog 创建 SkillCatalog 并扫描 skills/ 目录。
func NewSkillCatalog(skillsDir string, loggers ...*slog.Logger) *SkillCatalog {
	c := &SkillCatalog{
		log:       logkit.Or(loggers...),
		skillsDir: skillsDir,
		registry:  map[string]Skill{},
		builtin:   map[string]readOnlySkill{},
		external:  map[string]readOnlySkill{},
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

// scan 遍历用户 skills/ 目录，重建注册表（调用方需持有写锁）。
func (c *SkillCatalog) scan() {
	c.registry = c.scanSkillsDir(c.skillsDir)
}

// SetBuiltinDir 扫描内置技能落盘目录并整体替换内置技能集合（只读来源）。
// 目录不存在时清空内置技能集合；不兼容的目录跳过并记录 warn。
func (c *SkillCatalog) SetBuiltinDir(dir string) error {
	scanned := c.scanSkillsDir(dir)
	c.mu.Lock()
	defer c.mu.Unlock()
	next := make(map[string]readOnlySkill, len(scanned))
	for name, s := range scanned {
		next[name] = readOnlySkill{owner: "builtin", dir: filepath.Join(dir, name), skill: s}
	}
	c.builtin = next
	return nil
}

// scanSkillsDir 读取目录下全部合规技能（目录名与 frontmatter.name 一致）。
// 严格模式：SKILL.md 必须有合规 frontmatter 且 name 与目录名一致，
// 不合规的目录跳过并记录 warn（单个坏技能不拖垮整个技能系统），
// 与 adk-go fileSystemSource 的行为一致。
func (c *SkillCatalog) scanSkillsDir(root string) map[string]Skill {
	out := map[string]Skill{}
	if _, err := os.Stat(root); os.IsNotExist(err) {
		return out
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		if !os.IsNotExist(err) {
			c.logger().Warn("skill: read skills dir failed", "dir", root, "error", err)
		}
		return out
	}

	// os.ReadDir 保证按文件名排序返回，直接顺序遍历。
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dirName := e.Name()
		if strings.HasPrefix(dirName, ".") {
			continue // 隐藏目录（含导入中的临时目录）不是技能。
		}
		s, err := readSkillDir(filepath.Join(root, dirName))
		if err != nil {
			c.logger().Warn("skill: skip invalid skill directory", "dir", dirName, "error", err)
			continue
		}
		if s.Name != dirName {
			c.logger().Warn("skill: name in SKILL.md does not match directory name, skipped",
				"name", s.Name, "dir", dirName)
			continue
		}
		out[s.Name] = s
	}
	return out
}

// readSkillDir 读取并严格解析一个技能目录的 SKILL.md。
func readSkillDir(dirPath string) (Skill, error) {
	if st, err := os.Lstat(dirPath); err != nil {
		return Skill{}, err
	} else if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return Skill{}, errcode.Errorf(errcode.ErrSkillsDirectoryMustNotBeALinkOrANonDirectory)
	}
	mdPath := filepath.Join(dirPath, "SKILL.md")
	if st, err := os.Lstat(mdPath); err != nil {
		return Skill{}, err
	} else if st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() {
		return Skill{}, errcode.Errorf(errcode.ErrSkillMdMustNotBeALinkOrNonRegularFile)
	}
	if workspace.HasLinkComponent(dirPath, mdPath) {
		return Skill{}, errcode.Errorf(errcode.ErrSkillMdMustNotGoThroughALink)
	}
	data, err := os.ReadFile(mdPath)
	if err != nil {
		return Skill{}, err
	}
	fm, instructions, err := ParseSKILLMD(data)
	if err != nil {
		return Skill{}, fmt.Errorf("SKILL.md: %w", err)
	}
	return Skill{
		Frontmatter:  *fm,
		Content:      string(data),
		Instructions: instructions,
	}, nil
}

// ListXML 返回启用中技能的 <available_skills> XML（系统提示注入用）。
// 无启用技能时返回空串。外部技能使用目录层别名作为 <name>。
func (c *SkillCatalog) ListXML() string {
	return c.ListXMLFiltered(nil)
}

// IsExternal 报告技能名当前生效来源是否为外部（插件）技能；用户名下有同名技能时不算外部。
func (c *SkillCatalog) IsExternal(name string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if _, ok := c.registry[name]; ok {
		return false
	}
	if _, ok := c.builtin[name]; ok {
		return false
	}
	_, ok := c.external[name]
	return ok
}

// ListXMLFiltered 同 ListXML，但外部技能仅当 allowExternal(name) 为 true 时出现；
// 用户技能不受限制。allowExternal 为 nil 表示外部技能全部可用。
func (c *SkillCatalog) ListXMLFiltered(allowExternal func(string) bool) string {
	return c.listXMLWhere(func(n string, src skillSource) bool {
		return src != sourceExternal || allowExternal == nil || allowExternal(n)
	})
}

// ListXMLFor 返回按名称过滤后的技能目录；allow 为 nil 表示全部启用中技能。
// 被禁用的技能与不在允许范围内的技能都不会出现。
func (c *SkillCatalog) ListXMLFor(allow func(string) bool) string {
	if allow == nil {
		return c.ListXML()
	}
	return c.listXMLWhere(func(n string, _ skillSource) bool { return allow(n) })
}

func (c *SkillCatalog) listXMLWhere(keep func(name string, src skillSource) bool) string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	effective := c.effectiveNamesLocked()
	names := make([]string, 0, len(effective))
	for n, src := range effective {
		if c.isDisabled(n) || !keep(n, src) {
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
		s, _, _, _ := c.lookupLocked(n)
		sb.WriteString("<skill>\n")
		sb.WriteString("<name>\n")
		sb.WriteString(html.EscapeString(n))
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
	s, _, _, ok := c.lookupLocked(name)
	if !ok {
		return nil, "", errcode.Errorf(errcode.ErrSkillNotFound, name)
	}
	if c.isDisabled(name) {
		return nil, "", errcode.Errorf(errcode.ErrSkillIsDisabled, name)
	}
	fm := s.Frontmatter
	return &fm, s.Instructions, nil
}

// LoadResource 读取技能目录内的资源文件。
// resourcePath 是相对技能目录的路径，必须落在子目录内（如 references/、assets/、scripts/，
// 也兼容第三方技能自带的 agents/、eval-viewer/ 等目录），根目录文件（SKILL.md 等）与隐藏目录拒绝；
// 且在技能目录根上做词法 + 物理路径校验（挡住 .. 穿越与指向目录外的链接），
// 文件大小不得超过 maxResourceSize。
func (c *SkillCatalog) LoadResource(name, resourcePath string) ([]byte, error) {
	c.mu.RLock()
	_, skillRoot, _, ok := c.lookupLocked(name)
	disabled := c.isDisabled(name)
	c.mu.RUnlock()
	if !ok {
		return nil, errcode.Errorf(errcode.ErrSkillNotFound, name)
	}
	if disabled {
		return nil, errcode.Errorf(errcode.ErrSkillIsDisabled, name)
	}

	// 反斜杠在 Windows 上也是分隔符：先统一为 '/' 再清洗，
	// 否则 "references/..\SKILL.md" 会保留允许前缀却在 Join 时跳到技能根。
	cleanPath := path.Clean(strings.ReplaceAll(resourcePath, "\\", "/"))
	if !isAllowedResourcePath(cleanPath) {
		return nil, errcode.Errorf(errcode.ErrSkillResourcePathMustBeInsideSubdirectory, resourcePath)
	}

	// 词法前缀检查挡不住链接，技能目录内的符号链接或 junction 可把允许子目录下的路径指到技能目录外。
	// 逐段检查链接（不依赖对 junction 不可靠的 EvalSymlinks），
	// 再用 SafePath 在技能目录根上做词法与物理校验兜底，根按真实路径解析，技能目录本身是链接时仍可用。
	relPath := filepath.FromSlash(cleanPath)
	if workspace.HasLinkComponent(skillRoot, filepath.Join(skillRoot, relPath)) {
		return nil, errcode.Errorf(errcode.ErrSkillResourcePathMustNotPassThroughLink, resourcePath)
	}
	abs, err := workspace.SafePath(skillRoot, relPath)
	if err != nil {
		return nil, errcode.Errorf(errcode.ErrSkillResourcePathEscapesSkillDirectory, resourcePath)
	}
	st, err := os.Stat(abs)
	if err != nil {
		return nil, err
	}
	if st.IsDir() {
		return nil, errcode.Errorf(errcode.ErrSkillResourcePathIsDirectory, resourcePath)
	}
	if st.Size() > maxResourceSize {
		return nil, errcode.Errorf(errcode.ErrSkillResourceExceedsSizeLimit, resourcePath, st.Size(), maxResourceSize>>20)
	}
	return os.ReadFile(abs)
}

// isAllowedResourcePath 校验技能资源相对路径（已 Clean、斜杠分隔）：
// 必须位于某个子目录内，拒绝根目录文件、绝对路径、隐藏目录与 .. 穿越。
func isAllowedResourcePath(cleanPath string) bool {
	if cleanPath == "" || strings.HasPrefix(cleanPath, "/") || !strings.Contains(cleanPath, "/") {
		return false
	}
	first, _, _ := strings.Cut(cleanPath, "/")
	return first != "" && first != "." && first != ".." && !strings.HasPrefix(first, ".")
}

// Get 返回单个技能的完整内容（含原始 SKILL.md），用于编辑，不存在返回 false。
// 外部（插件）技能同样可读取查看，但写入/删除会被拒绝。
func (c *SkillCatalog) Get(name string) (Skill, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	s, _, _, ok := c.lookupLocked(name)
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
	// 只读来源（内置/插件）不可编辑：用户存在同名技能时优先编辑用户技能（用户 > 内置 > 插件）。
	if srcName != "" {
		if _, ok := c.registry[srcName]; !ok {
			if _, isBuiltin := c.builtin[srcName]; isBuiltin {
				return errcode.Errorf(errcode.ErrBuiltInSkillCannotBeEdited, srcName)
			}
			if _, isExt := c.external[srcName]; isExt {
				return errcode.Errorf(errcode.ErrSkillsProvidedByAPluginCannotBeEdited, srcName)
			}
			// srcName 是「要改名的既有技能」，必须命中注册表。
			// DeleteSkill 同理，避免把任意路径送进 os.RemoveAll。
			return errcode.Errorf(errcode.ErrSkillToEditDoesNotExist, srcName)
		}
	}
	// 新建撞名，或改名撞上另一个用户技能，拒绝覆盖；用户技能可同名遮蔽插件/内置技能。
	if _, exists := c.registry[target]; exists && srcName != target {
		return errcode.Errorf(errcode.ErrASkillWithTheSameNameAlreadyExists, target)
	}
	dirPath := filepath.Join(c.skillsDir, target)
	if workspace.HasLinkComponent(c.skillsDir, dirPath) {
		return errcode.Errorf(errcode.ErrSkillsDirectoryMustNotGoThroughALink, target)
	}
	if st, err := os.Lstat(dirPath); err == nil {
		if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
			return errcode.Errorf(errcode.ErrSkillPathMustNotBeALinkOrNonDirectory, target)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := fileutil.MkdirAll(dirPath); err != nil {
		return err
	}
	mdPath := filepath.Join(dirPath, "SKILL.md")
	if st, err := os.Lstat(mdPath); err == nil {
		if st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() {
			return errcode.Errorf(errcode.ErrSkillMdMustNotBeALinkOrNonRegularFile3, target)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := fileutil.WriteFile(mdPath, []byte(strings.TrimRight(content, "\n")+"\n")); err != nil {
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
		if _, isBuiltin := c.builtin[name]; isBuiltin {
			return errcode.Errorf(errcode.ErrBuiltInSkillCannotBeDeleted, name)
		}
		if _, isExt := c.external[name]; isExt {
			return errcode.Errorf(errcode.ErrSkillsProvidedByAPluginCannotBeDeleted, name)
		}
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
	Source      string // 来源：空=用户技能；"builtin"=内置技能；"plugin:<插件名>"=插件提供
	ReadOnly    bool   // 只读来源（内置或插件），不可编辑/删除
}

// Entries 返回全部生效技能（用户 + 内置 + 插件，同名按优先级遮蔽）的名称、描述、来源与启用状态（按名称排序）。
func (c *SkillCatalog) Entries() []SkillEntry {
	c.mu.RLock()
	defer c.mu.RUnlock()
	effective := c.effectiveNamesLocked()
	names := make([]string, 0, len(effective))
	for n := range effective {
		names = append(names, n)
	}
	sort.Strings(names)
	entries := make([]SkillEntry, 0, len(names))
	for _, n := range names {
		switch effective[n] {
		case sourceUser:
			s := c.registry[n]
			entries = append(entries, SkillEntry{
				Name:        n,
				Description: s.Description,
				Enabled:     !c.isDisabled(n),
			})
		case sourceBuiltin:
			entries = append(entries, SkillEntry{
				Name:        n,
				Description: c.builtin[n].skill.Description,
				Enabled:     !c.isDisabled(n),
				Source:      c.builtin[n].owner,
				ReadOnly:    true,
			})
		case sourceExternal:
			es := c.external[n]
			entries = append(entries, SkillEntry{
				Name:        n,
				Description: es.skill.Description,
				Enabled:     !c.isDisabled(n),
				Source:      es.owner,
				ReadOnly:    true,
			})
		}
	}
	return entries
}
