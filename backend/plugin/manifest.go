package plugin

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"desktop-agent/backend/hooks"
	"desktop-agent/backend/skill"
	"desktop-agent/backend/workspace"
)

// 插件 manifest 路径（按优先级）：
//   - plugin.json                 Agent Plugins 可移植布局 / Codex 布局
//   - .claude-plugin/plugin.json  Claude Code 布局
const (
	manifestPortable = "plugin.json"
	manifestClaude   = ".claude-plugin/plugin.json"
)

// 插件 hooks 支持的事件（与 backend/hooks 的脚本 hook 事件一一对应）。
// 插件里出现其他事件（如 Claude 的 Notification/PermissionRequest）只跳过并记录警告。
var pluginHookEvents = map[string]string{
	"userpromptsubmit": "UserPromptSubmit",
	"pretooluse":       "PreToolUse",
	"posttooluse":      "PostToolUse",
	"stop":             "Stop",
	"sessionstart":     "SessionStart",
	"sessionend":       "SessionEnd",
	"precompact":       "PreCompact",
	"subagentstop":     "SubagentStop",
}

// 插件 hook 超时（秒）边界，与 backend/hooks 的脚本 hook 口径一致。
const (
	defaultHookTimeoutSeconds = 10
	maxHookTimeoutSeconds     = 300
)

var (
	pluginNameRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,62}[a-z0-9])?$`)
	serverNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

// SkillRef 是插件内的一个技能：Dir 为技能目录，Name 为 SKILL.md 声明的原始名。
type SkillRef struct {
	Name string
	Dir  string
}

// Command 是插件内 commands/*.md 声明的一条斜杠命令。
// Body 为提示词模板，支持 $ARGUMENTS、$1..$N 与插件路径 / user_config 变量。
type Command struct {
	Name         string
	Description  string
	ArgumentHint string
	Body         string
}

// AgentDef 是插件内 agents/*.md 声明的一个具名子代理。
// Prompt 为系统提示正文；Tools 为可选工具白名单（空表示不额外限制）。
type AgentDef struct {
	Name        string
	Description string
	Tools       []string
	Model       string
	Prompt      string
	MaxTurns    int // 轮次上限；0 表示使用默认值（30）
}

// UserConfigField 是 manifest 中 userConfig 声明的一项用户配置。
type UserConfigField struct {
	Key         string
	Type        string // string / number / boolean / directory / file
	Title       string
	Description string
	Required    bool
	Sensitive   bool
	Multiple    bool
	Default     any
	Options     []string
}

// SubagentAccess 是插件向子代理开放自身 MCP 服务器与技能的声明。
// 默认全部关闭（子代理默认看不到插件 MCP 与插件技能）；All* 为 true 时开放该插件全部组件。
type SubagentAccess struct {
	MCPServers    []string // 允许的本插件服务器原始名
	Skills        []string // 允许的本插件技能原始名
	AllMCPServers bool
	AllSkills     bool
}

// MCPServer 是插件声明的一个 MCP 服务器（变量已在加载时展开为绝对路径）。
type MCPServer struct {
	Name      string
	Transport string // stdio / sse / http
	Command   string
	Args      []string
	Env       []string // KEY=VALUE
	URL       string
	Headers   map[string]string
}

// Hook 是插件声明的一条脚本 hook（变量已在加载时展开为绝对路径）。
type Hook struct {
	Event          string
	Command        string
	Args           []string
	Matcher        string
	Shell          bool
	OnFailure      string // block / allow
	TimeoutSeconds int
}

// Bundle 是一个已校验插件的运行时视图。
type Bundle struct {
	Name        string
	Version     string
	Description string
	Root        string // 插件安装根目录（绝对路径）
	DataDir     string // 插件持久数据目录（绝对路径，首次引用时创建）

	Skills     []SkillRef
	MCPServers []MCPServer
	Hooks      []Hook
	Commands   []Command
	Agents     []AgentDef
	UserConfig []UserConfigField
	// SubagentAccess 声明子代理可访问的插件能力（默认关闭）。
	SubagentAccess SubagentAccess
	Warnings       []string
}

// QualifiedSkill 返回插件技能的命名空间键（目录层别名，插件名:技能名）。
func (b *Bundle) QualifiedSkill(name string) string { return b.Name + ":" + name }

// ServerKey 返回插件 MCP 服务器的运行时键（插件名__服务器名）。
// 适配器与门面共用同一规则，避免两处拼接漂移。
func ServerKey(pluginName, server string) string { return pluginName + "__" + server }

// QualifiedServer 返回插件 MCP 服务器的命名空间键（插件名__服务器名）。
func (b *Bundle) QualifiedServer(name string) string { return ServerKey(b.Name, name) }

// rawManifest 是两种 manifest 的并集视图：未知字段忽略，兼容各家的字段名。
type rawManifest struct {
	Name           string                     `json:"name"`
	Version        json.RawMessage            `json:"version"`
	Description    string                     `json:"description"`
	Skills         json.RawMessage            `json:"skills"`
	Hooks          json.RawMessage            `json:"hooks"`
	MCPServers     json.RawMessage            `json:"mcpServers"`
	Commands       json.RawMessage            `json:"commands"`
	Agents         json.RawMessage            `json:"agents"`
	UserConfig     json.RawMessage            `json:"userConfig"`
	SubagentAccess json.RawMessage            `json:"subagentAccess"`
	Extensions     map[string]json.RawMessage `json:"extensions"`
}

// rawOpenAIExtension 是 extensions.com.openai 里本实现关心的字段。
type rawOpenAIExtension struct {
	Hooks json.RawMessage `json:"hooks"`
}

// rawMCPServer 是插件 MCP 服务器配置的 JSON 结构（外部规范字段 type 与对象映射 env）。
type rawMCPServer struct {
	Type    string            `json:"type"`
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     json.RawMessage   `json:"env"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
}

