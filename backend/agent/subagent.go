package agent

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/openai/openai-go/v3"

	"desktop-agent/backend/hooks"
	"desktop-agent/backend/recovery"
	"desktop-agent/backend/textutil"
	"desktop-agent/backend/tools"
)

// extractAssistantText 从消息中取助手纯文本。
func extractAssistantText(m openai.ChatCompletionMessageParamUnion) string {
	if m.OfAssistant == nil {
		return ""
	}
	if s := m.OfAssistant.Content.OfString; s.Valid() {
		return s.Value
	}
	return ""
}

// SpawnSubagent 启动子代理处理子任务，返回最终摘要文本。
// 实现 tools.SubagentSpawner 接口：spawn_subagent 工具经此端口调用子代理。
// ctx 由调用方回合传入，Stop / 删除定时任务 / 超时都能中断子代理。
func (a *Agent) SpawnSubagent(ctx context.Context, description string) string {
	if ctx == nil {
		ctx = a.auxCtx()
	}
	return a.spawnSubagent(ctx, description)
}

// subagentSystemPrompt 组装子代理系统提示：固定身份 +
// 时间工具使用说明（仅在工具可用时注入，避免下达无法执行的指令）。
func (a *Agent) subagentSystemPrompt() string {
	subSystem := fmt.Sprintf(
		"You are a coding agent at %s. "+
			"Complete the task you were given, then return a concise summary. "+
			"Do not delegate further.",
		a.currentWorkDir(),
	)
	if a.subagentHasTimeTool() {
		subSystem += "\n\n" + timeSection
	}
	return subSystem
}

// subagentHasTimeTool 判断子代理当前是否可调用 get_current_time：
// 工具已注册且未被设置页禁用。
func (a *Agent) subagentHasTimeTool() bool {
	return a.subTools != nil && a.subTools.Get("get_current_time") != nil && a.toolEnabled("get_current_time")
}

