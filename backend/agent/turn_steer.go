package agent

import (
	"context"
	"errors"
	"strings"

	"desktop-agent/backend/errcode"

	"github.com/openai/openai-go/v3"
)

// steerMessage 是一条已接受的引导消息及其 UserPromptSubmit hook 附加上下文。
// text 发给模型（可为展开后的提示词），display 为用户原始输入（落档引导记录）。
type steerMessage struct {
	text     string
	display  string
	contexts []string
}

// steerTexts 提取一批引导消息的正文（按队列顺序）。
func steerTexts(items []steerMessage) []string {
	texts := make([]string, len(items))
	for i, it := range items {
		texts[i] = it.text
	}
	return texts
}

// steerDisplays 提取一批引导消息的展示文本（按队列顺序）。
func steerDisplays(items []steerMessage) []string {
	texts := make([]string, len(items))
	for i, it := range items {
		texts[i] = it.display
	}
	return texts
}

// Steer 向正在执行的回合插入一条用户引导消息（steering）。
// 成功后消息先入队，回合在下一个安全检查点（当前工具结果落史之后、
// 下一次 LLM 请求之前，或模型准备收尾时）把它作为新的 user message
// 注入当前回合，不结束当前回合。无进行中回合、回合正在收尾、输入为空
// 或被输入 hook 拦截时返回原因。
func (a *Agent) Steer(input string) error {
	return a.SteerDisplay(input, input)
}

// SteerDisplay 插入引导消息：input 发给模型，display 作为用户原始输入落档引导记录。
func (a *Agent) SteerDisplay(input, display string) error {
	text := strings.TrimSpace(input)
	if text == "" {
		return errcode.New(errcode.ErrMessageCannotBeEmpty)
	}
	shown := strings.TrimSpace(display)
	if shown == "" {
		shown = text
	}
	a.steerMu.Lock()
	open := a.steerOpen
	a.steerMu.Unlock()
	if !open {
		if a.turnActive.Load() {
			return errcode.New(errcode.ErrTheCurrentTurnIsWrappingUpPleaseSendAgainLater)
		}
		return errcode.New(errcode.ErrThereIsNoTurnInProgress)
	}
	if ctx := a.turnCtxSnapshot(); ctx != nil && ctx.Err() != nil {
		return errcode.New(errcode.ErrTheCurrentTurnIsStopping)
	}
	var contexts []string
	if a.hooks != nil {
		res := a.hooks.TriggerUserPromptSubmit(text)
		if res.BlockReason != "" {
			return errors.New(res.BlockReason)
		}
		contexts = res.AdditionalContext
	}
	a.steerMu.Lock()
	defer a.steerMu.Unlock()
	if !a.steerOpen {
		return errcode.New(errcode.ErrTheCurrentTurnIsWrappingUpPleaseSendAgainLater)
	}
	a.steerQueue = append(a.steerQueue, steerMessage{text: text, display: shown, contexts: contexts})
	return nil
}

// turnCtxSnapshot 返回当前回合 ctx 的快照（跨 goroutine 读取用）。
func (a *Agent) turnCtxSnapshot() context.Context {
	a.turnCtxMu.RLock()
	defer a.turnCtxMu.RUnlock()
	return a.turnCtx
}

// OpenSteering 在回合起点打开引导接收窗口（幂等，保留已排队消息）。
// 引擎派发时即调用，覆盖 Submit 返回到 Run 真正进入之间的极短窗口；
// 上一回合收尾的 closeSteering 已清空队列，不会串回合。
func (a *Agent) OpenSteering() {
	a.steerMu.Lock()
	a.steerOpen = true
	a.steerMu.Unlock()
}

// closeSteering 关闭引导接收窗口并返回尚未消费的引导消息。
// 幂等：正常收尾已在 finalize 时关闭，此时返回 nil。
func (a *Agent) closeSteering() []steerMessage {
	a.steerMu.Lock()
	defer a.steerMu.Unlock()
	a.steerOpen = false
	return a.takeSteeringLocked()
}