// LoadBundle 解析并校验一个插件目录，返回归一化后的 Bundle。
// dataDir 是该插件的持久数据目录（用于展开 ${PLUGIN_DATA} 等变量，不要求已存在）。
func LoadBundle(root, dataDir string) (*Bundle, error) {
	return LoadBundleWithConfig(root, dataDir, nil)
}

// LoadBundleWithConfig 同 LoadBundle，并带入已持久化的 userConfig 值展开 ${user_config.*}。
// 未提供值的占位符保留原样，便于在启用前校验必填配置。
func LoadBundleWithConfig(root, dataDir string, userValues map[string]any) (*Bundle, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("解析插件目录失败: %w", err)
	}
	absData, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, fmt.Errorf("解析插件数据目录失败: %w", err)
	}
	st, err := os.Stat(absRoot)
	if err != nil {
		return nil, fmt.Errorf("插件目录不可访问: %w", err)
	}
	if !st.IsDir() {
		return nil, fmt.Errorf("插件路径不是目录: %s", absRoot)
	}

	manifestPath, err := findManifest(absRoot)
	if err != nil {
		return nil, err
	}
	data, err := readFileLimited(manifestPath, maxPluginDocSize, "manifest")
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("读取 manifest 失败: %w", err)
		}
		// 已是带下限说明的错误（如超限），原样返回；打开/读取错误补上下文。
		if strings.Contains(err.Error(), "上限") {
			return nil, err
		}
		return nil, fmt.Errorf("读取 manifest 失败: %w", err)
	}
	var raw rawManifest
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("manifest JSON 解析失败: %w", err)
	}
	name := strings.TrimSpace(raw.Name)
	if err := validatePluginName(name); err != nil {
		return nil, err
	}

	userFields, err := collectUserConfig(raw.UserConfig)
	if err != nil {
		return nil, err
	}
	subAccess, err := parseSubagentAccess(raw.SubagentAccess)
	if err != nil {
		return nil, err
	}

	b := &Bundle{
		Name:           name,
		Version:        parseVersion(raw.Version),
		Description:    strings.TrimSpace(raw.Description),
		Root:           absRoot,
		DataDir:        absData,
		UserConfig:     userFields,
		SubagentAccess: subAccess,
	}

	v := varCtx{root: absRoot, dataDir: absData, user: userConfigLookup(userFields, userValues)}
	b.Skills, err = collectSkills(absRoot, raw.Skills)
	if err != nil {
		return nil, err
	}
	b.MCPServers, err = collectMCPServers(absRoot, absData, raw.MCPServers, v, b.warnf)
	if err != nil {
		return nil, err
	}
	// findManifest 按优先级命中根 plugin.json（Agent Plugins / Codex）或 .claude-plugin/plugin.json（Claude Code）。
	claudeLayout := filepath.Clean(manifestPath) == filepath.Clean(filepath.Join(absRoot, filepath.FromSlash(manifestClaude)))
	b.Hooks, err = collectHooks(absRoot, absData, raw, v, claudeLayout, b.warnf)
	if err != nil {
		return nil, err
	}
	b.Commands, err = collectCommands(absRoot, raw.Commands)
	if err != nil {
		return nil, err
	}
	b.Agents, err = collectAgents(absRoot, raw.Agents)
	if err != nil {
		return nil, err
	}
	return b, nil
}

// userConfigLookup 把 userConfig 声明 + 用户值归一化成变量展开用的字符串表：
// 用户值优先，其次字段默认值；敏感或未配置的键不出现在表中（占位符保留原样）。
func userConfigLookup(fields []UserConfigField, values map[string]any) map[string]string {
	out := map[string]string{}
	for _, f := range fields {
		if v, ok := values[f.Key]; ok && v != nil {
			out[f.Key] = scalarString(v)
			continue
		}
		if f.Default != nil {
			out[f.Key] = scalarString(f.Default)
		}
	}
	return out
}

// scalarString 把配置值转为展开后的字符串形态。
func scalarString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case bool:
		if x {
			return "true"
		}
		return "false"
	case json.Number:
		return x.String()
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	default:
		return fmt.Sprintf("%v", v)
	}
}

// findManifest 按优先级查找插件 manifest，不存在时报错。
// 候选文件经过链接（含父目录链接）时直接拒绝，避免借 manifest 读取插件根之外的内容。
func findManifest(root string) (string, error) {
	for _, rel := range []string{manifestPortable, manifestClaude} {
		p := filepath.Join(root, filepath.FromSlash(rel))
		st, err := os.Lstat(p)
		if err != nil {
			continue
		}
		if st.Mode()&os.ModeSymlink != 0 || workspace.HasLinkComponent(root, p) {
			return "", fmt.Errorf("%s 不能是链接", rel)
		}
		if st.Mode().IsRegular() {
			return p, nil
		}
	}
	return "", fmt.Errorf("插件缺少 manifest（需要 plugin.json 或 .claude-plugin/plugin.json）")
}

