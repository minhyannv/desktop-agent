package agent

import (
	"context"
	"desktop-agent/backend/compact"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/plan"
	"desktop-agent/backend/textutil"
	"desktop-agent/backend/tools"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/openai/openai-go/v3"
)

// dispatchToolCalls 执行一轮 assistant 响应中的全部工具调用，收集配对的
// tool result 消息。逐个分发：compact 特殊处理（只压缩在飞
// assistant(tool_calls) 之前的前缀并回接在飞消息，见 compactPrefix）、
// 参数解析失败回填、PreToolUse 钩子拒绝、工具同步执行（builtin / MCP，
// 见 runForegroundTool）。
// interrupted=true 表示用户在工具间隙中断：已收集的部分结果有意不入史，
// 调用方立即终止回合，悬挂 tool_use 由收尾 trimDanglingToolUse 清理。
func (a *Agent) dispatchToolCalls(ctx context.Context, st *turnState,
	msg openai.ChatCompletionMessage,
	mcpHandlers map[string]func(ctx context.Context, args map[string]any) string,
) (results []openai.ChatCompletionMessageParamUnion, interrupted bool) {
	for _, tc := range msg.ToolCalls {
		if tc.Type != "function" {
			// 非 function 类型无法执行：回填错误 result 保证协议配对，
			// 模型下轮自行纠正，而不是把孤儿 tool_use 留给 API 拒绝
			results = append(results, openai.ToolMessage(
				fmt.Sprintf("Error: unsupported tool_call type %q", tc.Type), tc.ID))
			continue
		}
		if a.cancelled(st, ctx) {
			return results, true
		}
		name := tc.Function.Name
		slog.Info("tool: call", "tool", name)

		a.startTool(st, name, tc.Function.Arguments)

		// compact 工具特殊处理：只压缩在飞 assistant(tool_calls) 之前的前缀
		// 并回接在飞消息（见 compactPrefix），使随后 append 的 tool result
		// 仍有配对的 tool_calls —— 下一轮请求协议合法，不会产生孤儿消息。
		// continue 而非 break：同批其余 tool_calls 继续执行并回填结果。
		if name == "compact" {
			a.emitCompactEvents(func() []openai.ChatCompletionMessageParamUnion {
				client, model := a.llmSnapshot()
				return compact.CompactPrefix(a.auxCtx(), client, model, a.transcriptDir, a.msgsSnapshot(), reasoningSuppressOpts()...)
			})
			results = append(results, openai.ToolMessage(
				"[Compacted. Conversation history has been summarized.]", tc.ID))
			a.endTool(st, "completed", "上下文已压缩")
			continue
		}

		var args map[string]any
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
			msgText := fmt.Sprintf("Error parsing arguments: %v", err)
			results = append(results, openai.ToolMessage(msgText, tc.ID))
			a.endTool(st, "error", msgText)
			continue
		}

		tcc := &hooks.ToolCallCtx{ID: tc.ID, Name: name, Input: args, Cwd: a.workDir, Ctx: ctx}
		if blocked := a.hooks.TriggerPreToolUse(tcc); blocked != "" {
			results = append(results, openai.ToolMessage(blocked, tc.ID))
			a.endTool(st, "denied", blocked)
			continue
		}

		// 工具在回合内同步执行：一切围绕单回合完成任务目标
		output, status := a.runForegroundTool(ctx, tcc, tc.Function.Arguments, args, mcpHandlers)
		// 显式写入优先：主模型本回合已通过 memory_write 落盘/删除记忆，
		// 回合末后台提取不能再基于压缩前旧快照重抽同一件事（同名覆盖精确
		// 内容、异名产生重复、刚删的记忆被复活）。仅成功时置位——工具失败
		// 或被权限钩子拒绝时仍保留后台流水线兜底。
		if name == "memory_write" && status == tools.ToolStatusSuccess {
			st.memoryWritten = true
		}
		// PostToolUse 观察者通知（日志/统计等，不改写输出）
		a.hooks.TriggerPostToolUse(tcc, output)
		// 超长输出即时落盘（与压缩 L3 同款）：历史里只留占位符引用 +
		// 2000 字符预览，模型可用文件工具按路径回读全文，不再截断丢弃
		output = compact.PersistLargeOutput(a.toolResultsDir, tc.ID, output)
		// 工具状态直达 tool_end 事件：失败不再伪装成 completed
		a.endTool(st, toolEventStatus(status), textutil.TruncateStr(output, 80))

		preview := output
		if len(preview) > 200 {
			preview = preview[:200]
		}
		slog.Info("tool: output", "tool", tcc.Name, "preview", preview)

		results = append(results, openai.ToolMessage(output, tc.ID))
	}
	return results, false
}

