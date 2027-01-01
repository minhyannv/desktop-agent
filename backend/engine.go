package backend

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/errcode"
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

// displayTurnAgent / displaySteerAgent 是可选的原始展示输入端口：
// 发给模型的输入与用户原始输入（落盘展示用）不同时由引擎转交。
type displayTurnAgent interface {
	RunWithDisplay(ctx context.Context, input, display string, atts []agent.Attachment)
}

type displaySteerAgent interface {
	SteerDisplay(input, display string) error
}

// pendingSteerTaker 支持把尚未注入的排队插话摘出，供“立即发送排队消息”改为下一回合。
type pendingSteerTaker interface {
	TakePendingSteers(displays []string) (inputs, taken []string)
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

	// nextMu 保护 pendingNext 与「回合收尾交接下一回合」的原子性：
	// SendQueuedNow 在当前回合运行时登记下一回合并取消当前回合，
	// 当前回合 goroutine 结束时在释放 mu 前直接派发，避免新提交撞忙。
	nextMu      sync.Mutex
	pendingNext *queuedTurn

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

	// runTurn 执行一个回合（含可选图片附件与原始展示输入），默认调 Agent.RunWithDisplay；
	// 测试可经 TurnDeps.RunTurn 注入桩。
	runTurn func(ctx context.Context, input, display string, atts []agent.Attachment)
}

