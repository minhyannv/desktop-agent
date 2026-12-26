package agent

import (
	"context"
	"desktop-agent/backend/compact"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/recovery"
	"desktop-agent/backend/textutil"
	"strings"

	"github.com/openai/openai-go/v3"
)

// handleLLMError 处理一次 LLM 调用失败。
// 用户取消优先于错误上报：Stop 落在流式调用期间时透传 ctx.Err()，由 cancelled 上报取消事件。
// 其余错误按超长恢复阶梯重试，或按错误终止回合。
// 返回 true 表示回合已终止，false 表示已安排重试。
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
	a.logger().Warn("turn: LLM call failed", "err", err)
	a.failTurn(st, textutil.TruncateStr(err.Error(), 200))
	return true
}

// compressPipeline 依次执行 L3→L1→L2 三层压缩，仍超限则触发 L4 完整摘要
// （经 emitCompactEvents 维护压缩事件对与回合摘要提示行）。
// 返回压缩后可直接用于本轮请求的历史快照。
func (a *Agent) compressPipeline(st *turnState, msgs []openai.ChatCompletionMessageParamUnion) []openai.ChatCompletionMessageParamUnion {
	msgs = compact.ToolResultBudget(a.toolResultsDir, msgs, compact.BudgetMaxBytes, a.logger())
	msgs = compact.SnipWithArchive(msgs, compact.MaxMessages, a.transcriptDir, a.logger())
	msgs = compact.MicroWithArchive(msgs, a.transcriptDir, a.logger())
	if compact.EstimateSize(msgs) > a.contextLimitBytes() && !st.autoCompactPaused {
		pre := a.triggerPreCompact("auto", "")
		if pre.BlockReason != "" {
			a.onPreCompactBlocked(st, "auto", pre.BlockReason)
			st.autoCompactPaused = true
			a.msgsReplace(msgs)
			return msgs
		}
		a.logger().Info("compact: auto compact triggered")
		changed := a.emitCompactEvents(st, msgs, func() []openai.ChatCompletionMessageParamUnion {
			call, model, opts := a.compactTarget(st)
			return compact.CompactHistory(a.auxCtx(), a.logger(), call, model, a.transcriptDir, pre.Instructions, msgs, opts...)
		})
		if !changed {
			// 摘要失败或无可压缩前缀：本回合不再每轮重复调用摘要模型，
			// 仍把 L1-L3 的裁剪结果保留在历史里（不能退回未裁剪的旧历史）。
			st.autoCompactPaused = true
			a.msgsReplace(msgs)
		}
		return a.msgsSnapshot()
	}
	a.msgsReplace(msgs)
	return msgs
}

// prependUserMessageText 在 user 消息的文本部分前拼接 prefix，兼容纯文本与
// 图片 content parts：改写首个文本部分，不修改原消息的 parts 底层数组；
// content parts 没有文本部分时在最前面插入一个文本部分承载注入内容。
func prependUserMessageText(m openai.ChatCompletionMessageParamUnion, prefix string) (openai.ChatCompletionMessageParamUnion, bool) {
	if m.OfUser == nil {
		return m, false
	}
	if s := m.OfUser.Content.OfString; s.Valid() {
		return openai.UserMessage(prefix + "\n\n" + s.Value), true
	}
	parts := m.OfUser.Content.OfArrayOfContentParts
	if len(parts) == 0 {
		return openai.UserMessage(prefix), true
	}
	copied := make([]openai.ChatCompletionContentPartUnionParam, len(parts))
	copy(copied, parts)
	for i := range copied {
		if copied[i].OfText != nil {
			copied[i] = openai.TextContentPart(prefix + "\n\n" + copied[i].OfText.Text)
			return openai.UserMessage(copied), true
		}
	}
	copied = append([]openai.ChatCompletionContentPartUnionParam{openai.TextContentPart(prefix)}, copied...)
	return openai.UserMessage(copied), true
}

// appendUserMessageText 把 suffix 合并到 user 消息的文本部分（保留图片 parts）。
func appendUserMessageText(m openai.ChatCompletionMessageParamUnion, suffix string) (openai.ChatCompletionMessageParamUnion, bool) {
	if m.OfUser == nil {
		return m, false
	}
	merge := func(orig string) string {
		merged := strings.TrimSpace(orig)
		if merged != "" {
			merged += "\n\n"
		}
		return merged + suffix
	}
	if s := m.OfUser.Content.OfString; s.Valid() {
		return openai.UserMessage(merge(s.Value)), true
	}
	parts := m.OfUser.Content.OfArrayOfContentParts
	if len(parts) == 0 {
		return openai.UserMessage(suffix), true
	}
	copied := make([]openai.ChatCompletionContentPartUnionParam, len(parts))
	copy(copied, parts)
	for i := range copied {
		if copied[i].OfText != nil {
			copied[i] = openai.TextContentPart(merge(copied[i].OfText.Text))
			return openai.UserMessage(copied), true
		}
	}
	copied = append(copied, openai.TextContentPart(suffix))
	return openai.UserMessage(copied), true
}

