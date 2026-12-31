package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/openai/openai-go/v3"

	"desktop-agent/backend/config"
	"desktop-agent/backend/tools"
)

// subagentAccess 返回指定具名子代理可访问的 MCP 服务器集合；
// 默认子代理（def == nil）不授予任何插件 MCP 能力。
func (a *Agent) subagentAccess(def *SubagentDef) SubagentAccess {
	if a.subagents == nil || def == nil {
		return SubagentAccess{}
	}
	return a.subagents.SubagentAccess(def)
}

// toolAllowed 判断工具是否在子代理允许范围内：仅在白名单内匹配（空列表表示不允许任何工具），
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

// subagentToolPolicy 返回子代理的工具白名单：未指定定义（默认路径）使用内置默认工具集。
func subagentToolPolicy(def *SubagentDef) []string {
	if def == nil {
		return config.DefaultSubagentTools()
	}
	return def.Tools
}

// subagentRuntime 为一次子代理运行组装工具定义与分派表：
// 内置于子代理工具 + 技能工具 + 访问策略允许的 MCP 工具；
// 技能目录对所有子代理统一可见（受全局技能启用开关与工具白名单限制）；
// 具名子代理的 tools 白名单进一步过滤可见与可执行工具。
func (a *Agent) subagentRuntime(def *SubagentDef) (
	defs []openai.ChatCompletionToolUnionParam,
	reg *tools.ToolRegistry,
	mcpHandlers map[string]func(ctx context.Context, args map[string]any) string,
) {
	reg = a.subTools.Clone()
	access := a.subagentAccess(def)

	if tree, ok := a.catalog.(SkillTreeCatalog); ok {
		reg.Register(tools.NewLoadSkillTool(tree))
		reg.Register(tools.NewListSkillsTool(tree))
		reg.Register(tools.NewLoadSkillResourceTool(tree))
	}

	allowTools := subagentToolPolicy(def)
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

// defPrompt 返回子代理定义中的自定义提示文本；def 为 nil 时返回空串。
func defPrompt(def *SubagentDef) string {
	if def == nil {
		return ""
	}
	return def.Prompt
}

// subagentSystemPromptFor 组装子代理系统提示：基础身份/自定义提示 +
// 可选时间说明 + 全局技能目录说明。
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
	if soul := a.soulText(); soul != "" {
		base += "\n\n" + renderSoulSection(soul)
	}
	// 时间与技能说明仅在对应工具对本次子代理可用时注入（具名子代理 tools 白名单
	// 可能排除 get_current_time / load_skill，不能向模型下达无法执行的工具指令）。
	allowTools := subagentToolPolicy(def)
	if a.subagentHasTimeTool() && toolAllowed(allowTools, "get_current_time") {
		base += "\n\n" + timeSection
	}
	if tree, ok := a.catalog.(SkillTreeCatalog); ok && toolAllowed(allowTools, "load_skill") {
		if xml := tree.ListXML(); xml != "" {
			base += "\n\n" + skillSection + "\n\n" + xml
		}
	}
	return base
}
