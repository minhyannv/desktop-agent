package agent

import (
	"context"

	"github.com/openai/openai-go/v3"

	"desktop-agent/backend/errcode"
	"desktop-agent/backend/session"
	"desktop-agent/backend/textutil"
)

// maxStopHookNags 是 Stop hook 要求继续时最多重启请求的次数，避免脚本异常导致死循环。
const maxStopHookNags = 3

// turnInputs 是回合起点算一次、整个回合固定不变的请求上下文。
// 压缩流水线可能移动历史，所以记忆注入位置每轮动态定位，不存索引。
type turnInputs struct {
	system      string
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
// defer 按注册逆序执行：resetTurnCtx → closeSteeringAndRecord → finishTurn → EventTurnEnd → turnActive=false
// → 释放工作区持有（若已进入 prepareTurn，resetTurnCtx 最先注册最晚执行，保证清理时 ctx 仍可用）。
// 关键契约：finishTurn 必须先于 EventTurnEnd，前端收到「回合结束」即可发起下一回合，此时会话须已落盘、悬挂 tool_use 已清理。
// 模型与客户端在回合起点绑定为快照，中途切换模型只影响下一回合，不产生错配请求。
func (a *Agent) Run(ctx context.Context, userInput string) {
	a.RunWithAttachments(ctx, userInput, nil)
}

// RunWithAttachments 执行一个带图片附件的回合：atts 为已读取的图片附件
// （data URL，可选带原始路径 Path）。发给模型的文本带 [附件: 文件名] 标记；
// 落档 TurnSummary.Items 只存用户原始输入，附件路径存 TurnSummary.Attachments。
func (a *Agent) RunWithAttachments(ctx context.Context, userInput string, atts []Attachment) {
	a.RunWithDisplay(ctx, userInput, userInput, atts)
}

// RunWithDisplay 执行一个回合：input 是发给模型的文本（可含已展开的提示词），
// displayPrompt 是用户原始输入，用于事件展示与 TurnSummary.Items 起始条目落盘。
func (a *Agent) RunWithDisplay(ctx context.Context, userInput, displayPrompt string, atts []Attachment) {
	if displayPrompt == "" {
		displayPrompt = userInput
	}
	// 在任何资源持有/入史之前原子抢占回合权：若已有回合运行或会话切换进行中则直接拒绝，
	// 保证「检查占用 + 置位」与会话切换的「检查空闲 + 占位」互斥（无 TOCTOU 窗口）。
	if !a.tryBeginTurn() {
		a.logger().Warn("turn: rejected run while another turn or session switch is active")
		return
	}
	defer a.endTurn()
	// 回合期间共享持有会话工作区 Provider，隔离任务运行时不会切回主目录。
	if a.workspace != nil {
		_, release := a.workspace.Hold()
		defer release()
	}

	// 回合级状态（工具步骤、系统提示行、思考与引导）随 turnState 新建，
	// 回合结束即整体丢弃；需要跨重启还原的部分在 saveSession 时落入回合摘要。
	st := &turnState{status: turnDone, attachments: attachmentPaths(atts),
		timeline: []session.TurnItem{{Kind: session.TurnItemKindUser, Text: displayPrompt}}}
	a.roundsSinceTodo.Store(0)

	a.Emit(AgentEvent{Kind: EventTurnStart, Text: displayPrompt})
	defer a.Emit(AgentEvent{Kind: EventTurnEnd})
	defer a.finishTurn(ctx, st, userInput)
	// 引导接收窗口在回合起点打开；defer 注册在 finishTurn 之后，
	// 因此会先于 finishTurn / EventTurnEnd 关闭，绝不接收收尾后的消息。
	a.OpenSteering()
	defer a.closeSteeringAndRecord(st)

	if a.blockedPrompt(st, userInput) {
		return
	}
	if !a.prepareTurn(ctx, st, userInput, atts) {
		return
	}
	defer a.resetTurnCtx()

	// 回合起点刷新系统提示上下文，再现场组装系统提示：
	// 同一回合内保持不变，不破坏回合内提示词缓存。
	a.setSysCtx()
	in := turnInputs{system: a.systemPrompt()}
	in.toolDefs, in.mcpHandlers = a.assembleToolPool()
	// 固定开销（system prompt + 工具定义）随本回合输入一并定格，供 ContextUsage 与压缩阈值共用。
	a.setFixedContextOverhead(in.system, in.toolDefs)

	a.runTurnLoop(ctx, st, in)
}

// blockedPrompt 在提交阶段拦截输入（敏感词等）：不发给模型，只回一条错误事件。
func (a *Agent) blockedPrompt(st *turnState, userInput string) bool {
	if a.hooks == nil {
		return false
	}
	res := a.hooks.TriggerUserPromptSubmit(userInput)
	if res.BlockReason == "" {
		st.additionalContext = append(st.additionalContext, res.AdditionalContext...)
		return false
	}
	reason := res.BlockReason
	a.logger().Warn("turn: prompt blocked", "reason", reason)
	st.status = turnBlocked
	st.errText = reason
	a.Emit(AgentEvent{Kind: EventError, Text: reason})
	return true
}

// prepareTurn 完成回合起点的三件绑定：输入入史、模型快照、恢复态复位。
// 返回 false 表示回合未真正开始（未配置模型），此时不注册清理用的 defer。
func (a *Agent) prepareTurn(ctx context.Context, st *turnState, userInput string, atts []Attachment) bool {
	llm := a.currentLLMInfo()
	// 空地址会让客户端静默打到 api.openai.com 默认端点，白等连接超时才报英文网络错误。
	if llm.Model == "" {
		a.msgsAppend(openai.UserMessage(userInput))
		a.persistTurnInput()
		a.logger().Warn("turn: no model configured")
		a.failTurn(st, "尚未配置模型，请到设置中添加")
		return false
	}
	if len(atts) > 0 && !llm.Active.Vision {
		a.logger().Warn("turn: model does not support images", "model", llm.Model)
		a.failTurn(st, errcode.New(errcode.ErrModelDoesNotSupportImages).Error())
		return false
	}
	userMsg, _, err := buildUserMessage(userInput, atts, llm.Active.Vision)
	if err != nil {
		a.failTurn(st, err.Error())
		return false
	}
	a.msgsAppend(userMsg)
	// 入史后立即落盘，此后崩溃也能恢复用户输入。
	a.persistTurnInput()
	st.model = llm.Model
	st.modelConfig = llm.Active
	st.client = NewModelClient(llm.Active)

	// 升级/续写/应急裁剪均为回合内手段，不跨回合泄漏。
	a.recoveryState.ResetTurnScopes()
	a.setTurnCtx(ctx)
	return true
}

// finishTurn 是回合收尾 defer：配对未结束的工具卡、清理悬挂 tool_use、
// 按最终状态决定是否落盘。中断可能落在 assistant(tool_use) 与 results 之间，
// 不清理会让下一回合被 API 拒绝。
func (a *Agent) finishTurn(ctx context.Context, st *turnState, userInput string) {
	a.endTool(st, toolEndCancelled, "回合中断，工具未执行完")
	if st.cancellationReclassifies(ctx.Err()) {
		st.status = turnCancelled // 仅默认的 done 态改判；error / max_tokens / blocked 等终态保留
	}
	if st.status == turnCancelled && !st.cancelReported {
		// 取消可能发生在并行工具批次等没有检查点的路径：收尾前统一补发显式取消事件，
		// 前端只认同一种取消信号，不依赖错误文本猜测。
		a.cancelled(st, ctx)
	}
	a.msgsReplace(trimDanglingToolUse(a.msgsSnapshot()))
	// 非正常完成（失败/取消）时，已定稿但未成为 Final 的助手正文也不能丢。
	if !st.finalized {
		st.flushAssistant()
	}
	if st.shouldPersist() {
		a.saveSession(st, userInput)
	}
	a.recordLastTurn(st) // 结局快照与是否落档无关：blocked 也要能被 cron 读到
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

	requestMessages := a.compressPipeline(st, a.msgsSnapshot())

	resp, err := a.callLLM(ctx, st, in.system,
		buildRequestMessagesWithContext(requestMessages, a.requestHookContexts(st)...), in.toolDefs)
	if err != nil {
		if a.handleLLMError(ctx, st, err) {
			return roundFinish
		}
		return roundRetry
	}
	st.reactiveRetries = 0

	// 200 + 空 choices / 空内容且无 tool_calls 都是异常响应：直接按失败收尾，
	// 否则 empty assistant 不入史，收尾的 LastAssistantText 会倒扫到上一轮
	// 助手消息误当成本回合最终答复。
	if len(resp.Choices) == 0 {
		a.failTurn(st, "LLM 返回空 choices（异常响应）")
		return roundFinish
	}
	msg := resp.Choices[0].Message
	if resp.Choices[0].FinishReason == "length" {
		if a.handleLengthFinish(st, &msg) {
			return roundFinish
		}
		return roundRetry
	}

	if msg.Content == "" && len(msg.ToolCalls) == 0 {
		a.failTurn(st, "LLM 返回空响应")
		return roundFinish
	}
	a.msgsAppend(assistantMessageParam(msg))

	if len(msg.ToolCalls) == 0 {
		return a.finishWithoutToolCalls(ctx, st, msg.Content)
	}

	a.roundsSinceTodo.Add(1)
	results, interrupted := a.dispatchToolCalls(ctx, st, msg, in.mcpHandlers)
	// 已执行的结果必须连同未执行调用的取消占位结果一并入史：
	// 既保证 assistant(tool_calls) ↔ tool 严格配对，又保留本轮已发生的真实副作用供后续上下文参考。
	a.msgsAppend(results...)
	if interrupted {
		return roundFinish
	}
	// 安全注入点：工具结果已全部落史，下一次 LLM 请求前并入运行中引导消息。
	a.applySteering(st, a.drainSteering())
	return roundRetry
}

// finishWithoutToolCalls 处理模型给出最终文本的路径：todo 未收尾时先提醒继续，
// 否则标记回合实质完成。系统提示上下文在回合起点已刷新（下一回合开始时还会再刷），
// 此处不再重复派生。
func (a *Agent) finishWithoutToolCalls(ctx context.Context, st *turnState, lastAssistantMessage string) roundOutcome {
	if reminder := unfinishedTodoReminder(a, st); reminder != "" {
		st.todoFinishNags++
		a.msgsAppend(openai.UserMessage(reminder))
		st.appendNotice("待办未完成，已提醒继续")
		return roundRetry
	}
	// Stop hook（主流产品同名机制）：模型给出最终答案后仍可反馈要求继续；
	// 限制次数避免脚本异常导致回合无法结束。
	if a.hooks != nil && ctx.Err() == nil {
		if reason := a.hooks.TriggerStop(ctx, lastAssistantMessage, st.stopHookNags > 0); reason != "" {
			if st.stopHookNags >= maxStopHookNags {
				a.logger().Warn("turn: stop hook feedback limit reached",
					"reason", textutil.TruncateStr(reason, 200))
			} else {
				st.stopHookNags++
				a.msgsAppend(openai.UserMessage("Stop hook feedback: " + reason))
				st.appendNotice("Stop hook 要求继续本轮")
				return roundRetry
			}
		}
	}
	// 结束前原子检查运行中引导：有则注入并继续同一回合；没有则同时关闭
	// 接收窗口，避免模型准备收尾时刚接受的消息被吞掉。
	if pending, done := a.takeSteeringOrFinalize(); !done {
		a.applySteering(st, pending)
		return roundRetry
	}
	// 最终答案已入历史：此后到达的取消信号不改判回合状态。
	st.finalized = true
	a.logger().Info("turn: end", "toolCalls", a.countToolMessages())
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
