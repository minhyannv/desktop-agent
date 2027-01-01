package agent

import (
	"context"
	"strings"

	"desktop-agent/backend/compact"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/plan"
	"desktop-agent/backend/textutil"
	"desktop-agent/backend/tools"
	"encoding/json"
	"fmt"

	"github.com/openai/openai-go/v3"
)

// dispatchToolCalls 执行一轮 assistant 响应中的全部工具调用，返回配对的 tool result 消息。
// 逐个分发：compact 只压缩在飞 assistant(tool_calls) 之前的前缀并回接；参数解析失败回填错误；
// PreToolUse 钩子可拒绝；工具同步执行（builtin / MCP）。
// interrupted=true 表示用户在工具间隙中断，已收集的部分结果有意不入史，调用方立即终止回合。
func (a *Agent) dispatchToolCalls(ctx context.Context, st *turnState,
	msg openai.ChatCompletionMessage,
	mcpHandlers map[string]func(ctx context.Context, args map[string]any) string,
) (results []openai.ChatCompletionMessageParamUnion, interrupted bool) {
	if len(msg.ToolCalls) > 1 {
		parallel := true
		for _, tc := range msg.ToolCalls {
			if tc.Type != "function" {
				continue
			}
			switch tc.Function.Name {
			case "compact":
				parallel = false // compact 会改写历史前缀，必须单独顺序执行
			case "ask_user":
				// ask_user 共用单例提问弹窗：并行时后一个会因 pending 占用被静默取消，
				// 降级为串行逐个询问。
				parallel = false
			}
			if !parallel {
				break
			}
		}
		if parallel {
			return a.dispatchToolCallsParallel(ctx, st, msg, mcpHandlers)
		}
	}
	for i := range msg.ToolCalls {
		tc := msg.ToolCalls[i]
		if tc.Type != "function" {
			// 非 function 类型无法执行：回填错误 result 保证协议配对，
			// 模型下轮自行纠正，而不是把孤儿 tool_use 留给 API 拒绝
			results = append(results, openai.ToolMessage(
				fmt.Sprintf("Error: unsupported tool_call type %q", tc.Type), tc.ID))
			continue
		}
		if a.cancelled(st, ctx) {
			return appendCancelledToolResults(results, msg.ToolCalls[i:]), true
		}
		name := tc.Function.Name
		a.logger().Info("tool: call", "tool", name)

		st.pendingCallID = tc.ID
		a.startTool(st, name, tc.Function.Arguments)

		// 三个提前退出分支动作相同，集中定义避免漏发 ToolEnd（非 function 分支在 startTool 之前，不参与配对）。
		finish := func(resultText, endStatus, endText string) {
			results = append(results, openai.ToolMessage(resultText, tc.ID))
			a.endTool(st, endStatus, endText)
		}

		// 设置页的开关必须在执行层也生效：工具列表只是不给模型看定义，
		// 从恢复的历史/模型臆造的工具名仍能走到分发层（compact 特判、
		// MCP handler 都在 hooks 之前或之外）。统一在入口处收口。
		if !a.toolEnabled(name) {
			msg := disabledToolMessage(name)
			finish(msg, toolEndDenied, msg)
			continue
		}

		// 只压缩在飞 assistant(tool_calls) 之前的前缀并回接，保证后续 tool result
		// 仍有配对的 tool_calls（否则孤儿 tool_use 会被 API 拒绝）。
		if name == "compact" {
			pre := a.triggerPreCompact("manual", "")
			if pre.BlockReason != "" {
				a.onPreCompactBlocked(st, "manual", pre.BlockReason)
				msg := "Compaction blocked by PreCompact hook: " + pre.BlockReason
				finish(msg, toolEndDenied, msg)
				continue
			}
			in := a.msgsSnapshot()
			ok := a.emitCompactEvents(st, in, func() []openai.ChatCompletionMessageParamUnion {
				call, model, opts := a.compactTarget(st)
				return compact.CompactPrefix(a.auxCtx(), a.logger(), call, model, a.transcriptDir, pre.Instructions, in, opts...)
			})
			if !ok {
				// 摘要失败或没有可压缩前缀：如实告知模型历史未变，不谎报成功
				msg := "Compaction had no effect: history is unchanged (nothing to compact or summarization failed)."
				finish(msg, toolEndError, "上下文压缩未生效")
				continue
			}
			finish("[Compacted. Conversation history has been summarized.]",
				toolEndCompleted, "上下文已压缩")
			continue
		}

		var args map[string]any
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
			msgText := fmt.Sprintf("Error parsing arguments: %v", err)
			finish(msgText, toolEndError, msgText)
			continue
		}

		tcc := &hooks.ToolCallCtx{ID: tc.ID, Name: name, Input: args, Cwd: a.currentWorkDir(),
			Ctx: withCallID(ctx, tc.ID), Unattended: a.unattended}
		if a.hooks != nil {
			if blocked := a.hooks.TriggerPreToolUse(tcc); blocked != "" {
				finish(blocked, toolEndDenied, blocked)
				continue
			}
		}
		// hook 执行期间可能被 Stop/Shutdown 取消：不再执行不接收 ctx 的工具。
		if ctx.Err() != nil {
			finish("Error: turn cancelled before tool execution", toolEndCancelled, "回合已取消")
			return appendCancelledToolResults(results, msg.ToolCalls[i+1:]), true
		}
		argsJSON := tc.Function.Arguments
		if tcc.InputUpdated {
			encoded, err := json.Marshal(tcc.Input)
			if err != nil {
				msgText := fmt.Sprintf("Error encoding updated arguments: %v", err)
				finish(msgText, toolEndError, msgText)
				continue
			}
			argsJSON = string(encoded)
			args = tcc.Input
		}

		output, status := a.runForegroundTool(withCallID(ctx, tc.ID), tcc, argsJSON, args, mcpHandlers)
		output = a.applyPostToolUseHooks(tcc, output)
		// 超长输出即时落盘（与压缩 L3 同款）：历史里只留占位符引用 +
		// 2000 字符预览，模型可用文件工具按路径回读全文，不再截断丢弃
		output = compact.PersistLargeOutput(a.toolResultsDir, tc.ID, output, a.logger())
		// 工具状态直达 tool_end 事件，失败如实标记为 error。
		// 预览只留 80 字（落档/卡片摘要），完整输出经 Detail 供 UI 展开。
		a.endTool(st, toolEventStatus(status), textutil.TruncateStr(output, 80), output)

		// 输出预览必须脱敏：`cat .env` 的结果会经日志与「导出日志」外发。
		// 按 rune 截断，避免切坏 UTF-8；logger 的全局 handler 另有一层兜底。
		preview := textutil.RedactSecrets(textutil.TruncateStr(output, 200))
		a.logger().Info("tool: output", "tool", tcc.Name, "preview", preview)

		results = append(results, openai.ToolMessage(output, tc.ID))
	}
	return results, false
}