// validateServerName 校验 MCP 服务器名：只允许字母、数字、点、下划线与连字符，
// 且禁止连续 "__"（与插件命名空间 ServerKey 的 plugin__server 分隔符冲突）。
func validateServerName(name string) error {
	if strings.Contains(name, "__") || !serverNameRe.MatchString(name) {
		return fmt.Errorf("名称 %q 非法：仅允许字母、数字、点、下划线与连字符，且不能包含连续下划线 \"__\"", name)
	}
	return nil
}

// validatePluginName 校验插件标识：kebab-case，小写字母/数字/连字符，首尾非连字符。
func validatePluginName(name string) error {
	if name == "" {
		return fmt.Errorf("插件 manifest 缺少 name")
	}
	if strings.Contains(name, "--") || !pluginNameRe.MatchString(name) {
		return fmt.Errorf("插件名 %q 非法：仅允许小写字母、数字与连字符，且不能以连字符开头/结尾或连续出现", name)
	}
	return nil
}

// parseVersion 读取字符串版本号；缺省或非字符串返回空串。
func parseVersion(raw json.RawMessage) string {
	if !hasJSON(raw) {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return ""
	}
	return strings.TrimSpace(s)
}

// hasJSON 报告 raw 是否提供了非 null 的值。
func hasJSON(raw json.RawMessage) bool {
	t := strings.TrimSpace(string(raw))
	return t != "" && t != "null"
}

func (b *Bundle) warnf(format string, args ...any) {
	b.Warnings = append(b.Warnings, fmt.Sprintf(format, args...))
}

// resolveComponentPath 把 manifest 中的相对路径解析到插件根内，拒绝绝对路径、.. 与链接逃逸。
func resolveComponentPath(root, rel string) (string, error) {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return "", fmt.Errorf("组件路径为空")
	}
	cleaned := filepath.Clean(filepath.FromSlash(strings.ReplaceAll(rel, "\\", "/")))
	if filepath.IsAbs(cleaned) || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("组件路径 %q 超出插件目录", rel)
	}
	if cleaned == "." {
		return root, nil
	}
	lexical := filepath.Join(root, cleaned)
	if workspace.HasLinkComponent(root, lexical) {
		return "", fmt.Errorf("组件路径 %q 不能经过链接", rel)
	}
	abs, err := workspace.SafePath(root, cleaned)
	if err != nil {
		return "", fmt.Errorf("组件路径 %q 超出插件目录", rel)
	}
	return abs, nil
}

// rawPathList 解析 "skills": "./x" 或 ["./x", "./y"]。
func rawPathList(raw json.RawMessage) ([]string, error) {
	if !hasJSON(raw) {
		return nil, nil
	}
	var one string
	if err := json.Unmarshal(raw, &one); err == nil {
		return []string{one}, nil
	}
	var many []string
	if err := json.Unmarshal(raw, &many); err == nil {
		return many, nil
	}
	return nil, fmt.Errorf("路径字段必须是字符串或字符串数组")
}

// loadSkillDir 严格解析一个技能目录（SKILL.md 必须在目录顶层，经 ParseSKILLMD 校验）。
func loadSkillDir(dir, expectedName string) (SkillRef, error) {
	md := filepath.Join(dir, "SKILL.md")
	if workspace.HasLinkComponent(dir, md) {
		return SkillRef{}, fmt.Errorf("SKILL.md 不能是链接")
	}
	data, err := readFileLimited(md, maxPluginDocSize, "SKILL.md")
	if err != nil {
		if os.IsNotExist(err) {
			return SkillRef{}, fmt.Errorf("缺少 SKILL.md: %w", err)
		}
		return SkillRef{}, fmt.Errorf("读取 SKILL.md 失败: %w", err)
	}
	fm, _, err := skill.ParseSKILLMD(data)
	if err != nil {
		return SkillRef{}, fmt.Errorf("SKILL.md 校验失败: %w", err)
	}
	if expectedName != "" && fm.Name != expectedName {
		return SkillRef{}, fmt.Errorf("SKILL.md 的 name（%s）与技能目录名（%s）不一致", fm.Name, expectedName)
	}
	return SkillRef{Name: fm.Name, Dir: dir}, nil
}

