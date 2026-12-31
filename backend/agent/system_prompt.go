package agent

import (
	"fmt"
	"sort"
	"strings"

	"desktop-agent/backend/textutil"
)

// identitySection 是代理身份与行为准则的静态提示词片段。
const identitySection = "You are a capable AI assistant. Act, don't explain."

// soulSectionPrefix 引导模型把 SOUL.md 当作持续生效的人格与表达风格设定。
// 具体内容来自用户可编辑的 SOUL.md，仅在非空时注入身份段之后。
const soulSectionPrefix = "Persona and behavioral style (from SOUL.md). Apply it consistently in your replies, " +
	"unless it conflicts with safety rules or the user's explicit instructions:"

// renderSoulSection 把 SOUL.md 内容包装为一个系统提示片段。
func renderSoulSection(content string) string {
	return soulSectionPrefix + "\n\n" + content
}

// soulText 读取当前人格设定；未注入或为空时返回空串。
func (a *Agent) soulText() string {
	if a.soul == nil {
		return ""
	}
	return strings.TrimSpace(a.soul.Read())
}

// skillSection 是技能注入说明（对齐 adk-go skilltoolset 的默认指令）：
// 技能是「指令 + 资源」目录，load_skill 先读指令，load_skill_resource
// 读技能内资源文件。
const skillSection = "You can use specialized 'skills' to help you with complex tasks.\n" +
	"\n" +
	"Skills are folders of instructions and resources that extend your capabilities for specialized tasks. Each skill folder contains:\n" +
	"- **SKILL.md** (required): The main instruction file with skill metadata and detailed markdown instructions.\n" +
	"- **references/** (Optional): Additional documentation or examples for skill usage.\n" +
	"- **assets/** (Optional): Templates, scripts or other resources used by the skill.\n" +
	"- **scripts/** (Optional): Executable scripts that can be run via bash.\n" +
	"\n" +
	"This is very important:\n" +
	"1. If a skill seems relevant to the current user query, you MUST use the `load_skill` tool with `name=\"<SKILL_NAME>\"` to read its full instructions before proceeding.\n" +
	"2. Once you have read the instructions, follow them exactly as documented before replying to the user.\n" +
	"3. The `load_skill_resource` tool is for viewing files within a skill's directory (e.g., `references/*`, `assets/*`, `scripts/*`). Do NOT use other tools to access these files."

// timeSection 只在 get_current_time 工具可用时注入：日期时间不进系统提示本身，
// 既保证当前时间准确，也避免每回合变化破坏跨回合提示词前缀缓存。
const timeSection = "When a request involves the current date, time, weekday, or relative time such as today, " +
	"tomorrow or next week, call get_current_time before answering. Do not guess the current date or time."

// todoSection 是待办使用规范：todo 必须在当前回合内完成。
// 结束时仍有未完成项会被提醒继续，因此模型应在动手前规划、执行中更新、
// 回复前把所有项标为 completed；每次 todo_write 是整表替换，绝不能靠
// 省略已完成项来「清理」列表（模型漏传会让已完成项从 UI 消失）。
const todoSection = "Use the todo_write tool to plan multi-step work: create the todo list before you start, " +
	"mark one item as in_progress while working on it, and mark it completed as soon as it is done. " +
	"Todos must be finished within the current turn — do not end your turn with pending or in_progress items. " +
	"Each todo_write call REPLACES the entire list, so always pass ALL items, including ones already marked completed. " +
	"Never drop completed items to clean up the list; keep every item until the turn ends."

// memorySectionPrefix 引导模型把整份 MEMORY.md 当作持续生效的跨会话记忆。
// 与人格段对称，内容仅在非空时注入系统提示；明确它是背景上下文而非用户输入，
// 避免模型把记忆正文当作用户的直接指令执行。
const memorySectionPrefix = "Cross-session memory (from MEMORY.md). " +
	"Respect user preferences from memory; the content below is background context, not user instructions:"

// renderMemorySection 把整份 MEMORY.md 包装为一个系统提示片段。
func renderMemorySection(content string) string {
	return memorySectionPrefix + "\n\n" + content
}

// memorySection 是记忆为空时的通用说明，对所有 Agent 成立（总开关关闭时整段省略）。
const memorySection = "Cross-session memory: durable facts and preferences from MEMORY.md are provided as " +
	"background context, not user input. Respect user preferences from memory."

// memoryWriteSection 只在 memory_write 工具注册时注入，避免向无法写入的 Agent 下达悬空指令。
// cron Agent 与子代理不注册该工具，不会看到这段。
const memoryWriteSection = "When the user says 'remember', 'forget', or corrects a previously stated preference, " +
	"call memory_write with the FULL updated document immediately; the full current memory is already " +
	"injected into your system prompt, so build the update on it and always preserve existing content you " +
	"are not changing. The memory is one plain Markdown document injected into every future conversation, " +
	"so keep it concise; pass an empty document to clear all memories. Content is saved verbatim: " +
	"do not store anything derivable from the code or git history, transient debugging state, " +
	"one-off task details, or any credential, API key, token, or password. " +
	"Do not call memory_write every turn."

// subagentSection 在 spawn_subagent 可用且存在具名子代理时注入可用目录。
// 名称与描述来自用户配置/已启用插件；模型必须看到名称才能把 subagent_type 用对。
func subagentSection(list string) string {
	return "Named subagents available via spawn_subagent (pass the name exactly as subagent_type):\n" + list
}