// NewTurnEngine 按显式依赖创建回合引擎。
func NewTurnEngine(deps TurnDeps) *TurnEngine {
	ctx := deps.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	log := logkit.Or(deps.Log)
	var runTurn func(ctx context.Context, input, display string, atts []agent.Attachment)
	switch {
	case deps.RunTurn != nil:
		stub := deps.RunTurn
		runTurn = func(ctx context.Context, input, _ string, atts []agent.Attachment) {
			stub(ctx, input, atts)
		}
	case deps.Agent != nil:
		if display, ok := deps.Agent.(displayTurnAgent); ok {
			runTurn = display.RunWithDisplay
		} else {
			ag := deps.Agent
			runTurn = func(ctx context.Context, input, _ string, atts []agent.Attachment) {
				ag.RunWithAttachments(ctx, input, atts)
			}
		}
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
// 取消会传播到当前 LLM 调用、退避等待与支持 ContextTool 的长耗时工具，
// 回合在下一检查点收尾结束。
func (e *TurnEngine) Cancel() {
	if c := e.cancel.Load(); c != nil {
		e.logger.Info("cancel requested")
		(*c)()
	}
}

// queuedTurn 是「中断当前回合后立即发送」等待派发的一次回合。
type queuedTurn struct {
	input, display string
	atts           []agent.Attachment
}

// ErrTurnBusy 表示本次提交未获受理：上一回合仍在进行，或应用已进入关闭流程。
// 与附件读取/校验失败的错误一起，供提交接口把真实原因透出到界面。
var ErrTurnBusy = errcode.New(errcode.ErrThePreviousTurnIsStillRunningOrTheAppIsShuttingDownPleaseTryAgainLater)

// Submit 尝试提交一次用户输入并异步执行回合；上一回合进行中返回 false。
func (e *TurnEngine) Submit(input string) bool {
	return e.SubmitWithAttachments(input, nil)
}

// SubmitWithAttachments 提交带图片附件的回合（atts 为 nil 时即纯文本回合）。
func (e *TurnEngine) SubmitWithAttachments(input string, atts []agent.Attachment) bool {
	return e.SubmitTurn(input, input, atts)
}

// SubmitTurn 提交一次回合：input 发给模型，display 是用户原始输入（随回合摘要落盘展示）。
func (e *TurnEngine) SubmitTurn(input, display string, atts []agent.Attachment) bool {
	if !e.tryLockOpen() {
		return false
	}
	if !e.dispatchLocked(input, display, atts) {
		e.mu.Unlock()
		return false
	}
	return true
}

// SendQueuedNow 把当前回合排队中的插话立即作为下一回合发送：先从引导队列摘出
// 尚未注入的消息（已注入的忽略），再中断当前回合并自动交接下一回合。
// 返回实际摘出并用于新回合的展示文本；全部已生效时返回错误且不中断当前回合。
func (e *TurnEngine) SendQueuedNow(displays []string) ([]string, error) {
	if e == nil || len(displays) == 0 {
		return nil, errcode.New(errcode.ErrNoQueuedMessages)
	}
	e.gate.Lock()
	closed := e.shuttingDown || e.ctx.Err() != nil
	e.gate.Unlock()
	if closed {
		return nil, ErrTurnBusy
	}
	taker, ok := e.agent.(pendingSteerTaker)
	if !ok {
		return nil, errcode.New(errcode.ErrTheCurrentAgentDoesNotSupportSendingQueuedMessagesImmediately)
	}
	e.nextMu.Lock()
	defer e.nextMu.Unlock()
	if e.pendingNext != nil {
		return nil, errcode.New(errcode.ErrAQueuedMessageIsAlreadyWaitingToBeSent)
	}
	inputs, taken := taker.TakePendingSteers(displays)
	if len(inputs) == 0 {
		return nil, errcode.New(errcode.ErrTheQueuedMessageHasAlreadyTakenEffectNoNeedToSendNow)
	}
	next := &queuedTurn{
		input:   strings.Join(inputs, "\n\n"),
		display: strings.Join(taken, "\n\n"),
	}
	if e.mu.TryLock() {
		if !e.dispatchLocked(next.input, next.display, next.atts) {
			e.mu.Unlock()
			return nil, ErrTurnBusy
		}
		return taken, nil
	}
	e.pendingNext = next
	// 持 nextMu 取消的一定是仍在运行的旧回合，不会误取消刚派发的新回合。
	e.Cancel()
	return taken, nil
}

// Steer 向当前运行中的回合插入一条引导消息（steering）。
// 无进行中回合、已进入关闭流程或输入被 hook 拦截时返回原因。
func (e *TurnEngine) Steer(input string) error {
	return e.SteerDisplay(input, input)
}

// SteerDisplay 插入引导消息：input 发给模型，display 是用户原始输入（落盘引导记录）。
func (e *TurnEngine) SteerDisplay(input, display string) error {
	if e == nil || e.agent == nil {
		return errcode.New(errcode.ErrThereIsNoTurnInProgress)
	}
	e.gate.Lock()
	shuttingDown := e.shuttingDown
	e.gate.Unlock()
	if shuttingDown {
		return errcode.New(errcode.ErrTheAppIsShuttingDownCannotInsertAMessage)
	}
	if da, ok := e.agent.(displaySteerAgent); ok {
		return da.SteerDisplay(input, display)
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
func (e *TurnEngine) dispatchLocked(input, display string, atts []agent.Attachment) bool {
	e.gate.Lock()
	if e.shuttingDown || e.ctx.Err() != nil {
		e.gate.Unlock()
		return false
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
		// cancel 幂等：Cancel() 主动取消不受影响；正常结束也释放 WithCancel 节点。
		defer cancel()
		handedOff := false
		defer func() {
			if !handedOff {
				e.mu.Unlock()
			}
		}()
		if e.runTurn != nil {
			e.runTurn(ctx, input, display, atts)
		}
		e.setCancel(nil)
		e.logger.Info("turn finished")
		// 中断后立即发送的下一回合在释放 mu 前原子交接：否则前端拿到
		// TurnEnd 后立刻 Submit 可能撞上当前 goroutine 尚未解锁的窗口。
		e.nextMu.Lock()
		next := e.pendingNext
		if next != nil {
			e.pendingNext = nil
			if e.dispatchLocked(next.input, next.display, next.atts) {
				handedOff = true
			}
		}
		e.nextMu.Unlock()
	})
	return true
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
