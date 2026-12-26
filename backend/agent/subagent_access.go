package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/openai/openai-go/v3"

	"desktop-agent/backend/skill"
	"desktop-agent/backend/tools"
)

// subagentSkills 是技能目录的子代理受限视图：用户技能始终可见，
// 插件技能仅在插件声明对子代理开放（或通配）时可见、可加载。
type subagentSkills struct {
	catalog SkillTreeCatalog
	allow   func(string) bool
}

func (s *subagentSkills) ListXML() string {
	return s.catalog.ListXMLFiltered(s.allow)
}

func (s *subagentSkills) LoadSkill(name string) (*skill.Frontmatter, string, error) {
	if s.catalog.IsExternal(name) && !s.allow(name) {
		return nil, "", fmt.Errorf("skill not found: %s", name)
	}
	return s.catalog.LoadSkill(name)
}

func (s *subagentSkills) LoadResource(name, resourcePath string) ([]byte, error) {
	if s.catalog.IsExternal(name) && !s.allow(name) {
		return nil, fmt.Errorf("skill not found: %s", name)
	}
	return s.catalog.LoadResource(name, resourcePath)
}

// subagentAccess 返回指定具名子代理所属插件向它开放的能力集合；
// 默认子代理（def == nil）不授予任何插件能力。
func (a *Agent) subagentAccess(def *SubagentDef) SubagentAccess {
	if a.subagents == nil || def == nil {
		return SubagentAccess{}
	}
	return a.subagents.SubagentAccess(def)
}

// toolAllowed 判断工具是否在具名子代理的 tools 白名单内：
// 空列表表示不额外限制；支持精确名与以 * 结尾的前缀通配。
func toolAllowed(allowList []string, name string) bool {
	if len(allowList) == 0 {
		return true
	}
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

// subagentRuntime 为一次子代理运行组装工具定义与分派表：
// 内置于子代理工具 + 受限技能工具 + 访问策略允许的插件 MCP 工具；
// 具名子代理的 tools 白名单进一步过滤可见与可执行工具。
func (a *Agent) subagentRuntime(def *SubagentDef) (
	defs []openai.ChatCompletionToolUnionParam,
	reg *tools.ToolRegistry,
	mcpHandlers map[string]func(ctx context.Context, args map[string]any) string,
) {
	reg = a.subTools.Clone()
	access := a.subagentAccess(def)
	allow := func(name string) bool { return access.AllSkills || access.Skills[name] }

	if tree, ok := a.catalog.(SkillTreeCatalog); ok {
		view := &subagentSkills{catalog: tree, allow: allow}
		reg.Register(tools.NewLoadSkillTool(view))
		reg.Register(tools.NewListSkillsTool(view))
		reg.Register(tools.NewLoadSkillResourceTool(view))
	}

	var allowTools []string
	if def != nil {
		allowTools = def.Tools
	}
	reserved := map[string]bool{}
	for _, name := range reg.Names() {
		tool := reg.Get(name)
		if tool == nil {
			continue
		}
		reserved[name] = true
		if !a.toolEnabled(name) || !toolAllowed(allowTools, name) {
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
		if !a.toolEnabled(name) || !toolAllowed(allowTools, name) {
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

// subagentSystemPromptFor 组装子代理系统提示：具名代理的提示前缀 + 固定身份 +
// 可选时间说明 + 访问策略过滤后的技能目录说明。
func (a *Agent) subagentSystemPromptFor(def *SubagentDef) string {
	base := fmt.Sprintf(
		"You are a coding agent at %s. "+
			"Complete the task you were given, then return a concise summary. "+
			"Do not delegate further.",
		a.currentWorkDir(),
	)
	if def != nil && strings.TrimSpace(def.Prompt) != "" {
		base = strings.TrimSpace(def.Prompt) + "\n\n" + base
	}
	if soul := a.soulText(); soul != "" {
		base += "\n\n" + renderSoulSection(soul)
	}
	// 时间与技能说明仅在对应工具对本次子代理可用时注入（具名子代理 tools 白名单
	// 可能排除 get_current_time / load_skill，不能向模型下达无法执行的工具指令）。
	allowTools := []string(nil)
	if def != nil {
		allowTools = def.Tools
	}
	if a.subagentHasTimeTool() && toolAllowed(allowTools, "get_current_time") {
		base += "\n\n" + timeSection
	}
	access := a.subagentAccess(def)
	if tree, ok := a.catalog.(SkillTreeCatalog); ok && toolAllowed(allowTools, "load_skill") {
		xml := tree.ListXMLFiltered(func(name string) bool {
			return access.AllSkills || access.Skills[name]
		})
		if xml != "" {
			base += "\n\n" + skillSection + "\n\n" + xml
		}
	}
	return base
}