// collectSkills 汇总插件技能：默认 skills/ 目录 + manifest 声明的路径（追加语义）+ 根 SKILL.md。
func collectSkills(root string, rawSkills json.RawMessage) ([]SkillRef, error) {
	var out []SkillRef
	seenDir := map[string]bool{}
	seenName := map[string]bool{}
	add := func(ref SkillRef) error {
		if seenName[ref.Name] {
			return fmt.Errorf("插件内技能重名：%s", ref.Name)
		}
		seenName[ref.Name] = true
		if !seenDir[ref.Dir] {
			seenDir[ref.Dir] = true
			out = append(out, ref)
		}
		return nil
	}

	// scanDir 扫描一个技能根目录：目录本身是技能，或包含若干技能子目录。
	scanDir := func(dir string) error {
		if st, err := os.Stat(filepath.Join(dir, "SKILL.md")); err == nil && st.Mode().IsRegular() {
			parent := filepath.Base(dir)
			expected := parent
			if dir == root {
				expected = "" // 插件根直接当技能时，以 frontmatter.name 为准
			}
			ref, err := loadSkillDir(dir, expected)
			if err != nil {
				return err
			}
			return add(ref)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return fmt.Errorf("读取技能目录失败: %w", err)
		}
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			sub := filepath.Join(dir, e.Name())
			if _, err := os.Stat(filepath.Join(sub, "SKILL.md")); err != nil {
				continue // 普通资源目录不是技能
			}
			ref, err := loadSkillDir(sub, e.Name())
			if err != nil {
				return err
			}
			if err := add(ref); err != nil {
				return err
			}
		}
		return nil
	}

	defaultDir := filepath.Join(root, "skills")
	if _, err := os.Lstat(defaultDir); err == nil {
		if workspace.HasLinkComponent(root, defaultDir) {
			return nil, fmt.Errorf("skills 目录不能是链接")
		}
		if st, err := os.Stat(defaultDir); err == nil && st.IsDir() {
			if err := scanDir(defaultDir); err != nil {
				return nil, err
			}
		}
	}

	paths, err := rawPathList(rawSkills)
	if err != nil {
		return nil, fmt.Errorf("skills 字段非法: %w", err)
	}
	for _, p := range paths {
		dir, err := resolveComponentPath(root, p)
		if err != nil {
			return nil, err
		}
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			return nil, fmt.Errorf("技能路径不存在或不是目录: %s", p)
		}
		if err := scanDir(dir); err != nil {
			return nil, err
		}
	}

	// Claude 约定：根目录直接放 SKILL.md 时视为单个技能（默认 skills/ 不存在时）。
	if len(out) == 0 && len(paths) == 0 {
		if st, err := os.Stat(filepath.Join(root, "SKILL.md")); err == nil && st.Mode().IsRegular() {
			ref, err := loadSkillDir(root, "")
			if err != nil {
				return nil, err
			}
			if err := add(ref); err != nil {
				return nil, err
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// collectMCPServers 汇总 MCP 配置：根 .mcp.json / mcp.json + manifest mcpServers（路径或内联，后者覆盖同名）。
// 单个服务器语义非法时跳过该服务器并经 warn 记录原因，不影响其余服务器与插件其他能力；
// 链接/越界、超限读取、JSON 语法损坏或服务器映射结构类型错误等安全/结构问题仍整体报错。
func collectMCPServers(root, dataDir string, rawMCP json.RawMessage, v varCtx, warn func(string, ...any)) ([]MCPServer, error) {
	acc := map[string]MCPServer{}

	// 默认文件：.mcp.json 先加载，mcp.json（可移植布局）后加载覆盖同名。
	for _, rel := range []string{".mcp.json", "mcp.json"} {
		p := filepath.Join(root, rel)
		st, err := os.Lstat(p)
		if err != nil {
			continue
		}
		if st.Mode()&os.ModeSymlink != 0 || workspace.HasLinkComponent(root, p) {
			return nil, fmt.Errorf("%s 不能是链接", rel)
		}
		if !st.Mode().IsRegular() {
			continue
		}
		file, err := readFileLimited(p, maxPluginDocSize, rel)
		if err != nil {
			return nil, fmt.Errorf("读取 %s 失败: %w", rel, err)
		}
		if err := decodeMCPFile(file, rel, v, acc, warn); err != nil {
			return nil, fmt.Errorf("%s: %w", rel, err)
		}
	}

	// manifest mcpServers：路径（字符串/数组）或内联对象。
	if hasJSON(rawMCP) {
		var one string
		if err := json.Unmarshal(rawMCP, &one); err == nil {
			if err := loadMCPFileRef(root, v, one, acc, warn); err != nil {
				return nil, err
			}
		} else {
			var arr []json.RawMessage
			if err := json.Unmarshal(rawMCP, &arr); err == nil {
				for i, item := range arr {
					label := fmt.Sprintf("mcpServers[%d]", i)
					var s string
					if err := json.Unmarshal(item, &s); err == nil {
						if err := loadMCPFileRef(root, v, s, acc, warn); err != nil {
							return nil, fmt.Errorf("%s: %w", label, err)
						}
						continue
					}
					if err := decodeInlineMCP(item, label, v, acc, warn); err != nil {
						return nil, fmt.Errorf("%s: %w", label, err)
					}
				}
			} else if err := decodeInlineMCP(rawMCP, "mcpServers", v, acc, warn); err != nil {
				return nil, fmt.Errorf("mcpServers 字段非法: %w", err)
			}
		}
	}

	out := make([]MCPServer, 0, len(acc))
	for _, s := range acc {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// loadMCPFileRef 读取 manifest 中指向的 MCP JSON 文件（相对插件根）。
func loadMCPFileRef(root string, v varCtx, rel string, acc map[string]MCPServer, warn func(string, ...any)) error {
	p, err := resolveComponentPath(root, rel)
	if err != nil {
		return err
	}
	st, err := os.Lstat(p)
	if err != nil || !st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("MCP 配置文件不存在或不是普通文件: %s", rel)
	}
	if workspace.HasLinkComponent(root, p) {
		return fmt.Errorf("MCP 配置文件 %s 不能经过链接", rel)
	}
	data, err := readFileLimited(p, maxPluginDocSize, rel)
	if err != nil {
		return fmt.Errorf("读取 MCP 配置 %s 失败: %w", rel, err)
	}
	return decodeMCPFile(data, rel, v, acc, warn)
}

// decodeMCPFile 解析 MCP JSON 文件：支持 {"mcpServers": {...}} 与直接服务器映射。
// JSON 语法损坏或顶层不是对象映射时返回结构性错误。
func decodeMCPFile(data []byte, label string, v varCtx, acc map[string]MCPServer, warn func(string, ...any)) error {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return fmt.Errorf("MCP 配置 JSON 解析失败: %w", err)
	}
	if inner, ok := top["mcpServers"]; ok {
		return decodeInlineMCP(inner, label, v, acc, warn)
	}
	return decodeInlineMCP(data, label, v, acc, warn)
}

// decodeInlineMCP 解析服务器名到配置的映射。
// 映射本身不是 JSON 对象时返回结构性错误；单个服务器 parseMCPServer 语义校验失败时
// 只跳过该服务器并追加告警，同名更早加载的合法配置保留。
func decodeInlineMCP(raw json.RawMessage, label string, v varCtx, acc map[string]MCPServer, warn func(string, ...any)) error {
	var servers map[string]json.RawMessage
	if err := json.Unmarshal(raw, &servers); err != nil {
		return fmt.Errorf("MCP 服务器映射必须是对象: %w", err)
	}
	// 固定遍历顺序，保证多条告警的输出顺序稳定可预期。
	names := make([]string, 0, len(servers))
	for name := range servers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		srv, err := parseMCPServer(name, servers[name], v)
		if err != nil {
			warn("%s: 跳过非法 MCP 服务器: %v", label, err)
			continue
		}
		acc[srv.Name] = srv
	}
	return nil
}

// parseMCPServer 把单个服务器配置归一化成 MCPServer，并做传输与必填校验。
// 返回的错误均视为该服务器的语义错误（由调用方决定跳过并告警），不包含路径或文件系统安全校验。
func parseMCPServer(name string, raw json.RawMessage, v varCtx) (MCPServer, error) {
	if err := validateServerName(name); err != nil {
		return MCPServer{}, fmt.Errorf("MCP 服务器%w", err)
	}
	var rs rawMCPServer
	if err := json.Unmarshal(raw, &rs); err != nil {
		return MCPServer{}, fmt.Errorf("MCP 服务器 %q 配置解析失败: %w", name, err)
	}
	transport := strings.ToLower(strings.TrimSpace(rs.Type))
	if transport == "" {
		if strings.TrimSpace(rs.Command) != "" {
			transport = "stdio"
		} else if strings.TrimSpace(rs.URL) != "" {
			transport = "http"
		}
	} else {
		// Agent Plugins 的 streamable-http 与 Codex 的 streamable_http 均归一为内部 http。
		switch strings.NewReplacer("-", "", "_", "").Replace(transport) {
		case "streamablehttp":
			transport = "http"
		}
	}
	switch transport {
	case "stdio", "sse", "http":
	default:
		return MCPServer{}, fmt.Errorf("MCP 服务器 %q 使用了不支持的传输类型 %q", name, transport)
	}
	srv := MCPServer{
		Name:      name,
		Transport: transport,
		Command:   v.expand(strings.TrimSpace(rs.Command)),
		Args:      v.expandSlice(rs.Args),
		URL:       v.expand(strings.TrimSpace(rs.URL)),
		Headers:   map[string]string{},
	}
	if transport == "stdio" {
		if srv.Command == "" {
			return MCPServer{}, fmt.Errorf("MCP 服务器 %q（stdio）缺少 command", name)
		}
		env, err := parseMCPEnv(rs.Env)
		if err != nil {
			return MCPServer{}, fmt.Errorf("MCP 服务器 %q 的 env 非法: %w", name, err)
		}
		srv.Env = v.expandSlice(env)
		if !hasEnvKey(srv.Env, "CLAUDE_PLUGIN_ROOT") {
			srv.Env = append(srv.Env, "CLAUDE_PLUGIN_ROOT="+filepath.ToSlash(v.root))
		}
		if !hasEnvKey(srv.Env, "CLAUDE_PLUGIN_DATA") {
			srv.Env = append(srv.Env, "CLAUDE_PLUGIN_DATA="+filepath.ToSlash(v.dataDir))
		}
	} else {
		if srv.URL == "" {
			return MCPServer{}, fmt.Errorf("MCP 服务器 %q（%s）缺少 url", name, transport)
		}
		// 未配置的 userConfig 占位符保留原样：允许加载，由启用前必填校验拦截。
		if !strings.Contains(srv.URL, "${user_config.") {
			u, err := url.Parse(srv.URL)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return MCPServer{}, fmt.Errorf("MCP 服务器 %q 的 url 非法（仅支持 http/https 且需包含主机名）", name)
			}
		}
		for k, val := range rs.Headers {
			srv.Headers[k] = v.expand(val)
		}
	}
	return srv, nil
}

// parseMCPEnv 解析插件 MCP 的 env 对象映射（字符串键值对），返回排序后的 KEY=VALUE 列表。
func parseMCPEnv(raw json.RawMessage) ([]string, error) {
	if !hasJSON(raw) {
		return nil, nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, fmt.Errorf("env 必须是字符串值的对象映射: %w", err)
	}
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		trimmed := strings.TrimSpace(string(obj[k]))
		if !strings.HasPrefix(trimmed, `"`) {
			return nil, fmt.Errorf("环境变量 %s 的值必须是字符串", k)
		}
		var s string
		if err := json.Unmarshal(obj[k], &s); err != nil {
			return nil, fmt.Errorf("环境变量 %s 的值必须是字符串", k)
		}
		out = append(out, k+"="+s)
	}
	return out, nil
}

