// LLM 错误恢复、上下文压缩与请求消息构造。
// 恢复阶梯与状态落档口径集中在此，回合编排见 turn.go。
package agent

import (
	"context"
	"desktop-agent/backend/compact"
	"desktop-agent/backend/recovery"
	"desktop-agent/backend/textutil"
	"log/slog"

	"github.com/openai/openai-go/v3"
)

// handleLLMError 处理一次 LLM 调用失败。
// 用户取消优先于错误上报：Stop 落在 LLM 流式调用期间时 withRetry
// 透传 ctx.Err()，走 cancelled() 让取消事件（EventTurnCancel）照常
// 发出——直接 return 会既不取消也不报错，前端把回合渲染成「完成」
// 并借用上一回合的文本。
// 其余错误按超长恢复阶梯重试或按错误终止回合。
// 返回 true 表示回合已终止（调用方立即返回），false 表示已安排重试。
func (a *Agent) handleLLMError(ctx context.Context, st *turnState, err error) bool {
	if a.cancelled(st, ctx) {
		return true
	}
	switch a.recoverFromPromptTooLong(err, st) {
	case outcomeRecovered:
		return false
	case outcomeExhausted:
		a.terminateTooLong(st, err)
		return true
	}
	slog.Warn("turn: LLM call failed", "err", err)
	a.failTurn(st, textutil.TruncateStr(err.Error(), 200))
	return true
}

// compressPipeline 依次执行 L3→L1→L2 三层压缩，仍超限则触发 L4 完整摘要
// （经 emitCompactEvents 维护压缩事件对与回合摘要提示行）。
// 返回压缩后可直接用于本轮请求的历史快照。
func (a *Agent) compressPipeline(msgs []openai.ChatCompletionMessageParamUnion) []openai.ChatCompletionMessageParamUnion {
	msgs = compact.ToolResultBudget(a.toolResultsDir, msgs, compact.BudgetMaxBytes)
	msgs = compact.Snip(msgs, compact.MaxMessages)
	msgs = compact.Micro(msgs)
	if compact.EstimateSize(msgs) > compact.ContextLimit {
		slog.Info("compact: auto compact triggered")
		a.emitCompactEvents(func() []openai.ChatCompletionMessageParamUnion {
			client, model := a.llmSnapshot()
			return compact.CompactHistory(a.auxCtx(), client, model, a.transcriptDir, msgs, reasoningSuppressOpts()...)
		})
		return a.msgsSnapshot()
	}
	a.msgsReplace(msgs)
	return msgs
}

// buildRequestMessages 构造本轮请求消息：把记忆内容注入到最后一条
// user 消息。注入位置每轮动态定位（压缩流水线可能移动历史，
// 固定索引会错位）；无记忆时原样返回。
func buildRequestMessages(msgs []openai.ChatCompletionMessageParamUnion, memoriesContent string) []openai.ChatCompletionMessageParamUnion {
	if memoriesContent == "" {
		return msgs
	}
	requestMessages := make([]openai.ChatCompletionMessageParamUnion, len(msgs))
	copy(requestMessages, msgs)
	for i := len(requestMessages) - 1; i >= 0; i-- {
		m := requestMessages[i]
		if m.OfUser != nil && m.OfUser.Content.OfString.Valid() {
			orig := m.OfUser.Content.OfString.Value
			requestMessages[i] = openai.UserMessage(memoriesContent + "\n\n" + orig)
			break
		}
	}
	return requestMessages
}

// promptTooLongOutcome 是 prompt 超长错误的处理结果。
type promptTooLongOutcome int

const (
	outcomeNotTooLong promptTooLongOutcome = iota // 非超长错误：按普通错误终止
	outcomeRecovered                              // 已恢复：原请求重试
	outcomeExhausted                              // 恢复手段耗尽：按截断终止口径落档
)