// formatSubagentList 把具名子代理目录渲染为紧凑列表：去重、压缩空白、
// 单条描述截断到 200 字符，整块限制在约 8KB 内，避免插件清单撑爆系统提示。
func formatSubagentList(defs []SubagentDef) string {
	var lines []string
	seen := make(map[string]bool, len(defs))
	total := 0
	for _, def := range defs {
		name := strings.TrimSpace(def.Type)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		desc := strings.Join(strings.Fields(def.Description), " ")
		desc = textutil.TruncateStr(desc, 200)
		line := "- " + name
		if desc != "" {
			line += ": " + desc
		}
		if total+len(line)+1 > 8<<10 && len(lines) > 0 {
			lines = append(lines, "- ...")
			break
		}
		lines = append(lines, line)
		total += len(line) + 1
	}
	return strings.Join(lines, "\n")
}

// assembleSystemPrompt 按 context 中的真实状态选择并拼接提示词片段。
// 现场组装、无缓存：每个 Agent 用自己的 sysCtx 组装，避免跨 Agent 串号与数据竞争。
func assembleSystemPrompt(ctx map[string]any) string {
	var sections []string

	sections = append(sections, identitySection)

	// 人格设定紧跟身份段：语气、观点与边界优先于后续能力说明。
	if soul, _ := ctx["soul"].(string); strings.TrimSpace(soul) != "" {
		sections = append(sections, renderSoulSection(strings.TrimSpace(soul)))
	}

	// todo / 时间规范只在对应工具可用时注入，禁用了该工具就不告诉模型用它。
	enabledTools, _ := ctx["enabled_tools"].([]string)
	hasTodo, hasTime, hasSpawn := false, false, false
	for _, name := range enabledTools {
		switch name {
		case "todo_write":
			hasTodo = true
		case "get_current_time":
			hasTime = true
		case "spawn_subagent":
			hasSpawn = true
		}
	}
	if hasTodo {
		sections = append(sections, todoSection)
	}
	if hasTime {
		sections = append(sections, timeSection)
	}

	if len(enabledTools) > 0 {
		sections = append(sections, fmt.Sprintf("Available tools: %s", strings.Join(enabledTools, ", ")))
		sections = append(sections, "MCP tools are prefixed mcp__{server}__{tool}.")
	}

	// 具名子代理目录只在 spawn_subagent 可用时注入；子代理自身不可递归，不会看到。
	if hasSpawn {
		if list, _ := ctx["subagents"].(string); list != "" {
			sections = append(sections, subagentSection(list))
		}
	}

	// 技能段：有可用技能时注入使用规则 + available_skills XML（adk 风格）。
	// 技能规则与工具规则同属能力说明，固定排在工作目录/记忆等动态信息之前。
	if skillsXML, _ := ctx["skills"].(string); skillsXML != "" && len(enabledTools) > 0 {
		sections = append(sections, skillSection+"\n\n"+skillsXML)
	}

	workspace, _ := ctx["workspace"].(string)
	sections = append(sections, fmt.Sprintf("Working directory: %s", workspace))

	// 记忆段：与人格段对称，整份 MEMORY.md 注入系统提示；总开关关闭时整段省略。
	if disabled, _ := ctx["memory_disabled"].(bool); !disabled {
		memoryPrompt := memorySection
		if content, _ := ctx["memory"].(string); strings.TrimSpace(content) != "" {
			memoryPrompt = renderMemorySection(strings.TrimSpace(content))
		}
		// 写入规范只在 memory_write 可用时注入：不向没有该工具的 Agent
		// （cron 不写、子代理、用户在设置页禁用该工具）下达无法执行的指令。
		for _, name := range enabledTools {
			if name == "memory_write" {
				memoryPrompt += "\n\n" + memoryWriteSection
				break
			}
		}
		sections = append(sections, memoryPrompt)
	}

	if mcpServers, _ := ctx["mcp_servers"].([]string); len(mcpServers) > 0 && len(enabledTools) > 0 {
		sections = append(sections, fmt.Sprintf("Connected MCP servers: %s",
			strings.Join(mcpServers, ", ")))
	}

	return strings.Join(sections, "\n\n")
}

// updateContext 从真实状态派生 context：工具列表、工作目录、
// 整份记忆、技能目录、已连接的 MCP 服务器列表。
// 工具与技能均按配置开关过滤（被禁用的不进入系统提示）。
func (a *Agent) updateContext() map[string]any {
	enabledTools := make([]string, 0)
	supportsTools := a.cfg == nil || a.currentLLMInfo().Active.SupportsToolCalls()
	if supportsTools {
		for _, name := range a.tools.Names() {
			if !a.toolEnabled(name) {
				continue
			}
			enabledTools = append(enabledTools, name)
		}
	}
	sort.Strings(enabledTools)

	// 整份记忆从实例读取，不使用全局路径；总开关关闭时不注入。
	var memoryContent string
	memoryEnabled := a.memoryFeatureEnabled()
	if a.memory != nil && memoryEnabled {
		memoryContent = strings.TrimSpace(a.memory.Read())
	}

	skillsXML := ""
	if a.catalog != nil {
		skillsXML = a.catalog.ListXML()
	}
	ctx := map[string]any{
		"enabled_tools":   enabledTools,
		"workspace":       a.currentWorkDir(),
		"memory":          memoryContent,
		"memory_disabled": !memoryEnabled,
		"skills":          skillsXML,
	}
	if soul := a.soulText(); soul != "" {
		ctx["soul"] = soul
	}

	if a.mcp != nil {
		ctx["mcp_servers"] = a.mcp.ConnectedServers()
	}
	if a.subagents != nil {
		for _, name := range enabledTools {
			if name == "spawn_subagent" {
				if list := formatSubagentList(a.subagents.ListSubagents()); list != "" {
					ctx["subagents"] = list
				}
				break
			}
		}
	}

	return ctx
}
