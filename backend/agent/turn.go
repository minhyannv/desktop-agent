// 一个回合的完整生命周期都在这个文件里：Run 是编排骨架，
// 下面按「准备 → 单轮 → 收尾」分层展开。读代码从 Run 开始往下即可。
package agent

import (
	"context"
	"log/slog"

	"github.com/openai/openai-go/v3"
)

// maxTodoFinishNags 是「回合末仍有未完成 todo」时最多强制模型继续的轮数。
// todo 设计为回合内完成：模型给出最终文本但 todo 未收尾时注入提醒要求继续，
// 超过上限则放行，防止模型反复无视提醒导致回合无法结束。
const maxTodoFinishNags = 3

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
func (s *turnState) cancellationReclassifies(ctxErr error) bool {
	return ctxErr != nil && !s.finalized
}

// shouldPersist 判断本回合是否落盘：提交被拦截的输入当作不存在。
func (s *turnState) shouldPersist() bool { return s.status != turnBlocked }

// turnInputs 是回合起点算一次、整个回合固定不变的请求上下文。
// 压缩流水线可能移动历史，所以记忆注入位置每轮动态定位，不存索引。
type turnInputs struct {
	system      string
	memories    string
	toolDefs    []openai.ChatCompletionToolUnionParam
	mcpHandlers map[string]func(ctx context.Context, args map[string]any) string
}

// roundOutcome 表达一轮结束后是再来一次请求，还是整个回合结束。
type roundOutcome int

const (
	roundRetry  roundOutcome = iota // 工具结果已入史 / 可重试错误：继续下一轮请求
	roundFinish                     // 完成、失败或取消：交给收尾 defer 落盘
)

// Run 执行一个回合：准备 → 循环（LLM / 工具）→ 收尾落盘。
//
// defer 按注册逆序执行：
//
//	resetTurnCtx → clearTurnLLM → finishTurn → EventTurnEnd → turnActive=false
//
// 关键契约只有一条：finishTurn 必须早于 EventTurnEnd。前端收到「回合结束」
// 就可能立刻发起下一回合，届时会话必须已落盘、悬挂的 tool_use 必须已清理。
// 模型/客户端在回合起点绑定为快照，用户中途切换模型只影响下一回合，
// 不会出现「新客户端 + 旧模型名」的错配请求。
func (a *Agent) Run(ctx context.Context, userInput string) {
	a.turnActive.Store(true)
	defer a.turnActive.Store(false)

	// 工具步骤与系统提示行在 saveSession 时落入回合摘要，供重启/切换会话后原样恢复。
	a.turnSteps = nil
	a.turnNotices = nil
	st := &turnState{status: turnDone}

	a.Emit(AgentEvent{Kind: EventTurnStart, Text: userInput})
	defer a.Emit(AgentEvent{Kind: EventTurnEnd})
	defer a.finishTurn(ctx, st, userInput)

	if a.blockedPrompt(st, userInput) {
		return
	}
	if !a.prepareTurn(ctx, st, userInput) {
		return
	}
	defer a.clearTurnLLM()
	defer a.resetTurnCtx()

	memories := a.memory.LoadMemories(ctx, a.msgsSnapshot())
	in := turnInputs{system: a.systemPrompt(), memories: memories}
	in.toolDefs, in.mcpHandlers = a.assembleToolPool()

	a.runTurnLoop(ctx, st, in)
}

// blockedPrompt 在提交阶段拦截输入（敏感词等）：不发给模型，只回一条错误事件。
func (a *Agent) blockedPrompt(st *turnState, userInput string) bool {
	reason := a.hooks.TriggerUserPromptSubmit(userInput)
	if reason == "" {
		return false
	}
	slog.Warn("turn: prompt blocked", "reason", reason)
	st.status = turnBlocked
	st.errText = reason
	a.Emit(AgentEvent{Kind: EventError, Text: reason})
	return true
}

// prepareTurn 完成回合起点的三件绑定：输入入史、模型快照、恢复态复位。
// 返回 false 表示回合未真正开始（未配置模型），此时不注册清理用的 defer。
func (a *Agent) prepareTurn(ctx context.Context, st *turnState, userInput string) bool {
	a.msgsAppend(openai.UserMessage(userInput))
	// 入史后立刻落盘：崩溃窗口从「整个回合」收敛到 append 与本次落盘之间的毫秒级。
	a.persistTurnInput()

	llm := a.cfg.LLMInfo()
	// 空地址会让客户端静默打到 api.openai.com 默认端点，白等连接超时才报英文网络错误。
	if llm.Model == "" {
		slog.Warn("turn: no model configured")
		a.failTurn(st, "尚未配置模型，请在设置页添加")
		return false
	}
	a.turnModel = llm.Model
	a.turnClient = NewLLMClient(llm.BaseURL, llm.APIKey)

	// 升级/续写/应急裁剪均为回合内手段，不跨回合泄漏。
	a.recoveryState.ResetTurnScopes()
	a.setTurnCtx(ctx)
	return true
}

