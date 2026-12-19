package agent

import (
	"context"
	"errors"
	"strings"

	"github.com/openai/openai-go/v3"
)

// Steer 向正在执行的回合插入一条用户引导消息（steering）。
// 成功后消息先入队，回合在下一个安全检查点（当前工具结果落史之后、
// 下一次 LLM 请求之前，或模型准备收尾时）把它作为新的 user message
// 注入当前回合，不结束当前回合。无进行中回合、回合正在收尾、输入为空
// 或被输入 hook 拦截时返回原因。
func (a *Agent) Steer(input string) error {
	text := strings.TrimSpace(input)
	if text == "" {
		return errors.New("消息不能为空")
	}
	a.steerMu.Lock()
	open := a.steerOpen
	a.steerMu.Unlock()
	if !open {
		if a.turnActive.Load() {
			return errors.New("当前回合正在收尾，请稍后再发送")
		}
		return errors.New("当前没有进行中的回合")
	}
	if ctx := a.turnCtxSnapshot(); ctx != nil && ctx.Err() != nil {
		return errors.New("当前回合正在停止")
	}
	if a.hooks != nil {
		if reason := a.hooks.TriggerUserPromptSubmit(text); reason != "" {
			return errors.New(reason)
		}
	}
	a.steerMu.Lock()
	defer a.steerMu.Unlock()
	if !a.steerOpen {
		return errors.New("当前回合正在收尾，请稍后再发送")
	}
	a.steerQueue = append(a.steerQueue, text)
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
func (a *Agent) closeSteering() []string {
	a.steerMu.Lock()
	defer a.steerMu.Unlock()
	a.steerOpen = false
	pending := append([]string(nil), a.steerQueue...)
	a.steerQueue = nil
	return pending
}

// closeSteeringAndRecord 结束本回合引导接收；错误/取消收尾时把已接受但
// 未注入的引导消息记入回合摘要，保证 UI 展示与重启恢复一致。
func (a *Agent) closeSteeringAndRecord(st *turnState) {
	if pending := a.closeSteering(); len(pending) > 0 {
		st.steers = append(st.steers, pending...)
	}
}

// drainSteering 取走已排队的引导消息（不关闭接收窗口）。
func (a *Agent) drainSteering() []string {
	a.steerMu.Lock()
	defer a.steerMu.Unlock()
	if len(a.steerQueue) == 0 {
		return nil
	}
	pending := append([]string(nil), a.steerQueue...)
	a.steerQueue = nil
	return pending
}

// takeSteeringOrFinalize 单次加锁完成「取走引导」或「关闭接收」：
// 有排队消息时返回 pending 且保持接收；无消息时原子关闭接收并返回 done=true，
// 避免最终回复收尾瞬间刚被接受的引导消息落入空档。
func (a *Agent) takeSteeringOrFinalize() (pending []string, done bool) {
	a.steerMu.Lock()
	defer a.steerMu.Unlock()
	if len(a.steerQueue) > 0 {
		pending = append([]string(nil), a.steerQueue...)
		a.steerQueue = nil
		return pending, false
	}
	a.steerOpen = false
	return nil, true
}

// applySteering 把一批引导消息并入对话历史并记录到回合摘要。
// 同批多条合并为一条 user message，避免向部分兼容端点发送连续两条 user 消息。
func (a *Agent) applySteering(st *turnState, texts []string) {
	if len(texts) == 0 {
		return
	}
	a.msgsAppend(openai.UserMessage(strings.Join(texts, "\n\n")))
	st.steers = append(st.steers, texts...)
}