// appendCancelledToolResults 为尚未执行的剩余 tool_calls 回填统一的取消结果消息，
// 保证入史时每个 tool_use 都有对应 tool result（不产生孤儿 tool_use 被 API 拒绝）。
func appendCancelledToolResults(results []openai.ChatCompletionMessageParamUnion,
	tcs []openai.ChatCompletionMessageToolCallUnion) []openai.ChatCompletionMessageParamUnion {
	for _, tc := range tcs {
		results = append(results, openai.ToolMessage("Error: turn cancelled before tool execution", tc.ID))
	}
	return results
}

// mcpOutputStatus 依据 MCP 客户端约定的错误前缀判定调用状态；
// MCP handler 端口历史上只回传文本，错误文本不得被记为成功。
func mcpOutputStatus(out string) tools.ToolStatus {
	if strings.HasPrefix(out, "MCP error calling ") ||
		strings.HasPrefix(out, "MCP tool ") && strings.Contains(out, " returned error: ") ||
		strings.HasPrefix(out, "MCP server '") && strings.Contains(out, " is disconnected") {
		return tools.ToolStatusError
	}
	return tools.ToolStatusSuccess
}

// runForegroundTool 同步执行单个工具调用：builtin 注册表 → MCP handler → Unknown。
// todo_write 已在 bindAgentTools 中绑定到本 Agent 的存储，分发层无需特判。
func (a *Agent) runForegroundTool(ctx context.Context, tcc *hooks.ToolCallCtx, argsJSON string,
	args map[string]any, mcpHandlers map[string]func(ctx context.Context, args map[string]any) string) (out string, status tools.ToolStatus) {
	// 工具（含 MCP handler）panic 时转为错误结果返回：顺序路径不至于崩掉整个回合，
	// 并行路径也能回填带 callID 的合法 ToolMessage。
	defer func() {
		if r := recover(); r != nil {
			name := ""
			if tcc != nil {
				name = tcc.Name
			}
			a.logger().Error("tool: panic", "tool", name, "panic", fmt.Sprint(r))
			out = fmt.Sprintf("Error: tool %q panicked: %v", name, r)
			status = tools.ToolStatusError
		}
	}()
	if !a.toolEnabled(tcc.Name) {
		return disabledToolMessage(tcc.Name), tools.ToolStatusError
	}
	if tool := a.tools.Get(tcc.Name); tool != nil {
		// 路径类工具带上权限 hook 写入的工作区外访问许可（仅当次调用有效）
		return tools.ExecuteTool(ctx, tool, argsJSON, tcc.OutsideApproved)
	}
	if h, ok := mcpHandlers[tcc.Name]; ok {
		// MCP 工具分发：回合 ctx 传入，Stop/超时即时中断调用；错误结果映射为 error 状态。
		out := h(ctx, args)
		return out, mcpOutputStatus(out)
	}
	return fmt.Sprintf("Unknown: %s", tcc.Name), tools.ToolStatusError
}