func hasEnvKey(env []string, key string) bool {
	prefix := key + "="
	for _, e := range env {
		if strings.HasPrefix(e, prefix) {
			return true
		}
	}
	return false
}

// varCtx 是插件变量展开上下文：路径变量 + userConfig 值。
type varCtx struct {
	root    string
	dataDir string
	user    map[string]string
}

// expand 展开插件路径变量（${CLAUDE_PLUGIN_ROOT} / ${PLUGIN_ROOT} / ${CODEX_PLUGIN_ROOT} / data 变量）
// 与 userConfig 变量（${user_config.KEY}）；未配置的 userConfig 占位符保留原样。
// 单次扫描替换：替换进去的用户配置值不再被回扫，避免 `${user_config.*}` 相互注入。
func (v varCtx) expand(s string) string {
	if !strings.Contains(s, "${") {
		return s
	}
	rootSlash := filepath.ToSlash(v.root)
	dataSlash := filepath.ToSlash(v.dataDir)
	var sb strings.Builder
	sb.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] != '$' {
			sb.WriteByte(s[i])
			i++
			continue
		}
		if strings.HasPrefix(s[i:], "${") {
			if end := strings.IndexByte(s[i+2:], '}'); end >= 0 {
				token := s[i+2 : i+2+end]
				switch {
				case token == "CLAUDE_PLUGIN_ROOT" || token == "PLUGIN_ROOT" || token == "CODEX_PLUGIN_ROOT":
					sb.WriteString(rootSlash)
					i += len(token) + 3
					continue
				case token == "CLAUDE_PLUGIN_DATA" || token == "PLUGIN_DATA":
					sb.WriteString(dataSlash)
					i += len(token) + 3
					continue
				case strings.HasPrefix(token, "user_config."):
					if val, ok := v.user[strings.TrimPrefix(token, "user_config.")]; ok {
						sb.WriteString(val)
						i += len(token) + 3
						continue
					}
				}
			}
		}
		sb.WriteByte(s[i])
		i++
	}
	return sb.String()
}

