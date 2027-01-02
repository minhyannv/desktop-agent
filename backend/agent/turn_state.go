package agent

import (
	"context"

	"desktop-agent/backend/config"
	"desktop-agent/backend/session"
	"desktop-agent/backend/textutil"

	"github.com/openai/openai-go/v3"
)

// turnState 是单回合内 Run 与其拆分方法共享的可变状态。
// 全部字段仅回合 goroutine 读写，无需加锁；跨 goroutine 的回合级计数
// （roundsSinceTodo、turnActive、compacting 等）放在 Agent 的原子字段上。
type turnState struct {
	status            string             // 回合结束状态（turnDone / turnError / turnCancelled / turnMaxTokens / turnBlocked）
	attachments       []string           // 本回合图片附件原始路径（写入 TurnSummary.Attachments）
	timeline          []session.TurnItem // 本回合有序展示时间线（用户输入/助手中间答复/工具步骤/系统提示）
	pendingAssistant  string             // 最近一次已定稿的助手文本：后续还有活动则落入时间线，否则作为 Final
	errText           string             // 错误文本（成功为空）
	model             string             // 本回合绑定的模型名（回合起点快照）
	modelConfig       config.ModelConfig // 本回合绑定的模型参数（采样/思考选项）
	client            openai.Client      // 本回合绑定的客户端
	steps             []session.TurnStep // 本回合的工具步骤
	notices           []string           // 本回合产生的系统提示行
	reactiveRetries   int                // prompt 超长应急压缩已重试次数（上限 maxReactiveRetries）
	cancelReported    bool               // EventTurnCancel 是否已上报（取消检查点多个，事件只发一次）
	pendingTool       string             // 已发 ToolStart 但尚未发 ToolEnd 的工具名
	pendingDetail     string             // 该工具的参数预览（落档回合步骤用）
	pendingCallID     string             // 当前工具的调用 ID（事件配对用）
	todoFinishNags    int                // 回合末因 todo 未完成而强制继续的次数（上限 maxTodoFinishNags）
	stopHookNags      int                // 回合末 Stop hook 要求继续的次数（上限 maxStopHookNags）
	finalized         bool               // 回合实质完成（最终答案已入历史）：此后 ctx 取消不改判状态
	additionalContext []string           // 本回合 UserPromptSubmit / PreCompact 等 hook 附加上下文
	preCompactBlock   string             // 最近一次 PreCompact 阻止压缩的原因
	autoCompactPaused bool               // 本回合自动压缩已失败/被阻止：不再每轮重复调用摘要模型
}

// cancellationReclassifies 判断收尾窗口内到达的取消信号是否改判回合状态。
// 最终答案已入历史后仍有收尾工作（sysCtx 刷新、落盘），此时到达的取消不得把 done 改判成 cancelled，
// 否则 cron 会被误记「已手动取消」、清空输出、不发结果邮件。
// 只有默认的 turnDone 会被改判；error / max_tokens / blocked 是回合内已明确的终态，不受取消影响。
func (s *turnState) cancellationReclassifies(ctxErr error) bool {
	return ctxErr != nil && !s.finalized && s.status == turnDone
}

// shouldPersist 判断本回合是否落盘：提交被拦截的输入当作不存在。
func (s *turnState) shouldPersist() bool { return s.status != turnBlocked }

// startTool 登记一个工具步骤的开始：发出 ToolStart 事件、
// 挂起 pending 状态（等 endTool 收敛）并记录参数日志。
func (a *Agent) startTool(st *turnState, name, args string) {
	// 模型在调用工具前已输出的讲解属于中间答复，先按时间线落位再开始工具步骤。
	st.flushAssistant()
	// 参数预览会进前端工具卡、回合摘要并落盘会话快照，
	// 与日志一样需要脱敏（printToolArgs 只处理了日志那一路）。
	detail := textutil.RedactSecrets(textutil.TruncateStr(args, 160))
	a.Emit(AgentEvent{Kind: EventToolStart, Tool: name, Detail: detail, CallID: st.pendingCallID})
	st.pendingTool, st.pendingDetail = name, detail
	a.printToolArgs(args)
}