// spawnSubagent 启动子代理处理子任务，返回最终摘要文本。
// 子代理拥有独立的对话历史和工具集（不含 spawn_subagent/todo_write），最多 30 轮。
// 每一步经 sub_* 事件上报：前端在父 spawn_subagent 卡下展开子步骤，运行中即时可见。
func (a *Agent) spawnSubagent(ctx context.Context, description string) string {
	runID := fmt.Sprintf("sub-%d", a.subRunSeq.Add(1))
	a.Emit(AgentEvent{Kind: EventSubStart, Tool: "spawn_subagent", RunID: runID,
		Text: textutil.TruncateStr(description, 160)})
	a.logger().Info("subagent: spawned", "run", runID)

	// 收尾统一发 sub_end：无论正常/出错/撞顶/取消，前端都能收敛子步骤。
	// SubagentStop 在正常给出最终答案时内联触发（可返回反馈继续）；
	// 异常/取消/撞顶路径由 defer 兜底触发一次，避免漏事件。
	endStatus := toolEndCompleted
	endText := ""
	stopNags := 0
	stopTriggered := false
	lastAssistantMessage := ""
	defer func() {
		if !stopTriggered && a.hooks != nil {
			stopTriggered = true
			if feedback := a.triggerSubagentStop(ctx, runID, "subagent", lastAssistantMessage, false); feedback != "" {
				a.logger().Warn("subagent: SubagentStop feedback ignored on terminal path",
					"run", runID, "feedback", textutil.TruncateStr(feedback, 120))
			}
		}
		if endText == "" {
			endText = "子代理已结束"
		}
		a.Emit(AgentEvent{Kind: EventSubEnd, Tool: "spawn_subagent", RunID: runID,
			Status: endStatus, Text: endText})
		a.logger().Info("subagent: done", "run", runID, "status", endStatus)
	}()

	subSystem := a.subagentSystemPrompt()

	subMessages := []openai.ChatCompletionMessageParamUnion{
		openai.SystemMessage(subSystem),
		openai.UserMessage(description),
	}

	// 取消检查点落在工具间隙：工具同步执行无法打断，但 Stop / 任务删除
	// 不必等满 30 轮。ctx 来自调用方回合，绝不能回退到 Background。
	cancelled := func() bool {
		if ctx.Err() != nil {
			endStatus, endText = toolEndCancelled, "子代理已被用户中断"
			return true
		}
		return false
	}

	// 最多 30 轮；每轮取 LLM 客户端/模型快照（配置热切换下一轮生效）
	reachedLimit := true
	for turn := 0; turn < 30; turn++ {
		if cancelled() {
			return "Subagent cancelled by user."
		}
		client, model := a.llm.Snapshot()
		params := openai.ChatCompletionNewParams{
			Model:     openai.ChatModel(model),
			Messages:  subMessages,
			Tools:     a.subToolDefinitions(),
			MaxTokens: openai.Int(8000),
		}

		subCtx := ctx
		// 与主循环同款重试防护：429/5xx/超时需指数退避，单次瞬态错误不该失败整个子任务。
		resp, err := recovery.WithRetry(subCtx, func() (*openai.ChatCompletion, error) {
			return client.Chat.Completions.New(subCtx, params, reasoningSuppressOpts()...)
		})
		if err != nil {
			if cancelled() {
				return "Subagent cancelled by user."
			}
			a.logger().Warn("subagent: error", "err", err)
			endStatus, endText = toolEndError, fmt.Sprintf("子代理出错: %v", err)
			return fmt.Sprintf("Subagent error: %v", err)
		}
		if len(resp.Choices) == 0 {
			endStatus, endText = toolEndError, "子代理出错: 响应无有效内容"
			return "Subagent error: empty choices in response"
		}

		msg := resp.Choices[0].Message
		if msg.Content != "" {
			lastAssistantMessage = msg.Content
		}
		if msg.Content != "" || len(msg.ToolCalls) > 0 {
			subMessages = append(subMessages, msg.ToParam())
		}
		a.Emit(AgentEvent{Kind: EventSubTurn, Tool: "spawn_subagent", RunID: runID,
			Text:   textutil.TruncateStr(msg.Content, 160),
			Detail: fmt.Sprintf("第 %d/30 轮", turn+1)})

		if len(msg.ToolCalls) == 0 {
			reachedLimit = false // 模型给出了最终答复，不是撞轮数上限
			// SubagentStop：可返回反馈要求子代理继续（带次数上限避免死循环）。
			stopTriggered = true
			feedback := a.triggerSubagentStop(subCtx, runID, "subagent", msg.Content, stopNags > 0)
			if feedback != "" && subCtx.Err() == nil {
				if stopNags >= maxSubagentStopNags {
					a.logger().Warn("subagent: SubagentStop feedback limit reached",
						"run", runID, "feedback", textutil.TruncateStr(feedback, 120))
				} else {
					stopNags++
					stopTriggered = false
					subMessages = append(subMessages,
						openai.UserMessage("SubagentStop hook feedback: "+feedback))
					a.logger().Info("subagent: continuing after SubagentStop hook", "run", runID, "nag", stopNags)
					continue
				}
			}
			break
		}

		for _, tc := range msg.ToolCalls {
			if cancelled() {
				return "Subagent cancelled by user."
			}
			// handled=false 表示非 function 调用：没有 tool 结果可回填。
			if output, handled := a.runSubagentToolCall(subCtx, runID, tc); handled {
				subMessages = append(subMessages, openai.ToolMessage(output, tc.ID))
			}
		}
	}

	// 从后往前找最后一条 assistant 文本作为结论。
	result := ""
	for i := len(subMessages) - 1; i >= 0; i-- {
		if text := extractAssistantText(subMessages[i]); text != "" {
			result = text
			break
		}
	}
	if reachedLimit {
		// 跑满 30 轮必须报 max_turns：中途的一句说明不是最终结论，
		// 若存在则显式标注为进度说明，避免被当成结果。
		endStatus = "max_turns"
		if result == "" {
			result = "Subagent stopped after 30 turns without final answer."
		} else {
			result = "[Subagent hit the 30-turn limit; last progress note, not a final answer]\n" + result
		}
	} else if result == "" {
		result = "Subagent finished without a final answer."
		endStatus = toolEndError
	}
	if !stopTriggered {
		stopTriggered = true
		if feedback := a.triggerSubagentStop(ctx, runID, "subagent", result, false); feedback != "" {
			a.logger().Warn("subagent: SubagentStop feedback ignored after turn limit/empty result",
				"run", runID, "feedback", textutil.TruncateStr(feedback, 120))
		}
	}
	endText = textutil.TruncateStr(result, 160)

	return result // 只返回摘要，整个子消息历史丢弃
}

