package agent

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/openai/openai-go/v3"

	"desktop-agent/backend/config"
	"desktop-agent/backend/skill"
	"desktop-agent/backend/tools"
)

// subagentAccess 返回指定具名子代理可访问的 MCP 服务器集合；
// 默认子代理（def == nil）不授予任何 MCP 访问能力。
func (a *Agent) subagentAccess(def *SubagentDef) SubagentAccess {
	if a.subagents == nil || def == nil {
		return SubagentAccess{}
	}
	return a.subagents.SubagentAccess(def)
}

// toolAllowed 判断工具是否在子代理允许范围内：仅在允许范围内匹配（空列表表示不允许任何工具），
// 支持精确名与以 * 结尾的前缀通配。
func toolAllowed(allowList []string, name string) bool {
	for _, pat := range allowList {
		if pat == name {
			return true
		}
		if strings.HasSuffix(pat, "*") && strings.HasPrefix(name, strings.TrimSuffix(pat, "*")) {
			return true
		}
	}
	return false
}

// subagentToolPolicy 返回子代理的可用工具：默认不开放任何工具，需显式配置。
func subagentToolPolicy(def *SubagentDef) []string {
	if def == nil {
		return nil
	}
	return def.Tools
}

// isSubagentSkillTool 报告工具是否由子代理可用技能自动控制（不再通过可用工具列表勾选）。
func isSubagentSkillTool(name string) bool {
	switch name {
	case "list_skills", "load_skill", "load_skill_resource":
		return true
	}
	return false
}

