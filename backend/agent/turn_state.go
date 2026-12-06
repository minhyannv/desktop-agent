// 单回合内可变状态与工具卡配对。
// 这些字段只由回合 goroutine 读写；跨 goroutine 的计数放在 Agent 的原子字段上。
package agent

import (
	"context"
	"desktop-agent/backend/session"
	"desktop-agent/backend/textutil"
)

// turnState 是单回合内 Run 与其拆分方法共享的可变状态。
// 全部字段仅回合 goroutine 读写，无需加锁；跨 goroutine 的回合级计数
// （roundsSinceTodo、turnActive、streamDisabled）放在 Agent 的原子字段上。
type turnState struct {
	status          string // 回合结束状态（turnDone / turnError / turnCancelled / turnMaxTokens / turnBlocked）
	errText         string // 错误文本（成功为空）
	reactiveRetries int    // prompt 超长应急压缩已重试次数（上限 maxReactiveRetries）
	cancelReported  bool   // EventTurnCancel 是否已上报（取消检查点多个，事件只发一次）
	pendingTool     string // 已发 ToolStart 但尚未发 ToolEnd 的工具名
	pendingDetail   string // 该工具的参数预览（落档回合步骤用）
	todoFinishNags  int    // 回合末因 todo 未完成而强制继续的次数（上限 maxTodoFinishNags）
	finalized       bool   // 回合实质完成（最终答案已入历史）：此后 ctx 取消不改判状态
	memoryWritten   bool   // 本回合 memory_write 已成功落盘：回合末跳过后台提取，避免旧快照覆盖/复活
}

// cancellationReclassifies 判断收尾窗口内到达的取消信号是否改判回合状态。
// why: 最终答案已入历史后记忆提取仍可能持续数秒，此时 CancelRun / RemoveJob /
// 退出发出的取消不得把完成回合记成 cancelled，否则 cron 被误记「已手动取消」、
// 输出清空、结果邮件不发。finalized 是并发契约，只能封装不能删。
// 只有默认的 turnDone 会被改判：error / max_tokens / blocked 是回合内已经
// 明确的终态，取消不该把它们抹掉（否则拦截输入反而落档、错误态丢失）。
func (s *turnState) cancellationReclassifies(ctxErr error) bool {
	return ctxErr != nil && !s.finalized && s.status == turnDone
}

// shouldPersist 判断本回合是否落盘：提交被拦截的输入当作不存在。
func (s *turnState) shouldPersist() bool { return s.status != turnBlocked }

// startTool 登记一个工具步骤的开始：发出 ToolStart 事件、
// 挂起 pending 状态（等 endTool 收敛）并记录参数日志。
func (a *Agent) startTool(st *turnState, name, args string) {
	a.Emit(AgentEvent{Kind: EventToolStart, Tool: name,
		Detail: textutil.TruncateStr(args, 160)})
	st.pendingTool, st.pendingDetail = name, textutil.TruncateStr(args, 160)
	printToolArgs(args)
}

// endTool 收敛当前工具步骤：发出配对的 ToolEnd 事件并把步骤落档回合摘要。
// pendingTool 记录「已发 ToolStart 但尚未发 ToolEnd」的工具，任何
// 分支（参数解析失败、权限拒绝、取消、回合提前结束）都必须配对收敛，
// 否则前端工具活动卡会永久停在「运行中」。
func (a *Agent) endTool(st *turnState, status, text string) {
	if st.pendingTool == "" {
		return
	}
	name, detail := st.pendingTool, st.pendingDetail
	st.pendingTool, st.pendingDetail = "", ""
	a.Emit(AgentEvent{Kind: EventToolEnd, Tool: name, Status: status, Text: text})
	a.turnSteps = append(a.turnSteps, session.TurnStep{
		Action: name, Detail: detail, Output: text, Status: status,
	})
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