// runSubagentToolCall 执行子代理的一次工具调用，返回要回填给模型的 tool 结果。
// handled=false 表示非 function 调用：按协议不回填 ToolMessage。
// subCtx 由调用方每轮取一次并传入，保证同一轮的 hook 与工具共用同一个 ctx。
func (a *Agent) runSubagentToolCall(
	subCtx context.Context,
	runID string,
	tc openai.ChatCompletionMessageToolCallUnion,
) (output string, handled bool) {
	if tc.Type != "function" {
		return "", false
	}
	// 子代理工具集固定，但执行层同样必须尊重设置页开关。
	if !a.toolEnabled(tc.Function.Name) {
		return disabledToolMessage(tc.Function.Name), true
	}

	var args map[string]any
	if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
		return fmt.Sprintf("Error parsing arguments: %v", err), true
	}

	tcc := &hooks.ToolCallCtx{ID: tc.ID, Name: tc.Function.Name, Input: args, Cwd: a.currentWorkDir(),
		Ctx: subCtx, Unattended: a.unattended}
	a.Emit(AgentEvent{Kind: EventSubToolStart, Tool: "spawn_subagent", RunID: runID,
		Detail: fmt.Sprintf("%s %s", tcc.Name, textutil.TruncateStr(tc.Function.Arguments, 160))})

	if a.hooks != nil {
		if blocked := a.hooks.TriggerPreToolUse(tcc); blocked != "" {
			a.Emit(AgentEvent{Kind: EventSubToolEnd, Tool: "spawn_subagent", RunID: runID,
				Status: toolEndDenied, Text: blocked})
			return blocked, true
		}
	}

	argsJSON := tc.Function.Arguments
	if tcc.InputUpdated {
		encoded, err := json.Marshal(tcc.Input)
		if err != nil {
			return fmt.Sprintf("Error encoding updated arguments: %v", err), true
		}
		argsJSON = string(encoded)
		args = tcc.Input
	}
	tool := a.subTools.Get(tcc.Name)
	var status tools.ToolStatus
	if tool != nil {
		// 状态码不丢弃：子代理工具失败必须与主循环同口径直达事件，不得伪装成功
		output, status = tools.ExecuteTool(subCtx, tool, argsJSON, tcc.OutsideApproved)
	} else {
		output, status = fmt.Sprintf("Unknown: %s", tcc.Name), tools.ToolStatusError
	}

	output = a.applyPostToolUseHooks(tcc, output)

	// 输出预览：日志与事件共用同一份脱敏+截断，避免 UI 与日志口径不一致。
	preview := textutil.RedactSecrets(textutil.TruncateStr(output, 160))
	a.logger().Info("subagent: tool call", "tool", tcc.Name, "output", preview)
	// 工具状态直达 sub_tool_end 事件，失败如实标记为 error（与主循环同口径）。
	a.Emit(AgentEvent{Kind: EventSubToolEnd, Tool: "spawn_subagent", RunID: runID,
		Status: toolEventStatus(status), Text: preview})
	return output, true
}
