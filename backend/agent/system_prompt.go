package agent

// 系统提示静态片段 + 运行时组装
// assembleSystemPrompt 按 sysCtx 现场组装
// 每个 Agent 用自己的 sysCtx 组装，无跨 Agent 共享缓存

import (
	"desktop-agent/backend/tools"
	"fmt"
	"sort"
	"strings"
)

// identitySection 是代理身份与行为准则的静态提示词片段。
const identitySection = "You are a coding agent. Act, don't explain."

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

// todoSection 是待办使用规范：todo 必须在当前回合内完成。
// 结束时仍有未完成项会被提醒继续，因此模型应在动手前规划、执行中更新、
// 回复前把所有项标为 completed；每次 todo_write 是整表替换，绝不能靠
// 省略已完成项来「清理」列表（模型漏传会让已完成项从 UI 消失）。
const todoSection = "Use the todo_write tool to plan multi-step work: create the todo list before you start, " +
	"mark one item as in_progress while working on it, and mark it completed as soon as it is done. " +
	"Todos must be finished within the current turn — do not end your turn with pending or in_progress items. " +
	"Each todo_write call REPLACES the entire list, so always pass ALL items, including ones already marked completed. " +
	"Never drop completed items to clean up the list; keep every item until the turn ends."

// memorySection 是记忆注入说明的静态提示词片段。
const memorySection = "Relevant memories are injected below. Respect user preferences from memory.\nWhen the user says 'remember' or expresses a clear preference, extract it as a memory."

// assembleSystemPrompt 按 context 里提供的真实状态，选择并拼接提示词片段。
//
// 无缓存设计：调用点为每回合起点与 connect_mcp 重算（每回合至多 2 次），
// 组装成本仅 map 序列化 + 字符串拼接（微秒级），缓存收益为零；曾经的包级
// 缓存（lastContextKey/lastPrompt）在主 Agent 与并发 cron Agent 之间存在
// 数据竞争，且写入非原子会让 A 拿到 B 的 prompt，故直接移除。
func assembleSystemPrompt(ctx map[string]any) string {
	var sections []string

	sections = append(sections, identitySection)
	// todo 规范只在 todo_write 工具可用时注入，禁用了该工具就不告诉模型用它
	enabledTools, _ := ctx["enabled_tools"].([]string)
	for _, name := range enabledTools {
		if name == "todo_write" {
			sections = append(sections, todoSection)
			break
		}
	}

	sections = append(sections, fmt.Sprintf("Available tools: %s", strings.Join(enabledTools, ", ")))
	// MCP 工具前缀说明
	sections = append(sections, "MCP tools are prefixed mcp__{server}__{tool}.")

	workspace, _ := ctx["workspace"].(string)
	sections = append(sections, fmt.Sprintf("Working directory: %s", workspace))

	// 技能段：有可用技能时注入使用规则 + available_skills XML（adk 风格）
	if skillsXML, _ := ctx["skills"].(string); skillsXML != "" {
		sections = append(sections, skillSection+"\n\n"+skillsXML)
	}

	memoryPrompt := memorySection
	if memories, _ := ctx["memories"].(string); memories != "" {
		memoryPrompt = "Memories available:\n" + memories + "\n\n" + memoryPrompt
	}
	sections = append(sections, memoryPrompt)

	// 已连接的 MCP 服务器列表
	if mcpServers, _ := ctx["mcp_servers"].([]string); len(mcpServers) > 0 {
		sections = append(sections, fmt.Sprintf("Connected MCP servers: %s",
			strings.Join(mcpServers, ", ")))
	}

	return strings.Join(sections, "\n\n")
}

// updateContext 从真实状态派生 context：工具列表、工作目录、记忆索引、
// 技能目录、已连接的 MCP 服务器列表。
// 工具与技能均按配置开关过滤（被禁用的不进入系统提示）。
func (a *Agent) updateContext() map[string]any {
	enabledTools := make([]string, 0)
	for _, name := range a.tools.Names() {
		if a.cfg != nil && !a.cfg.IsToolEnabled(name) {
			continue
		}
		enabledTools = append(enabledTools, name)
	}
	sort.Strings(enabledTools)

	// 记忆索引从实例读取（原包级 ReadMemoryIndex 的全局路径从未被赋值，恒为空）
	var memories string
	if a.memory != nil {
		memories = a.memory.ReadIndex()
	}

	ctx := map[string]any{
		"enabled_tools": enabledTools,
		"workspace":     tools.GetCwd(),
		"memories":      memories,
		"skills":        a.catalog.ListXML(),
	}

	// 添加已连接的 MCP 服务器列表
	if a.mcpManager != nil {
		ctx["mcp_servers"] = a.mcpManager.ConnectedServers()
	}

	return ctx
}
