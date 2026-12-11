package agent

// 子代理：fresh messages[]，summary only
// 子代理拥有独立的工具注册表（5 个工具，不含 task/todo_write —— 禁止递归），
// 最多运行 30 轮，只返回最终摘要文本。

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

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
func (a *Agent) SpawnSubagent(description string) string {
	return a.spawnSubagent(description)
}

// spawnSubagent 启动子代理处理子任务，返回最终摘要文本。
// 子代理拥有独立的对话历史和工具集（不含 spawn_subagent/todo_write），最多 30 轮。
// 每一步经 sub_* 事件上报：前端在父 spawn_subagent 卡下展开子步骤，运行中即时可见。
func (a *Agent) spawnSubagent(description string) string {
	runID := fmt.Sprintf("sub-%d", subRunSeq.Add(1))
	a.Emit(AgentEvent{Kind: EventSubStart, Tool: "spawn_subagent", RunID: runID,
		Text: textutil.TruncateStr(description, 160)})
	slog.Info("subagent: spawned", "run", runID)

	// 收尾统一发 sub_end：无论正常/出错/撞顶/取消，前端都能收敛子步骤。
	endStatus := toolEndCompleted
	endText := ""
	defer func() {
		if endText == "" {
			endText = "子代理已结束"
		}
		a.Emit(AgentEvent{Kind: EventSubEnd, Tool: "spawn_subagent", RunID: runID,
			Status: endStatus, Text: endText})
		slog.Info("subagent: done", "run", runID, "status", endStatus)
	}()

	subSystem := fmt.Sprintf(
		"You are a coding agent at %s. "+
			"Complete the task you were given, then return a concise summary. "+
			"Do not delegate further.",
		a.workDir,
	)

	subMessages := []openai.ChatCompletionMessageParamUnion{
		openai.SystemMessage(subSystem),
		openai.UserMessage(description),
	}

	// 取消检查点落在工具间隙：工具同步执行无法打断，但 Stop 不必等满 30 轮。
	cancelled := func() bool {
		if a.auxCtx().Err() != nil {
			endStatus, endText = toolEndCancelled, "子代理已被用户中断"
			return true
		}
		return false
	}

	// 最多 30 轮；每轮取 LLM 客户端/模型快照（配置热切换下一轮生效）
	for turn := 0; turn < 30; turn++ {
		if cancelled() {
			return "Subagent cancelled by user."
		}
		client, model := a.llmSnapshot()
		params := openai.ChatCompletionNewParams{
			Model:     openai.ChatModel(model),
			Messages:  subMessages,
			Tools:     a.subTools.Definitions(),
			MaxTokens: openai.Int(8000),
		}

		subCtx := a.auxCtx()
		// 与主循环同款重试防护：429/5xx/超时需指数退避，单次瞬态错误不该失败整个子任务。
		resp, err := recovery.WithRetry(subCtx, func() (*openai.ChatCompletion, error) {
			return client.Chat.Completions.New(subCtx, params, reasoningSuppressOpts()...)
		})
		if err != nil {
			if cancelled() {
				return "Subagent cancelled by user."
			}
			slog.Warn("subagent: error", "err", err)
			endStatus, endText = toolEndError, fmt.Sprintf("子代理出错: %v", err)
			return fmt.Sprintf("Subagent error: %v", err)
		}
		if len(resp.Choices) == 0 {
			endStatus, endText = toolEndError, "子代理出错: 响应无有效内容"
			return "Subagent error: empty choices in response"
		}

		msg := resp.Choices[0].Message
		if msg.Content != "" || len(msg.ToolCalls) > 0 {
			subMessages = append(subMessages, msg.ToParam())
		}
		a.Emit(AgentEvent{Kind: EventSubTurn, Tool: "spawn_subagent", RunID: runID,
			Text:   textutil.TruncateStr(msg.Content, 160),
			Detail: fmt.Sprintf("第 %d/30 轮", turn+1)})

		if len(msg.ToolCalls) == 0 {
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

	// 撞顶时若最后一条是 tool_result，从后往前找第一条 assistant 文本。
	result := ""
	for i := len(subMessages) - 1; i >= 0; i-- {
		if text := extractAssistantText(subMessages[i]); text != "" {
			result = text
			break
		}
	}
	if result == "" {
		result = "Subagent stopped after 30 turns without final answer."
		endStatus = "max_turns"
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

	var args map[string]any
	if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
		return fmt.Sprintf("Error parsing arguments: %v", err), true
	}

	tcc := &hooks.ToolCallCtx{ID: tc.ID, Name: tc.Function.Name, Input: args, Cwd: a.workDir, Ctx: subCtx}
	a.Emit(AgentEvent{Kind: EventSubToolStart, Tool: "spawn_subagent", RunID: runID,
		Detail: fmt.Sprintf("%s %s", tcc.Name, textutil.TruncateStr(tc.Function.Arguments, 160))})

	if blocked := a.hooks.TriggerPreToolUse(tcc); blocked != "" {
		a.Emit(AgentEvent{Kind: EventSubToolEnd, Tool: "spawn_subagent", RunID: runID,
			Status: toolEndDenied, Text: blocked})
		return blocked, true
	}

	tool := a.subTools.Get(tcc.Name)
	var status tools.ToolStatus
	if tool != nil {
		// 状态码不丢弃：子代理工具失败必须与主循环同口径直达事件，不得伪装成功
		output, status = tools.ExecuteTool(subCtx, tool, tc.Function.Arguments, tcc.OutsideApproved)
	} else {
		output, status = fmt.Sprintf("Unknown: %s", tcc.Name), tools.ToolStatusError
	}

	a.hooks.TriggerPostToolUse(tcc, output)

	// 输出预览：日志与事件共用同一份截断，避免 UI 与日志口径不一致。
	preview := textutil.TruncateStr(output, 160)
	slog.Info("subagent: tool call", "tool", tcc.Name, "output", preview)
	// 工具状态直达 sub_tool_end 事件：失败不再伪装成 completed（与主循环 toolEventStatus 同口径）
	a.Emit(AgentEvent{Kind: EventSubToolEnd, Tool: "spawn_subagent", RunID: runID,
		Status: toolEventStatus(status), Text: preview})
	return output, true
}
