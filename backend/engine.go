package backend

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"desktop-agent/backend/agent"
	logkit "desktop-agent/backend/logger"
	"desktop-agent/backend/plan"
	"desktop-agent/backend/safego"
	"desktop-agent/backend/textutil"
)

// TurnAgent 是回合引擎驱动的代理端口（主对话 Agent 或测试桩）。
// 附件能力在接口中显式声明，任何实现都必须处理 atts，不允许静默丢附件。
type TurnAgent interface {
	RunWithAttachments(ctx context.Context, input string, atts []agent.Attachment)
	Steer(input string) error
	OpenSteering()
}

// TodoResetter 是回合开始前需要清空的计划存储端口。
type TodoResetter interface {
	Set(todos []plan.Todo)
}

// TurnDeps 是 TurnEngine 的全部依赖：引擎只认识自己用到的端口，
// 不反向持有组装根 System，可脱离完整后端独立测试。
type TurnDeps struct {
	Ctx     context.Context                                                  // 进程根 ctx（取消即中止回合）
	Agent   TurnAgent                                                        // 执行回合与接收引导消息的代理（nil = 无代理，仅关闭语义）
	Todos   TodoResetter                                                     // 用户回合从空计划开始（nil = 不经引擎清空）
	RunTurn func(ctx context.Context, input string, atts []agent.Attachment) // 可选：替代 Agent.RunWithAttachments（测试桩）
	Log     *slog.Logger                                                     // 可选：nil 时用 slog.Default()
}

// TurnEngine 是 agent 回合的统一调度器。
type TurnEngine struct {
	ctx    context.Context
	agent  TurnAgent
	todos  TodoResetter
	logger *slog.Logger
	mu     sync.Mutex // 回合串行锁

	cancel atomic.Pointer[context.CancelFunc] // 当前回合的取消函数（无回合进行时为 nil）

	// inflight 进行中回合计数：Submit 派发前置位、runLocked 返回时
	// 归零。Shutdown 先取消再 Wait 计数归零（带超时兜底），保证回合完成
	// 落盘与事件收尾后才停 cron、关 MCP，不硬杀正在执行的工具。
	inflight sync.WaitGroup

	// gate 保护 shuttingDown 与 inflight.Add 的同一临界区：
	// BeginShutdown 关门后 dispatchLocked 不再 Add，Wait 不会漏掉
	// 「已通过检查但尚未 Add」的回合。
	gate         sync.Mutex
	shuttingDown bool

	// runTurn 执行一个回合（含可选图片附件），默认调 Agent.RunWithAttachments；
	// 测试可经 TurnDeps.RunTurn 注入桩。唯一执行函数，不做能力探测降级。
	runTurn func(ctx context.Context, input string, atts []agent.Attachment)
}

// NewTurnEngine 按显式依赖创建回合引擎。
func NewTurnEngine(deps TurnDeps) *TurnEngine {
	ctx := deps.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	log := logkit.Or(deps.Log)
	runTurn := deps.RunTurn
	if runTurn == nil && deps.Agent != nil {
		runTurn = deps.Agent.RunWithAttachments
	}
	return &TurnEngine{
		ctx:     ctx,
		agent:   deps.Agent,
		todos:   deps.Todos,
		logger:  log,
		runTurn: runTurn,
	}
}

// setCancel 记录/清除当前回合的取消函数。
func (e *TurnEngine) setCancel(c context.CancelFunc) {
	if c == nil {
		e.cancel.Store(nil)
		return
	}
	e.cancel.Store(&c)
}

// Cancel 请求中断当前进行中的回合（幂等；无回合时为空操作）。
// 取消在当前 LLM 调用或退避等待处生效；工具执行本身不可中断，
// 会等当前工具返回后在下一检查点结束回合。
func (e *TurnEngine) Cancel() {
	if c := e.cancel.Load(); c != nil {
		e.logger.Info("cancel requested")
		(*c)()
	}
}

// Submit 尝试提交一次用户输入并异步执行回合；上一回合进行中返回 false。
func (e *TurnEngine) Submit(input string) bool {
	return e.SubmitWithAttachments(input, nil)
}

// SubmitWithAttachments 提交带图片附件的回合（atts 为 nil 时即纯文本回合）。
func (e *TurnEngine) SubmitWithAttachments(input string, atts []agent.Attachment) bool {
	if !e.tryLockOpen() {
		return false
	}
	if !e.dispatchLocked(input, atts) {
		e.mu.Unlock()
		return false
	}
	return true
}

// Steer 向当前运行中的回合插入一条引导消息（steering）。
// 无进行中回合、已进入关闭流程或输入被 hook 拦截时返回原因。
func (e *TurnEngine) Steer(input string) error {
	if e == nil || e.agent == nil {
		return errors.New("当前没有进行中的回合")
	}
	e.gate.Lock()
	shuttingDown := e.shuttingDown
	e.gate.Unlock()
	if shuttingDown {
		return errors.New("应用正在关闭，无法插入消息")
	}
	return e.agent.Steer(input)
}