func (a *Agent) clearTurnLLM() {
	var empty openai.Client
	a.turnModel, a.turnClient = "", empty
}

// finishTurn 是回合收尾 defer：配对未结束的工具卡、清理悬挂 tool_use、
// 按最终状态决定是否落盘。中断可能落在 assistant(tool_use) 与 results 之间，
// 不清理会让下一回合被 API 拒绝。既有的状态覆盖行为原样保留。
func (a *Agent) finishTurn(ctx context.Context, st *turnState, userInput string) {
	a.endTool(st, toolEndCancelled, "回合中断，工具未执行完")
	if st.cancellationReclassifies(ctx.Err()) {
		st.status = turnCancelled // 原样保留：仍会覆盖 error / max_tokens / blocked
	}
	a.msgsReplace(trimDanglingToolUse(a.msgsSnapshot()))
	if st.shouldPersist() {
		a.saveSession(userInput, st.status, st.errText)
	}
}

// runTurnLoop 驱动「请求 LLM → 处理响应 → 执行工具」循环，直到单轮返回 roundFinish。
func (a *Agent) runTurnLoop(ctx context.Context, st *turnState, in turnInputs) {
	for {
		if a.cancelled(st, ctx) {
			return
		}
		if a.runTurnRound(ctx, st, in) == roundFinish {
			return
		}
	}
}

// runTurnRound 执行一轮。只有确实需要再发一次请求时才返回 roundRetry：
// 工具结果已入史、错误可重试、todo 提醒已注入。其余路径一律 roundFinish。
func (a *Agent) runTurnRound(ctx context.Context, st *turnState, in turnInputs) roundOutcome {
	if a.roundsSinceTodo.Load() >= 3 {
		a.msgsAppend(openai.UserMessage("<reminder>Update your todos.</reminder>"))
		a.roundsSinceTodo.Store(0)
	}

	// 记忆提取必须用压缩前的独立副本：compressPipeline 会经 msgsReplace
	// 改写 a.messages，直接复用 raw 切片会读到压缩后的内容。这个 copy 不能省。
	raw := a.msgsSnapshot()
	beforeCompress := make([]openai.ChatCompletionMessageParamUnion, len(raw))
	copy(beforeCompress, raw)
	requestMessages := a.compressPipeline(raw)

	resp, err := a.callLLM(ctx, in.system, buildRequestMessages(requestMessages, in.memories), in.toolDefs)
	if err != nil {
		if a.handleLLMError(ctx, st, err) {
			return roundFinish
		}
		return roundRetry
	}
	st.reactiveRetries = 0

	// 部分 OpenAI 兼容端点返回 200 + 空 choices，直接索引 [0] 会在回合 goroutine 里 panic。
	if len(resp.Choices) == 0 {
		errText := "LLM 返回空 choices（异常响应）"
		slog.Warn(errText)
		a.failTurn(st, errText)
		return roundFinish
	}
	msg := resp.Choices[0].Message
	if resp.Choices[0].FinishReason == "length" {
		if a.handleLengthFinish(st, &msg) {
			return roundFinish
		}
		return roundRetry
	}

	if msg.Content != "" || len(msg.ToolCalls) > 0 {
		a.msgsAppend(msg.ToParam())
	}

	if len(msg.ToolCalls) == 0 {
		return a.finishWithoutToolCalls(ctx, st, beforeCompress)
	}

	a.roundsSinceTodo.Add(1)
	results, interrupted := a.dispatchToolCalls(ctx, st, msg, in.mcpHandlers)
	if interrupted {
		// 已收集的部分结果有意不入史，悬挂 tool_use 由 finishTurn 清理。
		return roundFinish
	}
	a.msgsAppend(results...)
	return roundRetry
}

// finishWithoutToolCalls 处理模型给出最终文本的路径：todo 未收尾时先提醒继续，
// 否则标记回合实质完成，再做记忆提取与 sysCtx 刷新（两者都在收尾窗口内）。
func (a *Agent) finishWithoutToolCalls(ctx context.Context, st *turnState,
	beforeCompress []openai.ChatCompletionMessageParamUnion,
) roundOutcome {
	if reminder := unfinishedTodoReminder(a, st); reminder != "" {
		st.todoFinishNags++
		a.msgsAppend(openai.UserMessage(reminder))
		a.turnNotices = append(a.turnNotices, "待办未完成，已提醒继续")
		return roundRetry
	}
	// 最终答案已入历史：此后（记忆提取等收尾期间）到达的取消信号不改判回合状态。
	st.finalized = true
	a.maybeExtractMemories(ctx, st, beforeCompress)
	a.setSysCtx()
	slog.Info("turn: end", "toolCalls", a.countToolMessages())
	return roundFinish
}

func (a *Agent) countToolMessages() int {
	n := 0
	for _, m := range a.msgsSnapshot() {
		if m.OfTool != nil {
			n++
		}
	}
	return n
}