// bindAgentTools 克隆共享工具集并注册绑定本 Agent 计划存储的 todo_write，
// 写入成功后经回调重置本 Agent 的 todo 提醒计数
// （主对话 / cron 子代理各持一份存储，避免串会话）。
func bindAgentTools(base *tools.ToolRegistry, todos *plan.Store, reset func()) *tools.ToolRegistry {
	out := base.Clone()
	todoTool := tools.NewTodoWriteToolWithStore(todos)
	todoTool.SetOnWrite(reset)
	out.Register(todoTool)
	return out
}

// assembleToolPool 组装 builtin + MCP 工具为动态池，返回工具定义列表与 MCP handler 映射。
// builtin 定义只用于请求，执行统一走 a.tools。
func (a *Agent) assembleToolPool() ([]openai.ChatCompletionToolUnionParam, map[string]func(ctx context.Context, args map[string]any) string) {
	if a.cfg != nil && !a.currentLLMInfo().Active.SupportsToolCalls() {
		return nil, map[string]func(ctx context.Context, args map[string]any) string{}
	}
	builtinDefs := make([]openai.ChatCompletionToolUnionParam, 0)
	reserved := make(map[string]bool)
	for _, name := range a.tools.Names() {
		tool := a.tools.Get(name)
		if tool == nil {
			continue
		}
		if !a.toolEnabled(name) {
			continue
		}
		builtinDefs = append(builtinDefs, tool.Definition())
		reserved[name] = true
	}

	if a.mcp == nil {
		return builtinDefs, map[string]func(ctx context.Context, args map[string]any) string{}
	}
	return a.mcp.AssembleToolPool(builtinDefs, reserved)
}

// toolEnabled 是工具开关的唯一执行层判定：配置中心未注入时默认放行（测试用）。
// 记忆功能总开关关闭时，所有 memory_* 工具一并停用。
func (a *Agent) toolEnabled(name string) bool {
	if strings.HasPrefix(name, "memory_") && !a.memoryFeatureEnabled() {
		return false
	}
	return a.cfg == nil || a.cfg.IsToolEnabled(name)
}

// memoryFeatureEnabled 报告记忆功能总开关是否开启（配置未注入时默认开启）。
func (a *Agent) memoryFeatureEnabled() bool {
	return a.cfg == nil || a.cfg.MemoryEnabled()
}

// ToolInfos 返回本 Agent 当前工具表的只读快照（含仅主 Agent 注册的工具）。
func (a *Agent) ToolInfos() []tools.ToolInfo { return a.tools.Snapshot() }

// disabledToolMessage 返回回填给模型的拒绝原因，明确提示去设置页开启。
func disabledToolMessage(name string) string {
	return fmt.Sprintf("Permission denied: tool %q is disabled in Settings", name)
}

// subToolDefinitions 按工具开关导出子代理的工具定义。
// 子代理不走 assembleToolPool，禁用工具不进入其工具表。
func (a *Agent) subToolDefinitions() []openai.ChatCompletionToolUnionParam {
	defs := make([]openai.ChatCompletionToolUnionParam, 0, len(a.subTools.Names()))
	for _, name := range a.subTools.Names() {
		tool := a.subTools.Get(name)
		if tool == nil || !a.toolEnabled(name) {
			continue
		}
		defs = append(defs, tool.Definition())
	}
	return defs
}

// RegisterTool 向本 Agent 的克隆工具表追加工具（如 task 工具）。
// 不影响创建它的共享注册表，也不影响其他 Agent。
func (a *Agent) RegisterTool(t tools.Tool) { a.tools.Register(t) }
