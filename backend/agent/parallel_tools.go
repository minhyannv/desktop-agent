package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"desktop-agent/backend/compact"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/safego"
	"desktop-agent/backend/session"
	"desktop-agent/backend/textutil"
	"desktop-agent/backend/tools"

	"github.com/openai/openai-go/v3"
)

// callIDContextKey 把当前工具调用 ID 放进 ctx，供子代理事件回填父卡 CallID。
type callIDContextKey struct{}

func withCallID(ctx context.Context, id string) context.Context {
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, callIDContextKey{}, id)
}

func callIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if v, ok := ctx.Value(callIDContextKey{}).(string); ok {
		return v
	}
	return ""
}

// toolOutcome 是并行执行中单次工具调用的结果。
type toolOutcome struct {
	name      string
	detail    string
	callID    string
	status    tools.ToolStatus
	endStatus string
	endText   string
	fullText  string
	result    string
	started   bool
}

// dispatchToolCallsParallel 并行执行同一轮 assistant 响应中的多个工具调用。
// 事件带 CallID 以支持前端精确配对；结果消息按原始 tool_call 顺序回填。
func (a *Agent) dispatchToolCallsParallel(ctx context.Context, st *turnState,
	msg openai.ChatCompletionMessage,
	mcpHandlers map[string]func(ctx context.Context, args map[string]any) string,
) ([]openai.ChatCompletionMessageParamUnion, bool) {
	outcomes := make([]toolOutcome, len(msg.ToolCalls))
	// 并行工具调用前已定稿的模型讲解属于中间答复，先落入时间线。
	st.flushAssistant()
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i, tc := range msg.ToolCalls {
		i, tc := i, tc
		sem <- struct{}{} // 先占并发名额再启动 goroutine：模型一次给出几十条调用时也不会瞬间拉起上百个 goroutine
		wg.Add(1)
		safego.Go("agent.tool.parallel", func() {
			defer wg.Done()
			defer func() { <-sem }()
			// 工具执行 panic 不能吞掉协议回填：必须写入带 callID 的错误结果，
			// 否则 outcomes[i] 保持零值会回填空 tool_call_id 的 ToolMessage 导致下一请求非法。
			defer func() {
				if r := recover(); r != nil {
					name := tc.Function.Name
					msg := fmt.Sprintf("Error: tool %q panicked: %v", name, r)
					a.logger().Error("tool: panic", "tool", name, "panic", fmt.Sprint(r))
					outcomes[i] = toolOutcome{
						name: name, detail: textutil.RedactSecrets(textutil.TruncateStr(tc.Function.Arguments, 160)),
						callID: tc.ID, started: true, result: msg,
						status: tools.ToolStatusError, endStatus: toolEndError, endText: "工具执行异常",
					}
					a.Emit(AgentEvent{Kind: EventToolEnd, Tool: name, Status: toolEndError,
						Text: "工具执行异常", Detail: msg, CallID: tc.ID})
				}
			}()
			if ctx.Err() != nil {
				outcomes[i] = toolOutcome{
					name: tc.Function.Name, callID: tc.ID, started: false,
					result:    "Error: turn cancelled before tool execution",
					endStatus: toolEndCancelled, endText: "回合已取消", status: tools.ToolStatusError,
				}
				return
			}
			outcomes[i] = a.executeOneToolCall(ctx, tc, mcpHandlers)
		})
	}
	wg.Wait()
	// 已执行完成/已启动的工具步骤如实记入 st.steps；未开始的取消占位结果只用于协议配对、不伪造工具步骤。
	results := make([]openai.ChatCompletionMessageParamUnion, 0, len(outcomes))
	for _, oc := range outcomes {
		if oc.started {
			st.steps = append(st.steps, sessionTurnStep(oc.name, oc.detail, oc.endText, oc.endStatus))
			st.timeline = append(st.timeline, session.TurnItem{
				Kind: session.TurnItemKindTool,
				Step: &st.steps[len(st.steps)-1],
			})
		}
		text := oc.result
		if text == "" {
			text = "Error: tool execution interrupted"
		}
		results = append(results, openai.ToolMessage(text, oc.callID))
	}
	return results, ctx.Err() != nil
}