// buildRequestMessagesWithContext 构造本轮请求消息：把 hook 附加上下文
// 注入到最后一条 user 消息（纯文本或带图片/音频的 content parts）。记忆与人格一样
// 走系统提示注入，不在此处拼接。注入位置每轮动态定位（压缩流水线可能移动历史，
// 固定索引会错位）；不写入持久化历史，不作为聊天消息展示。
func buildRequestMessagesWithContext(msgs []openai.ChatCompletionMessageParamUnion,
	hookContexts ...string) []openai.ChatCompletionMessageParamUnion {
	var parts []string
	if reminder := hooks.SystemReminderBlocks(hookContexts...); reminder != "" {
		parts = append(parts, reminder)
	}
	if len(parts) == 0 {
		return msgs
	}
	prefix := strings.Join(parts, "\n\n")
	requestMessages := make([]openai.ChatCompletionMessageParamUnion, len(msgs))
	copy(requestMessages, msgs)
	for i := len(requestMessages) - 1; i >= 0; i-- {
		if requestMessages[i].OfUser == nil {
			continue
		}
		if updated, ok := prependUserMessageText(requestMessages[i], prefix); ok {
			requestMessages[i] = updated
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
		pre := a.triggerPreCompact("auto", "")
		if pre.BlockReason != "" {
			a.onPreCompactBlocked(st, "auto", pre.BlockReason)
			return outcomeExhausted
		}
		a.logger().Warn("compact: reactive compact triggered")
		fallbackTrimmed := false
		in := a.msgsSnapshot()
		a.emitCompactEvents(st, in, func() []openai.ChatCompletionMessageParamUnion {
			call, model, opts := a.compactTarget(st)
			out, trimmed := compact.ReactiveCompact(a.auxCtx(), a.logger(), call, model, a.transcriptDir, pre.Instructions, in, opts...)
			fallbackTrimmed = trimmed
			return out
		})
		if fallbackTrimmed {
			// 摘要在 compact 内部已退化为尾部裁剪：同步置位，避免下一次 too-long 再裁一遍。
			a.recoveryState.MarkTailTrimAttempted()
		}
		st.reactiveRetries++
		return outcomeRecovered
	}
	if !a.recoveryState.HasAttemptedTailTrim() {
		a.msgsReplace(compact.ReactiveTailTrimWithArchive(a.msgsSnapshot(), a.transcriptDir, a.logger()))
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
	// 首次升级：不 append 截断输出，同请求重试。
	// 显式配置的最大输出已不低于升级值时，升级前后请求完全相同，
	// 跳过这次空转，直接进入续写路径。
	if !a.recoveryState.HasEscalated() {
		before := requestMaxTokens(st.modelConfig, false)
		a.recoveryState.SetEscalated()
		if after := requestMaxTokens(st.modelConfig, true); after > before {
			a.logger().Warn("max_tokens: escalating", "from", before, "to", after)
			return false
		}
	}
	// 截断输出含 tool_calls 时不能 append 原消息：后面是 user 续写提示，
	// 协议要求 assistant(tool_calls) 后紧跟全部 tool result，否则坏历史被持久化。
	// 只保留可续写文本，被截断损坏的 tool_calls 参数直接丢弃。
	if msg.Content != "" {
		a.msgsAppend(openai.AssistantMessage(msg.Content))
	}
	if a.recoveryState.RecoveryCount() < recovery.MaxRecoveryRetries {
		a.appendContinuationPrompt()
		a.recoveryState.IncrRecoveryCount()
		a.logger().Warn("max_tokens: continuation", "attempt", a.recoveryState.RecoveryCount(), "limit", recovery.MaxRecoveryRetries)
		return false
	}
	a.logger().Warn("max_tokens: recovery limit reached")
	// 重试耗尽也要置位结束状态并显式上报错误、写入错误历史：
	// 否则前端收不到 EventError 会把失败回合当成「正常完成但无回复」显示占位，
	// 下一回合上下文也缺少上一轮异常终止的收尾说明。
	errText := "max_tokens: recovery limit reached"
	st.status = turnMaxTokens
	st.errText = errText
	a.Emit(AgentEvent{Kind: EventError, Text: errText})
	a.appendErrorHistoryMessage(errText)
	return true
}

// appendErrorHistoryMessage 把终止错误写入模型历史，供下一回合上下文引用。
// 若历史末尾已是 assistant 消息（本次截断响应保留了半截正文），把错误说明合并进同一条，
// 避免产生连续两条 assistant 消息。
func (a *Agent) appendErrorHistoryMessage(errText string) {
	note := "[Error] " + errText
	msgs := a.msgsSnapshot()
	if len(msgs) > 0 && msgs[len(msgs)-1].OfAssistant != nil {
		if s := msgs[len(msgs)-1].OfAssistant.Content.OfString; s.Valid() {
			content := strings.TrimSpace(s.Value)
			if content != "" {
				content += "\n\n"
			}
			msgs[len(msgs)-1] = openai.AssistantMessage(content + note)
			a.msgsReplace(msgs)
			return
		}
	}
	a.msgsAppend(openai.AssistantMessage(note))
}

// appendContinuationPrompt 追加 max_tokens 续写提示；若历史末尾已是 user 消息
// （空截断响应/连续续写），合并到最后一条 user 文本部分（兼容 content parts），
// 避免给部分兼容端点发送连续 user 消息。
func (a *Agent) appendContinuationPrompt() {
	msgs := a.msgsSnapshot()
	if len(msgs) > 0 {
		last := msgs[len(msgs)-1]
		if last.OfUser != nil {
			if merged, ok := appendUserMessageText(last, recovery.ContinuationPrompt); ok {
				msgs[len(msgs)-1] = merged
				a.msgsReplace(msgs)
				return
			}
		}
	}
	a.msgsAppend(openai.UserMessage(recovery.ContinuationPrompt))
}

// terminateTooLong 落档「压缩耗尽仍超长」的截断终止：
// 与 length 撞顶同为截断终止，按 max_tokens 口径落档并写入终止说明
// （压缩手段已全部尝试，对话无法继续）。
func (a *Agent) terminateTooLong(st *turnState, err error) {
	a.logger().Warn("turn: unrecoverable, still too long after compact")
	errText := err.Error()
	if st.preCompactBlock != "" {
		errText = "Context too large; PreCompact hook blocked compaction: " + st.preCompactBlock
	}
	errText = textutil.TruncateStr(errText, 200)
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