// tryLockOpen 抢回合锁并通过 Shutdown 检查（Submit 入口）。
// 已有回合进行中或 Shutdown 后返回 false（不持锁）。
func (e *TurnEngine) tryLockOpen() bool {
	if !e.mu.TryLock() {
		return false
	}
	// Shutdown 后拒绝新回合：否则 Wait 已返回、清理已完成，
	// 新回合还会在已取消的 ctx 上空跑。
	e.gate.Lock()
	shuttingDown := e.shuttingDown
	e.gate.Unlock()
	if shuttingDown || e.ctx.Err() != nil {
		e.mu.Unlock()
		return false
	}
	return true
}

// BeginShutdown 由 System.Shutdown 在 cancel/Wait 之前调用。
// 与 dispatchLocked 的 Add 共用 gate：关门之后不会再新增在飞回合。
func (e *TurnEngine) BeginShutdown() {
	e.gate.Lock()
	e.shuttingDown = true
	e.gate.Unlock()
}

// dispatchLocked 派发一次异步回合（调用方已持有 mu）。
// 返回 false 表示 Shutdown 已关门，未派发；此时 mu 仍由调用方持有并负责释放。
func (e *TurnEngine) dispatchLocked(input string, atts []agent.Attachment) bool {
	return e.dispatchWithHookLocked(input, atts, nil) == nil
}

// SubmitWithEdit 在独占回合锁内原子完成「前置变更（如截断会话到指定回合）+ 派发新回合」：
// 前置失败不派发、解锁返回错误；派发关门失败也不单独执行截断，杜绝「历史已删但消息没发出」的窗口。
func (e *TurnEngine) SubmitWithEdit(input string, atts []agent.Attachment, hook func() error) error {
	if !e.tryLockOpen() {
		return fmt.Errorf("应用正在关闭或上一回合尚未结束")
	}
	if err := e.dispatchWithHookLocked(input, atts, hook); err != nil {
		e.mu.Unlock()
		return err
	}
	return nil
}

// dispatchWithHookLocked 调用方已持有 e.mu；hook 与 inflight.Add 同在 gate 临界区内执行，
// 使 BeginShutdown 要么在 hook 之前关门（零副作用），要么在 Add 之后看到在飞计数并等待回合收尾。
func (e *TurnEngine) dispatchWithHookLocked(input string, atts []agent.Attachment, hook func() error) error {
	e.gate.Lock()
	if e.shuttingDown || e.ctx.Err() != nil {
		e.gate.Unlock()
		return fmt.Errorf("应用正在关闭，无法提交")
	}
	if hook != nil {
		if err := hook(); err != nil {
			e.gate.Unlock()
			return err
		}
	}
	// 计数在派发前置位：否则 Shutdown 的 Wait 可能赶在 goroutine 首行
	// Add 之前返回，回合在清理后「复活」。
	e.inflight.Add(1)
	e.gate.Unlock()

	// todo 按回合：用户主动发起的新回合从空清单开始，上一回合完成的
	// 计划不保留在侧栏。cron 子代理持有独立 store，也不受影响。
	// 仅在确认派发成功后清空与记日志，避免关门失败时误清用户计划、谎报提交。
	if e.todos != nil {
		e.todos.Set(nil)
	}
	e.logger.Info("turn submitted", "prompt", textutil.TruncateStr(input, 200))
	// 回合派发即打开引导接收窗口：Submit 返回后紧接着的 Steer（用户极快
	// 追加输入）在 Agent.Run 尚未被调度时也能入队，不丢消息。
	if e.agent != nil {
		e.agent.OpenSteering()
	}

	ctx, cancel := context.WithCancel(e.ctx)
	e.setCancel(cancel)
	safego.Go("engine.turn", func() {
		defer e.inflight.Done()
		defer e.mu.Unlock()
		defer e.setCancel(nil)
		// cancel 幂等：Cancel() 主动取消不受影响；正常结束也释放 WithCancel 节点。
		defer cancel()
		defer e.logger.Info("turn finished")
		if e.runTurn != nil {
			e.runTurn(ctx, input, atts)
		}
	})
	return nil
}

// TryLockIdle 尝试在无回合进行时独占回合锁，返回释放函数；忙或已进入关闭返回 false。
// 切换工作区期间持锁，确保切换与刷新上下文不被并发 Submit 插入，且随后派发的回合
// 一定读到刷新后的工作区与系统提示。
func (e *TurnEngine) TryLockIdle() (func(), bool) {
	if !e.mu.TryLock() {
		return nil, false
	}
	e.gate.Lock()
	shuttingDown := e.shuttingDown
	e.gate.Unlock()
	if shuttingDown || e.ctx.Err() != nil {
		e.mu.Unlock()
		return nil, false
	}
	return e.mu.Unlock, true
}

// Wait 等待进行中的回合结束（带超时兜底）。
// Shutdown 取消 sys.ctx 后调用：回合在 LLM 调用/退避等待的检查点退出，
// Wait 归零即代表 Agent.Run 已完成落盘与事件收尾。
func (e *TurnEngine) Wait(timeout time.Duration) {
	done := make(chan struct{})
	safego.Go("engine.wait", func() {
		e.inflight.Wait()
		close(done)
	})
	select {
	case <-done:
	case <-time.After(timeout):
		e.logger.Warn("engine: timed out waiting for in-flight turn", "timeout", timeout)
	}
}
