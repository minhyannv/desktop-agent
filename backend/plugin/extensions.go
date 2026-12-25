package plugin

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"desktop-agent/backend/hooks"
	"desktop-agent/backend/workspace"
)

var (
	commandNameRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,62}[a-z0-9])?$`)
	configKeyRe   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,63}$`)
)

// maxAgentDescriptionRunes 限制插件子代理描述长度，避免超长 frontmatter 进入系统提示。
const maxAgentDescriptionRunes = 500

// markdownFile 是插件内一个待解析的 Markdown 文件。
type markdownFile struct {
	stem string
	path string
	rel  string
}

// collectMarkdownFiles 收集默认目录（commands/ 或 agents/）与 manifest 声明路径中的 *.md 文件。
// 仅做路径与链接校验，不按文件名 stem 预去重：以 frontmatter.name 为准时，
// 最终去重与合法性校验由 collectCommands / collectAgents 在解析后完成。
func collectMarkdownFiles(root, defaultDir string, rawPaths json.RawMessage) ([]markdownFile, error) {
	var out []markdownFile

	add := func(dir, path string) error {
		if workspace.HasLinkComponent(root, path) {
			return fmt.Errorf("文件 %q 不能是链接", filepath.ToSlash(path))
		}
		stem := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		out = append(out, markdownFile{stem: stem, path: path, rel: filepath.Base(path)})
		return nil
	}

	// 默认目录：直接子文件 *.md（忽略隐藏文件与子目录）。
	dir := filepath.Join(root, filepath.FromSlash(defaultDir))
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			if e.IsDir() || strings.HasPrefix(e.Name(), ".") ||
				!strings.EqualFold(filepath.Ext(e.Name()), ".md") {
				continue
			}
			p := filepath.Join(dir, e.Name())
			st, err := os.Stat(p)
			if err != nil || !st.Mode().IsRegular() {
				continue
			}
			if err := add(dir, p); err != nil {
				return nil, fmt.Errorf("%s/%s: %w", defaultDir, e.Name(), err)
			}
		}
	}

	// manifest 追加路径：文件或目录（目录仅扫一层 *.md）。
	paths, err := rawPathList(rawPaths)
	if err != nil {
		return nil, fmt.Errorf("%s 字段非法: %w", defaultDir, err)
	}
	for _, p := range paths {
		target, err := resolveComponentPath(root, p)
		if err != nil {
			return nil, err
		}
		st, err := os.Stat(target)
		if err != nil {
			return nil, fmt.Errorf("%s 路径不存在: %s", defaultDir, p)
		}
		if st.IsDir() {
			entries, err := os.ReadDir(target)
			if err != nil {
				return nil, fmt.Errorf("读取目录 %s 失败: %w", p, err)
			}
			for _, e := range entries {
				if e.IsDir() || strings.HasPrefix(e.Name(), ".") ||
					!strings.EqualFold(filepath.Ext(e.Name()), ".md") {
					continue
				}
				if err := add(target, filepath.Join(target, e.Name())); err != nil {
					return nil, err
				}
			}
			continue
		}
		if !st.Mode().IsRegular() || !strings.EqualFold(filepath.Ext(target), ".md") {
			return nil, fmt.Errorf("%s 路径必须是 .md 文件或目录: %s", defaultDir, p)
		}
		if err := add(filepath.Dir(target), target); err != nil {
			return nil, err
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].stem != out[j].stem {
			return out[i].stem < out[j].stem
		}
		return out[i].path < out[j].path
	})
	return out, nil
}