// recoverFromPromptTooLong 处理 LLM 调用报 prompt 超长时的恢复阶梯：
// 第一级 reactiveCompact（LLM 摘要式应急压缩，限 compact.MaxReactiveRetries 次），
// 第二级 reactiveTailTrim（尾部裁剪，每回合至多一次），两级都经
// emitCompactEvents 维护压缩事件对与回合摘要提示行。
// 恢复成功后调用方以原请求重试。
func (a *Agent) recoverFromPromptTooLong(err error, st *turnState) promptTooLongOutcome {
	if !recovery.IsPromptTooLongErr(err) {
		return outcomeNotTooLong
	}
	if st.reactiveRetries < compact.MaxReactiveRetries {
		slog.Warn("compact: reactive compact triggered")
		a.emitCompactEvents(func() []openai.ChatCompletionMessageParamUnion {
			client, model := a.llmSnapshot()
			return compact.ReactiveCompact(a.auxCtx(), client, model, a.transcriptDir, a.msgsSnapshot(), reasoningSuppressOpts()...)
		})
		st.reactiveRetries++
		return outcomeRecovered
	}
	if !a.recoveryState.HasAttemptedTailTrim() {
		a.msgsReplace(compact.ReactiveTailTrim(a.msgsSnapshot()))
		a.recoveryState.MarkTailTrimAttempted()
		return outcomeRecovered
	}
	return outcomeExhausted
}

// handleLengthFinish 处理 finish_reason=length 的输出截断：
// 首次撞顶升级 max_tokens 后原请求重试（不 append 截断输出）；
// 升级后仍截断则只保留可续写文本并注入续写提示继续（受 maxRecoveryRetries
// 限次）；续写额度耗尽按 max_tokens 口径终止。
// 返回 true 表示回合已终止（调用方立即返回），false 表示已安排重试。
func (a *Agent) handleLengthFinish(st *turnState, msg *openai.ChatCompletionMessage) bool {
	// 首次升级：不 append 截断输出，同请求重试
	if !a.recoveryState.HasEscalated() {
		a.recoveryState.SetEscalated()
		slog.Warn("max_tokens: escalating", "from", recovery.DefaultMaxTokens, "to", recovery.EscalatedMaxTokens)
		return false
	}
	// 截断输出含 tool_calls 时不能 append 原消息：后面是 user 续写提示，
	// 协议要求 assistant(tool_calls) 后紧跟全部 tool result，否则坏历史被持久化。
	// 只保留可续写文本，被截断损坏的 tool_calls 参数直接丢弃。
	if msg.Content != "" {
		a.msgsAppend(openai.AssistantMessage(msg.Content))
	}
	if a.recoveryState.RecoveryCount() < recovery.MaxRecoveryRetries {
		a.msgsAppend(openai.UserMessage(recovery.ContinuationPrompt))
		a.recoveryState.IncrRecoveryCount()
		slog.Warn("max_tokens: continuation", "attempt", a.recoveryState.RecoveryCount(), "limit", recovery.MaxRecoveryRetries)
		return false
	}
	slog.Warn("max_tokens: recovery limit reached")
	// 重试耗尽也要置位结束状态：否则回合摘要以 done 收尾并携带半截文本。
	st.status = turnMaxTokens
	st.errText = "max_tokens: recovery limit reached"
	return true
}

// terminateTooLong 落档「压缩耗尽仍超长」的截断终止：
// 与 length 撞顶同为截断终止，按 max_tokens 口径落档并写入终止说明
// （压缩手段已全部尝试，对话无法继续）。
func (a *Agent) terminateTooLong(st *turnState, err error) {
	slog.Warn("turn: unrecoverable, still too long after compact")
	errText := textutil.TruncateStr(err.Error(), 200)
	a.Emit(AgentEvent{Kind: EventError, Text: errText})
	st.status = turnMaxTokens
	st.errText = errText
	a.msgsAppend(openai.AssistantMessage(
		"[Error] Context too large, cannot continue."))
}

// failTurn 以错误终止回合：上报错误事件、置位错误结束状态，
// 并把错误文本以 assistant 消息写入历史（供下一回合上下文引用）。
func (a *Agent) failTurn(st *turnState, errText string) {
	a.Emit(AgentEvent{Kind: EventError, Text: errText})
	st.status = turnError
	st.errText = errText
	a.msgsAppend(openai.AssistantMessage("[Error] " + errText))
}
