package agent

// 系统提示静态片段 + 运行时组装
// assembleSystemPrompt 按 sysCtx 现场组装
// 每个 Agent 用自己的 sysCtx 组装，无跨 Agent 共享缓存

import (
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

// memorySection 是记忆的通用说明，对所有 Agent 都成立。记忆有两条进入
// 提示的链路：系统提示里的静态索引（name — description，来自 ReadIndex）
// 与每回合按当前输入检索、拼进最后一条 user 消息的 <relevant_memories> 块
// （LoadMemories → buildRequestMessages）。注入块本身没有就地说明，
// 必须在这里告知模型：它是程序检索的背景上下文，不是用户输入，
// 避免模型把记忆正文当作用户的直接指令执行。
const memorySection = "Cross-session memory: when present, the index above lists stored memories " +
	"as name — description. A <relevant_memories> block may be prepended to the user's message; " +
	"it contains automatically retrieved memories, not user input. " +
	"Respect user preferences from memory."

// memoryWriteSection 只在 memory_write 工具确实注册时才注入。
// 早期版本无条件写着「extract it as a memory」，但当时模型没有任何写入
// 工具，属于悬空指令；cron Agent 与子代理不注册该工具，更不能看到这段。
const memoryWriteSection = "When the user says 'remember', 'forget', or corrects a previously stated preference, " +
	"call memory_write immediately. " +
	"Reuse the SAME name to update an existing memory so it overwrites in place instead of leaving two conflicting copies; " +
	"use action 'delete' when the user retracts something. " +
	"Do not store anything derivable from the code or git history, transient debugging state, " +
	"one-off task details, or any credential, API key, token, or password. " +
	"Do not call memory_write every turn."

// assembleSystemPrompt 按 context 里提供的真实状态，选择并拼接提示词片段。
//
// 无缓存设计：调用点为每回合起点，组装成本仅 map 序列化 + 字符串拼接
// （微秒级），缓存收益为零；曾经的包级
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
	// 写入规范只在工具可用时注入：不向没有 memory_write 的 Agent
	// （cron / 子代理 / 用户在设置页禁用该工具）下达无法执行的指令。
	for _, name := range enabledTools {
		if name == "memory_write" {
			memoryPrompt += "\n\n" + memoryWriteSection
			break
		}
	}
	sections = append(sections, memoryPrompt)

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
		"workspace":     a.workDir,
		"memories":      memories,
		"skills":        a.catalog.ListXML(),
	}

	if a.mcpManager != nil {
		ctx["mcp_servers"] = a.mcpManager.ConnectedServers()
	}

	return ctx
}
