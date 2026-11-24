package backend

// TurnEngine 把「回合串行」收敛为唯一入口。
// 原生 UI 通过 Submit 驱动 agent，是应用的唯一运行模式。
//
// 语义：
//   - 同一时刻至多一个回合（mu 串行）
//   - 全部阶段经 agent.AgentEvent 事件通道对外可见

import (
	"context"
	"desktop-agent/backend/textutil"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// TurnEngine 是 agent 回合的统一调度器。
type TurnEngine struct {
	sys *System
	mu  sync.Mutex // 回合串行锁

	cancelMu sync.Mutex
	cancel   context.CancelFunc // 当前回合的取消函数（无回合进行时为 nil）

	// inflight 进行中回合计数：Submit 派发前置位、runLocked 返回时
	// 归零。Shutdown 先取消再 Wait 计数归零（带超时兜底），保证回合完成
	// 落盘与事件收尾后才停 cron、关 MCP，不硬杀正在执行的工具。
	inflight sync.WaitGroup

	// shuttingDown 在 Cancel/Wait 之前置位，与 tryLockOpen 的检查配合，
	// 消除「检查通过 → Add(1)」与 Shutdown 之间的派发窗口。
	shuttingDown atomic.Bool

	// runTurn 执行一个回合，默认调 Agent.Run；测试可替换为桩，
	// 以便在不启动 LLM 的情况下验证 Submit 的前置行为。
	runTurn func(ctx context.Context, input string)
}

// NewTurnEngine 创建绑定到 sys 的回合引擎。
func NewTurnEngine(sys *System) *TurnEngine {
	return &TurnEngine{
		sys: sys,
		runTurn: func(ctx context.Context, input string) {
			sys.Agent.Run(ctx, input)
		},
	}
}

// setCancel 记录/清除当前回合的取消函数。
func (e *TurnEngine) setCancel(c context.CancelFunc) {
	e.cancelMu.Lock()
	e.cancel = c
	e.cancelMu.Unlock()
}

// Cancel 请求中断当前进行中的回合（幂等；无回合时为空操作）。
// 取消在当前 LLM 调用或退避等待处生效；工具执行本身不可中断，
// 会等当前工具返回后在下一检查点结束回合。
func (e *TurnEngine) Cancel() {
	e.cancelMu.Lock()
	c := e.cancel
	e.cancelMu.Unlock()
	if c != nil {
		slog.Info("cancel requested")
		c()
	}
}

// Submit 尝试提交一次用户输入并异步执行回合；上一回合进行中返回 false。
func (e *TurnEngine) Submit(input string) bool {
	if !e.tryLockOpen() {
		return false
	}
	// todo 按回合：用户主动发起的新回合从空清单开始，上一回合完成的
	// 计划不再留在侧栏。cron 子代理持有独立 store，也不受影响。
	e.sys.Todos.Set(nil)
	slog.Info("turn submitted", "prompt", textutil.TruncateStr(input, 200))
	e.dispatchLocked(input)
	return true
}

// tryLockOpen 抢回合锁并通过 Shutdown 检查（Submit 入口）。
// 已有回合进行中或 Shutdown 后返回 false（不持锁）。
func (e *TurnEngine) tryLockOpen() bool {
	if !e.mu.TryLock() {
		return false
	}
	// Shutdown 后拒绝新回合：否则 Wait 已返回、清理已完成，
	// 新回合还会在已取消的 ctx 上空跑。标志与 inflight.Add 同在 e.mu 临界区，
	// 不存在「检查通过后 Shutdown 抢先 Wait」的窗口。
	if e.shuttingDown.Load() || e.sys.Ctx.Err() != nil {
		e.mu.Unlock()
		return false
	}
	return true
}

// BeginShutdown 由 System.Shutdown 在 cancel/Wait 之前调用。
// 置位后所有新的 Submit 都会被 tryLockOpen 拒绝。
func (e *TurnEngine) BeginShutdown() { e.shuttingDown.Store(true) }

// dispatchLocked 派发一次异步回合（调用方已持有 mu）。
func (e *TurnEngine) dispatchLocked(input string) {
	ctx, cancel := context.WithCancel(e.sys.Ctx)
	e.setCancel(cancel)
	// 计数在派发前置位：否则 Shutdown 的 Wait 可能赶在 goroutine 首行
	// Add 之前返回，回合在清理后「复活」
	e.inflight.Add(1)
	go e.runLocked(ctx, cancel, input)
}

// Wait 等待进行中的回合结束（带超时兜底）。
// Shutdown 取消 sys.Ctx 后调用：回合在 LLM 调用/退避等待的检查点退出，
// Wait 归零即代表 Agent.Run 已完成落盘与事件收尾。
func (e *TurnEngine) Wait(timeout time.Duration) {
	done := make(chan struct{})
	go func() {
		e.inflight.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(timeout):
		slog.Warn("engine: timed out waiting for in-flight turn", "timeout", timeout)
	}
}

// runLocked 执行一个回合；调用方必须已持有 mu。
func (e *TurnEngine) runLocked(ctx context.Context, cancel context.CancelFunc, input string) {
	defer e.inflight.Done()
	defer e.mu.Unlock()
	defer e.setCancel(nil)
	// cancel 幂等：Cancel() 主动取消不受影响；正常结束也释放 WithCancel
	// 节点，否则每次回合泄漏一个 cancelCtx 直到进程退出
	defer cancel()
	defer slog.Info("turn finished")
	// 「本回合总是允许」的权限决策不跨回合：每个回合开始时清空会话级记忆
	e.sys.Hooks.ClearSessionPermissions()
	e.runTurn(ctx, input)
}