// executeOneToolCall 执行单个工具调用（含事件、hook、输出落盘），可在并发下调用。
func (a *Agent) executeOneToolCall(ctx context.Context, tc openai.ChatCompletionMessageToolCallUnion,
	mcpHandlers map[string]func(ctx context.Context, args map[string]any) string) toolOutcome {
	if tc.Type != "function" {
		return toolOutcome{
			callID: tc.ID, status: tools.ToolStatusError,
			result: fmt.Sprintf("Error: unsupported tool_call type %q", tc.Type),
		}
	}
	name := tc.Function.Name
	detail := textutil.RedactSecrets(textutil.TruncateStr(tc.Function.Arguments, 160))
	a.logger().Info("tool: call", "tool", name)
	a.Emit(AgentEvent{Kind: EventToolStart, Tool: name, Detail: detail, CallID: tc.ID})
	a.printToolArgs(tc.Function.Arguments)

	oc := toolOutcome{name: name, detail: detail, callID: tc.ID, started: true}
	finish := func(result, endStatus, endText string) toolOutcome {
		oc.result = result
		oc.endStatus = endStatus
		oc.endText = textutil.RedactSecrets(endText)
		oc.status = tools.ToolStatusError
		if endStatus == toolEndCompleted {
			oc.status = tools.ToolStatusSuccess
		}
		full := ""
		if endStatus == toolEndCompleted || endStatus == toolEndError {
			full = textutil.RedactSecretPatterns(textutil.TruncateStr(result, 20000))
		}
		oc.fullText = full
		a.Emit(AgentEvent{Kind: EventToolEnd, Tool: name, Status: endStatus,
			Text: oc.endText, Detail: full, CallID: tc.ID})
		return oc
	}

	if !a.toolEnabled(name) {
		msg := disabledToolMessage(name)
		return finish(msg, toolEndDenied, msg)
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
		msg := fmt.Sprintf("Error parsing arguments: %v", err)
		return finish(msg, toolEndError, msg)
	}
	tcc := &hooks.ToolCallCtx{ID: tc.ID, Name: name, Input: args, Cwd: a.currentWorkDir(),
		Ctx: ctx, Unattended: a.unattended}
	if a.hooks != nil {
		if blocked := a.hooks.TriggerPreToolUse(tcc); blocked != "" {
			return finish(blocked, toolEndDenied, blocked)
		}
	}
	if ctx.Err() != nil {
		return finish("Error: turn cancelled before tool execution", toolEndCancelled, "回合已取消")
	}
	argsJSON := tc.Function.Arguments
	if tcc.InputUpdated {
		encoded, err := json.Marshal(tcc.Input)
		if err != nil {
			msg := fmt.Sprintf("Error encoding updated arguments: %v", err)
			return finish(msg, toolEndError, msg)
		}
		argsJSON = string(encoded)
		args = tcc.Input
	}
	toolCtx := withCallID(ctx, tc.ID)
	output, status := a.runForegroundTool(toolCtx, tcc, argsJSON, args, mcpHandlers)
	output = a.applyPostToolUseHooks(tcc, output)
	output = compact.PersistLargeOutput(a.toolResultsDir, tc.ID, output, a.logger())
	endStatus := toolEventStatus(status)
	endText := textutil.TruncateStr(output, 80)
	preview := textutil.RedactSecrets(textutil.TruncateStr(output, 200))
	a.logger().Info("tool: output", "tool", tcc.Name, "preview", preview)
	oc = finish(output, endStatus, endText)
	oc.status = status
	return oc
}

// sessionTurnStep 构造落档工具步骤（与 endTool 同口径）。
func sessionTurnStep(name, detail, output, status string) session.TurnStep {
	return session.TurnStep{Action: name, Detail: detail, Output: output, Status: status}
}