func (v varCtx) expandSlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = v.expand(s)
	}
	return out
}

// normalizePluginHook 复用用户脚本 hook 的统一校验/规范化（事件、matcher、失败策略、
// 超时与 Windows shell 参数安全边界），保证插件 hooks 与配置页 hooks 同一口径。
func normalizePluginHook(h Hook) (Hook, error) {
	norm, err := hooks.NormalizeScriptHookConfig(hooks.ScriptHookConfig{
		Event:          h.Event,
		Command:        h.Command,
		Args:           h.Args,
		Matcher:        h.Matcher,
		Shell:          h.Shell,
		OnFailure:      h.OnFailure,
		TimeoutSeconds: h.TimeoutSeconds,
	})
	if err != nil {
		return Hook{}, err
	}
	return Hook{
		Event:          norm.Event,
		Command:        norm.Command,
		Args:           norm.Args,
		Matcher:        norm.Matcher,
		Shell:          norm.Shell,
		OnFailure:      norm.OnFailure,
		TimeoutSeconds: norm.TimeoutSeconds,
	}, nil
}

// collectHooks 汇总插件 hooks：默认 hooks/hooks.json 与根 hooks.json、manifest hooks、extensions.com.openai.hooks。
// 同时识别 Claude/Codex 的 { "hooks": { Event: [...] } } 与直接事件映射。
// 布局语义：
//   - Claude 布局（.claude-plugin/plugin.json）：默认 hooks 文件与 manifest hooks 追加合并。
//   - 根 plugin.json 布局（Agent Plugins / Codex）：manifest 显式声明非空 hooks 时以其为准，覆盖默认 hooks 文件；
//     未声明或为空（null/""/[]/{}）时仍加载默认 hooks 文件。
//
// 所有来源均按 Event|Matcher|Command|Args 去重；extensions.com.openai.hooks 始终作为显式扩展追加合并。
func collectHooks(root, dataDir string, raw rawManifest, v varCtx, claudeLayout bool, warn func(string, ...any)) ([]Hook, error) {
	var out []Hook
	seen := map[string]bool{}
	add := func(h Hook) {
		key := strings.Join([]string{h.Event, h.Matcher, h.Command, strings.Join(h.Args, "\x00")}, "|")
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, h)
	}

	hasManifestHooks := hasNonEmptyHookRef(raw.Hooks)
	// 默认 hooks 文件：Claude 布局始终加载；根 plugin.json 布局仅在未声明非空 manifest hooks 时加载。
	if claudeLayout || !hasManifestHooks {
		for _, rel := range []string{"hooks/hooks.json", "hooks.json"} {
			if err := loadDefaultHooksFile(root, rel, v, add, warn); err != nil {
				return nil, err
			}
		}
	}

	// manifest hooks（路径 / 数组 / 内联对象，内联对象兼容带或不带顶层 "hooks" 包裹）；
	// 空值（null/""/[]/{}）视同未声明，交由上方默认文件逻辑处理。
	if hasManifestHooks {
		if err := decodeHookRef(raw.Hooks, "hooks", root, v, add, warn); err != nil {
			return nil, err
		}
	}
	// Codex：extensions.com.openai.hooks
	if extRaw, ok := raw.Extensions["com.openai"]; ok && hasJSON(extRaw) {
		var ext rawOpenAIExtension
		if err := json.Unmarshal(extRaw, &ext); err != nil {
			return nil, fmt.Errorf("extensions.com.openai 解析失败: %w", err)
		}
		if hasJSON(ext.Hooks) {
			if err := decodeHookRef(ext.Hooks, "extensions.com.openai.hooks", root, v, add, warn); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// loadDefaultHooksFile 读取并解析一个默认位置的 hooks 文件；文件不存在时静默跳过，
// 存在但为链接、超限或内容非法时返回错误（安全与结构边界不降级）。
func loadDefaultHooksFile(root, rel string, v varCtx, add func(Hook), warn func(string, ...any)) error {
	p := filepath.Join(root, filepath.FromSlash(rel))
	st, err := os.Lstat(p)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("读取 %s 失败: %w", rel, err)
	}
	if st.Mode()&os.ModeSymlink != 0 || workspace.HasLinkComponent(root, p) {
		return fmt.Errorf("%s 不能是链接", rel)
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("%s 不是普通文件", rel)
	}
	data, err := readFileLimited(p, maxPluginDocSize, rel)
	if err != nil {
		return fmt.Errorf("读取 %s 失败: %w", rel, err)
	}
	if err := decodeHookFile(data, v, add, warn); err != nil {
		return fmt.Errorf("%s: %w", rel, err)
	}
	return nil
}

// hasNonEmptyHookRef 判断 manifest hooks 是否显式声明了非空引用（非空字符串路径、非空数组或非空对象）。
func hasNonEmptyHookRef(raw json.RawMessage) bool {
	if !hasJSON(raw) {
		return false
	}
	trimmed := strings.TrimSpace(string(raw))
	switch trimmed[0] {
	case '"':
		var s string
		return json.Unmarshal(raw, &s) == nil && strings.TrimSpace(s) != ""
	case '[':
		var arr []json.RawMessage
		return json.Unmarshal(raw, &arr) == nil && len(arr) > 0
	case '{':
		var obj map[string]json.RawMessage
		return json.Unmarshal(raw, &obj) == nil && len(obj) > 0
	default:
		// 数字、布尔等非法类型交由 decodeHookRef 按结构错误处理。
		return true
	}
}

// decodeHookRef 处理 hooks 字段的三种形态：路径字符串、数组（路径或内联）、内联对象。
// 内联对象（含数组中的内联项）若带顶层 "hooks" 键则先解开该层再解析事件映射，
// 因此 Codex 的 {"hooks": {...}} 与 Claude 的 {...} 两种内联写法都能正确加载。
func decodeHookRef(raw json.RawMessage, label, root string, v varCtx, add func(Hook), warn func(string, ...any)) error {
	var one string
	if err := json.Unmarshal(raw, &one); err == nil {
		return decodeHookFileByRef(one, label, root, v, add, warn)
	}
	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err == nil {
		for i, item := range arr {
			var s string
			if err := json.Unmarshal(item, &s); err == nil {
				if err := decodeHookFileByRef(s, fmt.Sprintf("%s[%d]", label, i), root, v, add, warn); err != nil {
					return err
				}
				continue
			}
			if err := decodeHookObject(unwrapInlineHookObject(item), v, add, warn); err != nil {
				return fmt.Errorf("%s[%d]: %w", label, i, err)
			}
		}
		return nil
	}
	if err := decodeHookObject(unwrapInlineHookObject(raw), v, add, warn); err != nil {
		return fmt.Errorf("%s: %w", label, err)
	}
	return nil
}

// unwrapInlineHookObject 解开内联 hooks 对象外层的 "hooks" 包裹（若存在）。
func unwrapInlineHookObject(raw json.RawMessage) json.RawMessage {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err == nil {
		if inner, ok := obj["hooks"]; ok {
			return inner
		}
	}
	return raw
}

func decodeHookFileByRef(rel, label, root string, v varCtx, add func(Hook), warn func(string, ...any)) error {
	p, err := resolveComponentPath(root, rel)
	if err != nil {
		return err
	}
	st, err := os.Stat(p)
	if err != nil || !st.Mode().IsRegular() {
		return fmt.Errorf("%s: hooks 文件不存在: %s", label, rel)
	}
	data, err := readFileLimited(p, maxPluginDocSize, filepath.Base(p))
	if err != nil {
		return fmt.Errorf("%s: 读取 hooks 文件失败: %w", label, err)
	}
	if err := decodeHookFile(data, v, add, warn); err != nil {
		return fmt.Errorf("%s: %w", label, err)
	}
	return nil
}

// decodeHookFile 解析 hooks JSON 文件（外部规范要求顶层 "hooks" 字段包裹事件映射）。
func decodeHookFile(data []byte, v varCtx, add func(Hook), warn func(string, ...any)) error {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return fmt.Errorf("hooks JSON 解析失败: %w", err)
	}
	inner, ok := top["hooks"]
	if !ok {
		return fmt.Errorf("hooks 文件缺少顶层 hooks 字段")
	}
	return decodeHookObject(inner, v, add, warn)
}