// endTool 收敛当前工具步骤：发出配对的 ToolEnd 事件并把步骤落档回合摘要。
// pendingTool 记录「已发 ToolStart 但尚未发 ToolEnd」的工具，任何
// 分支（参数解析失败、权限拒绝、取消、回合提前结束）都必须配对收敛，
// 否则前端工具活动卡会永久停在「运行中」。
func (a *Agent) endTool(st *turnState, status, text string, full ...string) {
	if st.pendingTool == "" {
		return
	}
	name, detail, callID := st.pendingTool, st.pendingDetail, st.pendingCallID
	st.pendingTool, st.pendingDetail, st.pendingCallID = "", "", ""
	// 输出预览同时进 UI 事件与会话快照，统一在收口处脱敏。
	text = textutil.RedactSecrets(text)
	// full 只走事件通道给当前 UI 展开查看，不落档会话快照（避免历史膨胀）。
	fullDetail := ""
	if len(full) > 0 {
		fullDetail = textutil.RedactSecretPatterns(textutil.TruncateStr(full[0], 20000))
	}
	a.Emit(AgentEvent{Kind: EventToolEnd, Tool: name, Status: status,
		Text: text, Detail: fullDetail, CallID: callID})
	st.steps = append(st.steps, session.TurnStep{
		Action: name, Detail: detail, Output: text, Status: status,
	})
	st.timeline = append(st.timeline, session.TurnItem{
		Kind: session.TurnItemKindTool,
		Step: &st.steps[len(st.steps)-1],
	})
}

// appendNotice 按发生顺序记录一条回合内系统提示，并同步到展示时间线。
func (st *turnState) appendNotice(text string) {
	st.flushAssistant()
	st.notices = append(st.notices, text)
	st.timeline = append(st.timeline, session.TurnItem{
		Kind: session.TurnItemKindNotice,
		Text: text,
	})
}

// appendUser 按生效顺序把一条用户原始输入写入展示时间线。
func (st *turnState) appendUser(text string) {
	st.flushAssistant()
	st.timeline = append(st.timeline, session.TurnItem{
		Kind: session.TurnItemKindUser,
		Text: text,
	})
}

// appendThinking 按发生顺序把一次已定稿的模型思考内容写入展示时间线。
// 同一轮后续的助手正文、工具步骤都会排在其后，前端按时间线原样交错渲染。
func (st *turnState) appendThinking(text string) {
	if text == "" {
		return
	}
	st.flushAssistant()
	st.timeline = append(st.timeline, session.TurnItem{
		Kind: session.TurnItemKindThinking,
		Text: text,
	})
}

// recordAssistantCommit 记录最近一次已定稿的助手正文，等待判断它是最终答复
// 还是后续还有工具调用/系统提示/用户插话的中间答复。
func (st *turnState) recordAssistantCommit(text string) {
	st.pendingAssistant = text
}

// flushAssistant 把尚未落位的助手正文写入时间线（后续有工具、提示或用户插话）。
func (st *turnState) flushAssistant() {
	if st.pendingAssistant == "" {
		return
	}
	st.timeline = append(st.timeline, session.TurnItem{
		Kind: session.TurnItemKindAssistant,
		Text: st.pendingAssistant,
	})
	st.pendingAssistant = ""
}

// cancelled 检查用户主动中断并上报：中断是正常操作，UI 渲染为中性
// 「已停止」而非红色失败。多个检查点调用，取消事件只上报一次。
// 返回 true 表示回合已被中断，调用方应立即终止。
func (a *Agent) cancelled(st *turnState, ctx context.Context) bool {
	if ctx.Err() == nil {
		return false
	}
	if !st.cancelReported {
		st.cancelReported = true
		a.Emit(AgentEvent{Kind: EventTurnCancel, Text: "回合已被用户中断"})
	}
	return true
}