// SubagentToolNames 返回子代理可用的内置工具名（子代理工具注册表，按名称排序），
// 供前端「可用工具」候选项与「未配置」校验使用，避免前后端各维护一份列表。
func (a *Agent) SubagentToolNames() []string {
	if a == nil || a.subTools == nil {
		return []string{}
	}
	out := make([]string, 0, len(a.subTools.Names()))
	for _, name := range a.subTools.Names() {
		if isSubagentSkillTool(name) {
			continue
		}
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// subagentSkillCatalog 把技能目录限制到指定子代理的可用技能；
// allow 为空集合时不允许任何技能（未配置与显式空列表同义）。
type subagentSkillCatalog struct {
	tree  SkillTreeCatalog
	allow map[string]bool
}

func newSubagentSkillCatalog(tree SkillTreeCatalog, skills []string) subagentSkillCatalog {
	allow := make(map[string]bool, len(skills))
	for _, name := range skills {
		if name = strings.TrimSpace(name); name != "" {
			allow[name] = true
		}
	}
	return subagentSkillCatalog{tree: tree, allow: allow}
}

func (c subagentSkillCatalog) allows(name string) bool {
	return c.allow[name]
}

func (c subagentSkillCatalog) ListXML() string {
	return c.tree.ListXMLFor(func(name string) bool { return c.allow[name] })
}

func (c subagentSkillCatalog) LoadSkill(name string) (*skill.Frontmatter, string, error) {
	if !c.allows(name) {
		return nil, "", fmt.Errorf("skill not found: %s", name)
	}
	return c.tree.LoadSkill(name)
}

func (c subagentSkillCatalog) LoadResource(name, resourcePath string) ([]byte, error) {
	if !c.allows(name) {
		return nil, fmt.Errorf("skill not found: %s", name)
	}
	return c.tree.LoadResource(name, resourcePath)
}

// subagentRuntime 为一次子代理运行组装工具定义与分派表：
// 内置于子代理工具 + 按子代理可用技能过滤的技能工具 + 访问策略允许的 MCP 工具；
// 技能目录与技能工具由该子代理的 skills 可用技能列表控制（空 = 无技能），
// 不再依赖可用工具列表；具名子代理的 tools 可用工具列表过滤其余内置工具。
func (a *Agent) subagentRuntime(def *SubagentDef) (
	defs []openai.ChatCompletionToolUnionParam,
	reg *tools.ToolRegistry,
	mcpHandlers map[string]func(ctx context.Context, args map[string]any) string,
) {
	reg = a.subTools.Clone()
	access := a.subagentAccess(def)

	var skillScope subagentSkillCatalog
	hasSkills := false
	if tree, ok := a.catalog.(SkillTreeCatalog); ok {
		var selected []string
		if def != nil {
			selected = def.Skills
		}
		skillScope = newSubagentSkillCatalog(tree, selected)
		if skillScope.ListXML() != "" {
			hasSkills = true
			reg.Register(tools.NewLoadSkillTool(skillScope))
			reg.Register(tools.NewListSkillsTool(skillScope))
			reg.Register(tools.NewLoadSkillResourceTool(skillScope))
		}
	}

	allowTools := subagentToolPolicy(def)
	reserved := map[string]bool{}
	for _, name := range reg.Names() {
		tool := reg.Get(name)
		if tool == nil {
			continue
		}
		reserved[name] = true
		if !a.toolEnabled(name) {
			continue
		}
		if isSubagentSkillTool(name) {
			if hasSkills {
				defs = append(defs, tool.Definition())
			}
			continue
		}
		if !toolAllowed(allowTools, name) {
			continue
		}
		defs = append(defs, tool.Definition())
	}

	mcpHandlers = map[string]func(ctx context.Context, args map[string]any) string{}
	if a.mcp == nil {
		return defs, reg, mcpHandlers
	}
	subMCP, ok := a.mcp.(SubagentMCPToolbox)
	if !ok || (!access.AllMCPServers && len(access.MCPServers) == 0) {
		return defs, reg, mcpHandlers
	}
	mcpDefs, handlers := subMCP.AssembleSubagentToolPool(reserved, access.MCPServers, access.AllMCPServers)
	for _, d := range mcpDefs {
		if d.OfFunction == nil {
			continue
		}
		name := d.OfFunction.Function.Name
		if !a.toolEnabled(name) {
			continue
		}
		h, ok := handlers[name]
		if !ok {
			continue
		}
		defs = append(defs, d)
		mcpHandlers[name] = h
	}
	return defs, reg, mcpHandlers
}

// defPrompt 返回子代理定义中的自定义提示文本；def 为 nil 时返回空串。
func defPrompt(def *SubagentDef) string {
	if def == nil {
		return ""
	}
	return def.Prompt
}

// subagentSystemPromptFor 组装子代理系统提示：基础身份/自定义提示 +
// 可选技能目录说明（不注入人格、记忆与主 Agent 的工具/子代理目录）。
func (a *Agent) subagentSystemPromptFor(def *SubagentDef) string {
	dir := a.currentWorkDir()
	var base string
	if def == nil || def.Type == config.DefaultSubagentName {
		// 默认子代理：配置中的系统提示就是基础提示本身（未配置时回退内置通用提示），
		// 工作目录作为运行时上下文补充在其后；其余动态片段仍由下方按可用工具追加。
		base = strings.TrimSpace(defPrompt(def))
		if base == "" {
			base = config.DefaultSubagentPrompt
		}
		if dir != "" {
			base += "\n\nWorking directory: " + dir
		}
	} else {
		base = fmt.Sprintf(
			"You are a capable AI assistant working in %s. "+
				"Complete the task you were given, then return a concise summary. "+
				"Do not delegate further.",
			dir,
		)
		if strings.TrimSpace(def.Prompt) != "" {
			base = strings.TrimSpace(def.Prompt) + "\n\n" + base
		}
	}
	// 子代理不注入全局人格；时间通过 get_current_time 工具调用获取，不写额外提示。
	// 技能说明仅在 load_skill 全局可用且该子代理的可用技能非空时注入。
	if tree, ok := a.catalog.(SkillTreeCatalog); ok && a.toolEnabled("load_skill") {
		var selected []string
		if def != nil {
			selected = def.Skills
		}
		scope := newSubagentSkillCatalog(tree, selected)
		if xml := scope.ListXML(); xml != "" {
			base += "\n\n" + xml
		}
	}
	return base
}