// decodeHookObject 解析事件映射：事件名 → Claude/Codex matcher 块数组或 Agent Plugins 直接 handler 对象数组。
func decodeHookObject(raw json.RawMessage, v varCtx, add func(Hook), warn func(string, ...any)) error {
	var events map[string]json.RawMessage
	if err := json.Unmarshal(raw, &events); err != nil {
		return fmt.Errorf("hooks 配置必须是事件映射: %w", err)
	}
	keys := make([]string, 0, len(events))
	for k := range events {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, ev := range keys {
		canon, ok := pluginHookEvents[strings.ToLower(strings.NewReplacer("_", "", "-", "").Replace(ev))]
		if !ok {
			warn("跳过不支持的 hook 事件 %q", ev)
			continue
		}
		var blocks []json.RawMessage
		if err := json.Unmarshal(events[ev], &blocks); err != nil {
			return fmt.Errorf("hook 事件 %s 必须是数组", ev)
		}
		for _, blockRaw := range blocks {
			matcher := ""
			var holder struct {
				Matcher string            `json:"matcher"`
				Hooks   []json.RawMessage `json:"hooks"`
			}
			if err := json.Unmarshal(blockRaw, &holder); err != nil {
				return fmt.Errorf("hook 事件 %s 条目解析失败: %w", ev, err)
			}
			matcher = strings.TrimSpace(holder.Matcher)
			if matcher != "" && matcher != "*" {
				if _, err := regexp.Compile(matcher); err != nil {
					return fmt.Errorf("hook 事件 %s 的 matcher 正则非法: %w", ev, err)
				}
			}
			// 无 hooks 键时是 Agent Plugins portable 直接 handler 对象；显式空 hooks 数组保持为空。
			items := holder.Hooks
			if items == nil {
				items = []json.RawMessage{blockRaw}
			}
			for _, itemRaw := range items {
				var item struct {
					Type      string          `json:"type"`
					Command   string          `json:"command"`
					Args      []string        `json:"args"`
					Timeout   json.RawMessage `json:"timeout"`
					Shell     *bool           `json:"shell"`
					OnFailure string          `json:"onFailure"`
				}
				if err := json.Unmarshal(itemRaw, &item); err != nil {
					return fmt.Errorf("hook 事件 %s 的命令条目解析失败: %w", ev, err)
				}
				typ := strings.ToLower(strings.TrimSpace(item.Type))
				if typ == "" {
					typ = "command"
				}
				if typ != "command" {
					warn("跳过不支持的 hook 类型 %q（事件 %s）", item.Type, ev)
					continue
				}
				cmd := strings.TrimSpace(item.Command)
				if cmd == "" {
					return fmt.Errorf("hook 事件 %s 的命令为空", ev)
				}
				shell := true // 兼容 Claude/Codex 的 command 字符串默认经 shell 执行
				if item.Shell != nil {
					shell = *item.Shell
				}
				timeout, err := parseHookTimeout(item.Timeout)
				if err != nil {
					return fmt.Errorf("hook 事件 %s 配置非法: %w", ev, err)
				}
				h, err := normalizePluginHook(Hook{
					Event:          canon,
					Command:        v.expand(cmd),
					Args:           v.expandSlice(item.Args),
					Matcher:        matcher,
					Shell:          shell,
					OnFailure:      item.OnFailure,
					TimeoutSeconds: timeout,
				})
				if err != nil {
					return fmt.Errorf("hook 事件 %s 配置非法: %w", ev, err)
				}
				add(h)
			}
		}
	}
	return nil
}

// parseHookTimeout 解析 timeout 秒数：缺省/0/非法格式取默认，负数报错，
// 超过上限收敛到 maxHookTimeoutSeconds（与配置页 hooks 校验口径一致）。
func parseHookTimeout(raw json.RawMessage) (int, error) {
	if !hasJSON(raw) {
		return defaultHookTimeoutSeconds, nil
	}
	var n json.Number
	if err := json.Unmarshal(raw, &n); err != nil {
		return defaultHookTimeoutSeconds, nil
	}
	if v, err := n.Int64(); err == nil {
		if v < 0 {
			return 0, fmt.Errorf("超时秒数不能为负")
		}
		if v == 0 {
			return defaultHookTimeoutSeconds, nil
		}
		if v > maxHookTimeoutSeconds {
			return maxHookTimeoutSeconds, nil
		}
		return int(v), nil
	}
	if f, err := n.Float64(); err == nil {
		if f < 0 {
			return 0, fmt.Errorf("超时秒数不能为负")
		}
		if f == 0 {
			return defaultHookTimeoutSeconds, nil
		}
		if f > maxHookTimeoutSeconds {
			return maxHookTimeoutSeconds, nil
		}
		return int(f), nil
	}
	return defaultHookTimeoutSeconds, nil
}