// runForegroundTool 同步执行单个工具调用：builtin 注册表 → MCP handler → Unknown。
// todo_write 已在 bindAgentTools 中绑定到本 Agent 的存储，分发层无需特判。
func (a *Agent) runForegroundTool(ctx context.Context, tcc *hooks.ToolCallCtx, argsJSON string,
	args map[string]any, mcpHandlers map[string]func(ctx context.Context, args map[string]any) string) (string, tools.ToolStatus) {
	if tool := a.tools.Get(tcc.Name); tool != nil {
		// 路径类工具带上权限 hook 写入的工作区外访问许可（本次调用内有效）
		return tools.ExecuteTool(tool, argsJSON, tcc.OutsideApproved)
	}
	if h, ok := mcpHandlers[tcc.Name]; ok {
		// MCP 工具分发：回合 ctx 传入，Stop/超时即时中断调用
		return h(ctx, args), tools.ToolStatusSuccess
	}
	return fmt.Sprintf("Unknown: %s", tcc.Name), tools.ToolStatusError
}

// agentTodoTool 把 todo 写入后的回调接到 Agent 的 nag 计数器上。
type agentTodoTool struct {
	inner *tools.TodoWriteTool
	reset func()
}

func (t agentTodoTool) Name() string        { return t.inner.Name() }
func (t agentTodoTool) Description() string { return t.inner.Description() }
func (t agentTodoTool) Definition() openai.ChatCompletionToolUnionParam {
	return t.inner.Definition()
}
func (t agentTodoTool) Execute(args string) (string, tools.ToolStatus) {
	t.reset()
	return t.inner.Execute(args)
}

// bindAgentTools 克隆共享工具集并覆盖 todo_write，使每个 Agent
// （主对话 / cron 子代理）写入自己的计划存储。
func bindAgentTools(base *tools.ToolRegistry, todos *plan.Store, reset func()) *tools.ToolRegistry {
	out := base.Clone()
	out.Register(agentTodoTool{
		inner: tools.NewTodoWriteToolWithStore(todos),
		reset: reset,
	})
	return out
}

// assembleToolPool 组装 builtin + MCP 工具为动态池。
// 返回 (工具定义列表, MCP handler 映射)；builtin 定义只用于请求，
// 执行统一走 a.tools，不再生成一份从未被分发的 handler。
func (a *Agent) assembleToolPool() ([]openai.ChatCompletionToolUnionParam, map[string]func(ctx context.Context, args map[string]any) string) {
	builtinDefs := make([]openai.ChatCompletionToolUnionParam, 0)
	reserved := make(map[string]bool)
	for _, name := range a.tools.Names() {
		tool := a.tools.Get(name)
		if tool == nil {
			continue
		}
		if a.cfg != nil && !a.cfg.IsToolEnabled(name) {
			continue
		}
		builtinDefs = append(builtinDefs, tool.Definition())
		reserved[name] = true
	}

	return a.mcpManager.AssembleToolPool(builtinDefs, reserved)
}

// RegisterTool 向本 Agent 的克隆工具表追加工具（如 task 工具）。
// 不影响创建它的共享注册表，也不影响其他 Agent。
func (a *Agent) RegisterTool(t tools.Tool) { a.tools.Register(t) }