// collectCommands 解析 plugins 的 commands/*.md 与 manifest commands 追加路径。
func collectCommands(root string, rawPaths json.RawMessage) ([]Command, error) {
	files, err := collectMarkdownFiles(root, "commands", rawPaths)
	if err != nil {
		return nil, err
	}
	out := make([]Command, 0, len(files))
	seen := map[string]string{}
	for _, f := range files {
		doc, err := readMarkdownDoc(f.path)
		if err != nil {
			return nil, fmt.Errorf("读取命令 %s 失败: %w", f.rel, err)
		}
		name := strings.TrimSpace(doc.frontmatter["name"])
		if name == "" {
			name = f.stem
		}
		if !commandNameRe.MatchString(name) {
			return nil, fmt.Errorf("命令 %s 名称非法（%q）：仅允许小写字母、数字与连字符", f.rel, name)
		}
		if prev, dup := seen[name]; dup {
			return nil, fmt.Errorf("命令名称 %q 重复（%s 与 %s）", name, prev, f.rel)
		}
		seen[name] = f.rel
		if len(doc.body) > 64<<10 {
			return nil, fmt.Errorf("命令 %s 正文超过 64KB 上限", f.rel)
		}
		out = append(out, Command{
			Name:         name,
			Description:  strings.TrimSpace(doc.frontmatter["description"]),
			ArgumentHint: strings.TrimSpace(doc.frontmatter["argument-hint"]),
			Body:         doc.body,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// collectAgents 解析 agents/*.md 与 manifest agents 追加路径。
func collectAgents(root string, rawPaths json.RawMessage) ([]AgentDef, error) {
	files, err := collectMarkdownFiles(root, "agents", rawPaths)
	if err != nil {
		return nil, err
	}
	out := make([]AgentDef, 0, len(files))
	seen := map[string]string{}
	for _, f := range files {
		doc, err := readMarkdownDoc(f.path)
		if err != nil {
			return nil, fmt.Errorf("读取子代理 %s 失败: %w", f.rel, err)
		}
		name := strings.TrimSpace(doc.frontmatter["name"])
		if name == "" {
			name = f.stem
		}
		if !commandNameRe.MatchString(name) {
			return nil, fmt.Errorf("子代理 %s 名称非法（%q）：仅允许小写字母、数字与连字符", f.rel, name)
		}
		if prev, dup := seen[name]; dup {
			return nil, fmt.Errorf("子代理名称 %q 重复（%s 与 %s）", name, prev, f.rel)
		}
		seen[name] = f.rel
		if len(doc.body) > 64<<10 {
			return nil, fmt.Errorf("子代理 %s 提示正文超过 64KB 上限", f.rel)
		}
		desc := strings.TrimSpace(doc.frontmatter["description"])
		if len([]rune(desc)) > maxAgentDescriptionRunes {
			desc = string([]rune(desc)[:maxAgentDescriptionRunes])
		}
		maxTurns, err := parseAgentMaxTurns(doc.frontmatter)
		if err != nil {
			return nil, fmt.Errorf("子代理 %s 的 max_turns 非法: %w", f.rel, err)
		}
		out = append(out, AgentDef{
			Name:        name,
			Description: desc,
			Tools:       parseAgentTools(doc.frontmatter["tools"]),
			Model:       strings.TrimSpace(doc.frontmatter["model"]),
			Prompt:      doc.body,
			MaxTurns:    maxTurns,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// 插件子代理轮次上限：默认 30 轮（未配置时由运行时使用），允许 1-100 轮。
const (
	agentMaxTurnsLimit = 100
)

// parseAgentMaxTurns 解析 frontmatter 的 max_turns（兼容 maxTurns 别名）；缺省/空返回 0（使用默认值）。
func parseAgentMaxTurns(frontmatter map[string]string) (int, error) {
	raw := strings.TrimSpace(frontmatter["max_turns"])
	if raw == "" {
		raw = strings.TrimSpace(frontmatter["maxTurns"])
	}
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("需为 1-%d 的整数（当前为 %q）", agentMaxTurnsLimit, raw)
	}
	if n < 1 || n > agentMaxTurnsLimit {
		return 0, fmt.Errorf("需在 1-%d 之间（当前为 %d）", agentMaxTurnsLimit, n)
	}
	return n, nil
}

// parseAgentTools 解析 frontmatter.tools（逗号或空白分隔），并复用 hooks.ToolAliases 做 Claude 工具名别名映射。
func parseAgentTools(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n'
	})
	seen := map[string]bool{}
	var out []string
	for _, f := range fields {
		f = strings.TrimSpace(strings.Trim(f, `"'`))
		if f == "" {
			continue
		}
		f = hooks.CanonicalToolName(f)
		if seen[f] {
			continue
		}
		seen[f] = true
		out = append(out, f)
	}
	return out
}

// collectUserConfig 解析 manifest.userConfig：对象映射 key → 字段声明。
// 字段类型支持 string / number / boolean / directory / file；未知类型报错。
func collectUserConfig(raw json.RawMessage) ([]UserConfigField, error) {
	if !hasJSON(raw) {
		return nil, nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, fmt.Errorf("userConfig 必须是对象映射: %w", err)
	}
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := make([]UserConfigField, 0, len(keys))
	for _, key := range keys {
		if !configKeyRe.MatchString(key) {
			return nil, fmt.Errorf("userConfig 键 %q 非法：仅允许字母、数字、下划线与连字符，且以字母开头", key)
		}
		var rf struct {
			Type        string          `json:"type"`
			Title       string          `json:"title"`
			Description string          `json:"description"`
			Default     json.RawMessage `json:"default"`
			Required    bool            `json:"required"`
			Sensitive   bool            `json:"sensitive"`
			Multiple    bool            `json:"multiple"`
			Options     []string        `json:"options"`
			Enum        []string        `json:"enum"`
		}
		if err := json.Unmarshal(obj[key], &rf); err != nil {
			return nil, fmt.Errorf("userConfig.%s 解析失败: %w", key, err)
		}
		typ := strings.ToLower(strings.TrimSpace(rf.Type))
		if typ == "" {
			typ = "string"
		}
		switch typ {
		case "string", "number", "boolean", "directory", "file":
		default:
			return nil, fmt.Errorf("userConfig.%s 的类型 %q 不支持（支持 string/number/boolean/directory/file）", key, rf.Type)
		}
		field := UserConfigField{
			Key:         key,
			Type:        typ,
			Title:       strings.TrimSpace(rf.Title),
			Description: strings.TrimSpace(rf.Description),
			Required:    rf.Required,
			Sensitive:   rf.Sensitive,
			Multiple:    rf.Multiple,
			Options:     append(append([]string(nil), rf.Options...), rf.Enum...),
		}
		if field.Title == "" {
			field.Title = key
		}
		if hasJSON(rf.Default) {
			var def any
			if err := json.Unmarshal(rf.Default, &def); err != nil {
				return nil, fmt.Errorf("userConfig.%s 的 default 非法: %w", key, err)
			}
			norm, err := normalizeUserConfigValue(field, def)
			if err != nil {
				return nil, fmt.Errorf("userConfig.%s 的 default 非法: %w", key, err)
			}
			field.Default = norm
		}
		out = append(out, field)
	}
	return out, nil
}

// validateSubagentAccessName 拒绝跨插件限定名（plugin__server / plugin:skill）：
// subagentAccess 只能引用本插件自己的原始 MCP 服务器名或技能名。
func validateSubagentAccessName(label, name string) error {
	if strings.Contains(name, "__") || strings.Contains(name, ":") {
		return fmt.Errorf("subagentAccess.%s 只能引用本插件的原始名称，不能包含跨插件限定符：%q", label, name)
	}
	return nil
}

// parseSubagentAccess 解析 manifest.subagentAccess：
//   - mcpServers / skills 可为 true、false、"*"、字符串数组或单个字符串。
//   - 条目只能是本插件的原始名称（拒绝跨插件限定名 __ / :）。
//   - 未声明或 false 表示不对子代理开放。
func parseSubagentAccess(raw json.RawMessage) (SubagentAccess, error) {
	var out SubagentAccess
	if !hasJSON(raw) {
		return out, nil
	}
	var obj struct {
		MCPServers json.RawMessage `json:"mcpServers"`
		Skills     json.RawMessage `json:"skills"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return out, fmt.Errorf("subagentAccess 必须是对象: %w", err)
	}
	parseList := func(label string, raw json.RawMessage) (list []string, all bool, err error) {
		if !hasJSON(raw) {
			return nil, false, nil
		}
		var b bool
		if err := json.Unmarshal(raw, &b); err == nil {
			return nil, b, nil
		}
		var one string
		if err := json.Unmarshal(raw, &one); err == nil {
			one = strings.TrimSpace(one)
			if one == "*" {
				return nil, true, nil
			}
			if one == "" {
				return nil, false, nil
			}
			if err := validateSubagentAccessName(label, one); err != nil {
				return nil, false, err
			}
			return []string{one}, false, nil
		}
		var arr []string
		if err := json.Unmarshal(raw, &arr); err != nil {
			return nil, false, fmt.Errorf("subagentAccess.%s 必须是布尔值、\"*\" 或字符串数组", label)
		}
		wildcard := false
		for _, item := range arr {
			item = strings.TrimSpace(item)
			if item == "" {
				continue
			}
			if item == "*" {
				wildcard = true
				continue
			}
			if err := validateSubagentAccessName(label, item); err != nil {
				return nil, false, err
			}
			if !wildcard {
				list = append(list, item)
			}
		}
		if wildcard {
			return nil, true, nil
		}
		return list, false, nil
	}
	var err error
	out.MCPServers, out.AllMCPServers, err = parseList("mcpServers", obj.MCPServers)
	if err != nil {
		return out, err
	}
	out.Skills, out.AllSkills, err = parseList("skills", obj.Skills)
	if err != nil {
		return out, err
	}
	return out, nil
}

// normalizeUserConfigValue 校验并按字段类型归一化一个配置值。
func normalizeUserConfigValue(f UserConfigField, v any) (any, error) {
	if f.Multiple {
		list, ok := v.([]any)
		if !ok {
			if ss, ok2 := v.([]string); ok2 {
				list = make([]any, len(ss))
				for i, s := range ss {
					list[i] = s
				}
			} else {
				return nil, fmt.Errorf("需要数组值")
			}
		}
		out := make([]any, 0, len(list))
		for i, item := range list {
			norm, err := normalizeUserConfigScalar(f, item)
			if err != nil {
				return nil, fmt.Errorf("第 %d 项：%w", i+1, err)
			}
			out = append(out, norm)
		}
		return out, nil
	}
	return normalizeUserConfigScalar(f, v)
}

func normalizeUserConfigScalar(f UserConfigField, v any) (any, error) {
	switch f.Type {
	case "boolean":
		if b, ok := v.(bool); ok {
			return b, nil
		}
		return nil, fmt.Errorf("需要布尔值")
	case "number":
		switch x := v.(type) {
		case float64:
			return x, nil
		case int:
			return float64(x), nil
		case int64:
			return float64(x), nil
		case json.Number:
			num, err := x.Float64()
			if err != nil {
				return nil, fmt.Errorf("需要数字")
			}
			return num, nil
		default:
			return nil, fmt.Errorf("需要数字")
		}
	default: // string / directory / file
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("需要字符串")
		}
		if f.Type == "directory" || f.Type == "file" {
			s = strings.TrimSpace(s)
		}
		return s, nil
	}
}

// effectiveUserConfig 合并默认值与已存值（已存值为空串不覆盖默认值）。
func effectiveUserConfig(fields []UserConfigField, stored map[string]any) map[string]any {
	out := map[string]any{}
	for _, f := range fields {
		if f.Default != nil {
			out[f.Key] = f.Default
		}
	}
	for k, v := range stored {
		out[k] = v
	}
	return out
}

// configValueEmpty 判断已生效配置值是否视为未填写。
func configValueEmpty(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(x) == ""
	case []any:
		return len(x) == 0
	case []string:
		return len(x) == 0
	default:
		return false
	}
}

// MissingUserConfig 返回必填但尚未配置的字段键（按声明顺序）。
func MissingUserConfig(fields []UserConfigField, stored map[string]any) []string {
	effective := effectiveUserConfig(fields, stored)
	var missing []string
	for _, f := range fields {
		if !f.Required {
			continue
		}
		if configValueEmpty(effective[f.Key]) {
			missing = append(missing, f.Key)
		}
	}
	return missing
}