// TakePendingSteers 从待注入队列中摘出指定展示文本的插话，返回对应的模型输入
// 与实际摘出的展示文本。已注入或不在队列中的文本会被忽略，供“立即发送排队消息”使用。
func (a *Agent) TakePendingSteers(displays []string) (inputs, taken []string) {
	a.steerMu.Lock()
	defer a.steerMu.Unlock()
	for _, want := range displays {
		if want == "" {
			continue
		}
		for i, m := range a.steerQueue {
			if m.display != want {
				continue
			}
			inputs = append(inputs, m.text)
			taken = append(taken, m.display)
			a.steerQueue = append(a.steerQueue[:i], a.steerQueue[i+1:]...)
			break
		}
	}
	return inputs, taken
}

// recordSteerInputs 按生效顺序把补充的用户输入写入回合时间线，并通知前端
// 在当前位置追加独立用户气泡（前端据此替换排队中的灰态条目）。
func (a *Agent) recordSteerInputs(st *turnState, displays []string) {
	for _, d := range displays {
		if d == "" {
			continue
		}
		st.appendUser(d)
		a.Emit(AgentEvent{Kind: EventTurnInput, Text: d})
	}
}

// closeSteeringAndRecord 结束本回合引导接收；错误/取消收尾时把已接受但
// 未注入的引导消息写入时间线末尾，保证 UI 展示与重启恢复一致。
func (a *Agent) closeSteeringAndRecord(st *turnState) {
	if pending := a.closeSteering(); len(pending) > 0 {
		a.recordSteerInputs(st, steerDisplays(pending))
	}
}

// drainSteering 取走已排队的引导消息（不关闭接收窗口）。
func (a *Agent) drainSteering() []steerMessage {
	a.steerMu.Lock()
	defer a.steerMu.Unlock()
	return a.takeSteeringLocked()
}

// takeSteeringLocked 取走并清空队列（调用方须持 steerMu）。
func (a *Agent) takeSteeringLocked() []steerMessage {
	if len(a.steerQueue) == 0 {
		return nil
	}
	pending := append([]steerMessage(nil), a.steerQueue...)
	a.steerQueue = nil
	return pending
}

// takeSteeringOrFinalize 单次加锁完成「取走引导」或「关闭接收」：
// 有排队消息时返回 pending 且保持接收；无消息时原子关闭接收并返回 done=true，
// 避免最终回复收尾瞬间刚被接受的引导消息落入空档。
func (a *Agent) takeSteeringOrFinalize() (pending []steerMessage, done bool) {
	a.steerMu.Lock()
	defer a.steerMu.Unlock()
	if len(a.steerQueue) > 0 {
		return a.takeSteeringLocked(), false
	}
	a.steerOpen = false
	return nil, true
}

// wrapSteerPrompt 给发给模型的插话加引导说明：这是运行中补充而不是新问题，
// 要求模型保留并基于已输出/执行的内容继续当前任务。落盘与展示仍保存用户原文。
func wrapSteerPrompt(text string) string {
	return "用户在任务执行过程中插话。这是对当前任务的补充、修正或追问，不是新的独立问题。\n" +
		"请保留并基于你已经输出和执行的内容，把下面的插话融入当前任务后继续完成，不要从头重复已完成的部分。\n\n" +
		"<用户插话>\n" + text + "\n</用户插话>"
}

// applySteering 把一批引导消息并入对话历史并记录到回合时间线：
// 同批多条合并为一条 user message（避免向部分兼容端点发送连续两条 user 消息），
// 各自的 hook 附加上下文并入本回合的附加上下文槽；展示文本按条写入时间线。
func (a *Agent) applySteering(st *turnState, items []steerMessage) {
	if len(items) == 0 {
		return
	}
	for _, it := range items {
		st.additionalContext = append(st.additionalContext, it.contexts...)
	}
	texts := steerTexts(items)
	a.msgsAppend(openai.UserMessage(wrapSteerPrompt(strings.Join(texts, "\n\n"))))
	a.recordSteerInputs(st, steerDisplays(items))
}
