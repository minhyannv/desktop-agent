package cron

// Runner 实现定时任务的执行域。
//
// cron 领域的语言统一（读代码时按此追）：
//   - cron.CronScheduler（同包）：调度域——到点触发、任务定义/状态持久化、
//     活跃集管理；
//   - cron.Runner（本文件）：执行域——超时终止、
//     运行历史落盘、结果播报与邮件通知；
//   - JobExecutor / EventSink / Notifier：执行域的三个端口（依赖倒置）——
//     真正「用一个 Agent 跑一条提示」的细节、事件协议表示与 SMTP 发信
//     都在实现侧，由组装根注入，本包不依赖 agent/mailer。

import (
	"context"
	"desktop-agent/backend/fileutil"
	"desktop-agent/backend/safego"
	"desktop-agent/backend/textutil"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// RunResult 是一次任务执行的自然结果。
type RunResult struct {
	// TurnStatus 是 agent 包写入的回合终态：done | error | cancelled |
	// max_tokens | blocked。空串只表示执行器没记录结局（异常路径），
	// 不等价于成功——classifyCronRun 会据此判失败。
	TurnStatus string
	TurnErr    string // 回合错误信息（失败时）
	FinalText  string // 最终回复文本（completed 时落入运行记录 Output）
}

// JobExecutor 执行一次任务提示：per-job 专属会话的细节在实现侧。
// 实现须尊重 ctx 的超时与取消（终止进行中的回合）。
type JobExecutor interface {
	// RunJob 在给定 ctx 内执行一次任务提示并返回自然结果。
	RunJob(ctx context.Context, job CronJob) RunResult
}

// EventSink 播报任务生命周期事件（前端时间线/运行态）。
type EventSink interface {
	// CronFired 任务开始执行（prompt 为预览文本）。
	CronFired(jobID, prompt string)
	// CronEnded 任务结束（status 见 CronStatus* 常量；result 为结果文本，detail 为摘要）。
	CronEnded(jobID, status, result, detail string)
}

// Notifier 发送运行结果邮件通知；实现自行处理 SMTP 配置读取与就绪检查。
type Notifier interface {
	NotifyResult(to, subject, body string) error
}

// Runner：定时任务执行器。每个任务由 JobExecutor 执行（与主对话隔离）：
//   - 并发控制：gocron 的 singleton mode 处理到点触发的重叠跳过
//     （上次未跑完又到点 → 本次触发由 gocron 直接跳过，不产生记录）；
//     手动触发（上层 RunCronNow）同样走 Execute，由 Runner 检查运行态拦截；
//   - 超时：job.TimeoutSec（默认 600 秒），超时经 ctx 检查点终止回合；
//   - 结果播报：经 EventSink 播报供 UI 即时更新运行态与活动详情；
//     任务开启 Notify 且配好收件人时经 Notifier 发邮件。
//
// errCronCancelled 是手动取消运行的 cause 标记（区别于超时 DeadlineExceeded）。
var errCronCancelled = errors.New("cron run cancelled by user")

const (
	cronRunTimeoutDefault = 600 * time.Second // 未配置 TimeoutSec 时的默认单次运行超时（10 分钟）
	cronRunsKept          = 20                // 每任务保留的运行记录条数（环形）
	cronOutputLimit       = 2048              // 运行记录中最终回复的截断长度
)

// 运行记录/事件状态。前端据此判断是否该清除「运行中」。
const (
	CronStatusCompleted = "completed"
	CronStatusFailed    = "failed"
	CronStatusTimeout   = "timeout"
	CronStatusCancelled = "cancelled"
)

// CronRunRecord 单次定时任务运行记录（jsonl 落盘，最新在末尾）。
type CronRunRecord struct {
	JobID     string        `json:"jobID"`            // 任务 ID
	StartedAt time.Time     `json:"startedAt"`        // 开始时间
	Duration  time.Duration `json:"duration"`         // 运行时长
	Status    string        `json:"status"`           // completed | failed | timeout | cancelled
	Output    string        `json:"output,omitempty"` // 最终回复摘要（截断）
	Error     string        `json:"error,omitempty"`  // 失败/超时原因
}

// cronRun 是一次已准入执行的运行态条目。用指针身份区分不同 run，
// 避免旧的延迟收尾误清掉同一任务后来新建的 run。
// ctx 在建条目时就定好超时：准入与记账之间隔了一小段临界区，
// 超时必须从这个时间点起算，而不是从真正开始跑提示时起算。
type cronRun struct {
	ctx           context.Context
	cancel        context.CancelCauseFunc
	cancelTimeout context.CancelFunc
	timeout       time.Duration
	jobID         string
}

// Runner 定时任务执行器：到点触发经 Fire 给出准入回执，调度器接纳后才记账；
// 手动触发由上层取任务后调用 Execute（同样先准入）。两者共用 admit/executeAdmitted。
type Runner struct {
	executor JobExecutor       // 执行端口：真正跑一次任务提示
	sink     EventSink         // 事件端口：生命周期播报（nil 时静默）
	notifier Notifier          // 通知端口：结果邮件（nil 时跳过）
	jobAlive func(string) bool // 任务存在性查询（nil = 不检查，迟到结果照常播报）
	baseCtx  context.Context
	runsDir  string // 运行记录目录（dataDir/cron-runs）

	mu      sync.Mutex
	running map[string]*cronRun // 正在执行的任务 → run 条目：运行态权威来源，
	// 供前端轮询展示「运行中」（落盘记录仅在结束时写入，无法反映进行中状态）
	recordMu sync.Mutex // 运行记录文件的读-改-写互斥

	// admission 保护 closed 与 inflight.Add 的同一临界区：Wait 关门后
	// 不再有新的执行加入，避免 WaitGroup 的 Add 与 Wait 竞态。
	admission sync.Mutex
	closed    bool
	inflight  sync.WaitGroup
}

// RunnerOption 是 Runner 的可选依赖注入项。
type RunnerOption func(*Runner)

// WithEventSink 注入生命周期事件播报端口。
func WithEventSink(s EventSink) RunnerOption { return func(r *Runner) { r.sink = s } }

// WithNotifier 注入结果邮件通知端口。
func WithNotifier(n Notifier) RunnerOption { return func(r *Runner) { r.notifier = n } }

// WithJobAlive 注入任务存在性查询：周期性任务运行中若被用户删除，
// 其结果不再播报邮件/事件（一次性任务触发后退役调度，仍需播报）。
func WithJobAlive(fn func(string) bool) RunnerOption {
	return func(r *Runner) { r.jobAlive = fn }
}

// NewRunner 创建执行器。executor 为必选依赖；事件播报、邮件通知与
// 任务存在性查询为可选端口（测试与最小组装可不注入）。runsDir 为运行记录目录。
func NewRunner(executor JobExecutor, baseCtx context.Context, runsDir string, opts ...RunnerOption) *Runner {
	r := &Runner{
		executor: executor,
		baseCtx:  baseCtx,
		runsDir:  runsDir,
		running:  make(map[string]*cronRun),
	}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

// Fire 为一次到点触发申请准入，不启动执行。
// 调度器拿到 Accepted=true 后先记账，再在锁外调用 handle.Start()。
func (r *Runner) Fire(job CronJob) FireHandle {
	run, reason := r.admit(job)
	if run == nil {
		return FireHandle{Reason: reason}
	}
	return FireHandle{
		Accepted: true,
		start:    func() { r.executeAdmitted(job, run) },
	}
}

// Execute 手动触发一次定时任务；返回是否获准执行（关门或同任务重入时为 false）。
func (r *Runner) Execute(job CronJob) bool {
	run, _ := r.admit(job)
	if run == nil {
		return false
	}
	r.executeAdmitted(job, run)
	return true
}

// admit 原子完成「关门检查 → inflight 登记 → 同任务重入检查 → 运行态置位」。
// 与 Wait 共用 admission 锁，保证关门后不再 Add，避免 WaitGroup 的 Add/Wait 竞态。
func (r *Runner) admit(job CronJob) (*cronRun, string) {
	r.admission.Lock()
	if r.closed {
		r.admission.Unlock()
		return nil, "执行器已关闭"
	}
	r.inflight.Add(1)
	r.admission.Unlock()

	timeout := cronRunTimeoutDefault
	if job.TimeoutSec > 0 {
		timeout = time.Duration(job.TimeoutSec) * time.Second
	}
	// WithCancelCause 区分三种终止：超时（DeadlineExceeded）、手动取消
	//（errCronCancelled cause）、正常完成（cancel(nil)）
	inner, cancelTimeout := context.WithTimeout(r.baseCtx, timeout)
	ctx, cancel := context.WithCancelCause(inner)

	// 手动触发与到点触发可能并发，gocron 的 singleton mode 只覆盖前者：
	// 原子完成「检查未在运行 → 注册运行态」。
	r.mu.Lock()
	if _, running := r.running[job.ID]; running {
		r.mu.Unlock()
		cancel(nil)
		cancelTimeout()
		r.inflight.Done()
		return nil, "任务已在执行中"
	}
	run := &cronRun{
		ctx: ctx, cancel: cancel, cancelTimeout: cancelTimeout,
		timeout: timeout, jobID: job.ID,
	}
	r.running[job.ID] = run
	r.mu.Unlock()
	return run, ""
}

// executeAdmitted 执行已获准的一次运行；run 由 admit 独占分配。
func (r *Runner) executeAdmitted(job CronJob, run *cronRun) {
	defer r.releaseRun(run)

	start := time.Now()
	r.emitFired(job.ID, textutil.TruncateStr(job.Prompt, 120))

	res := r.executor.RunJob(run.ctx, job)
	rec := r.finishRun(job, res, run.ctx, run.timeout, start)

	if r.shouldReport(job) {
		result := rec.Output
		if rec.Status != CronStatusCompleted {
			result = rec.Error
		}
		detail := "耗时 " + rec.Duration.Truncate(time.Second).String()
		r.emitEnded(job.ID, rec.Status, result, detail)
		r.notifyByEmail(job, result, detail)
	}
}

// releaseRun 归还执行名额与运行态。只清自己那一次 run，
// 避免旧执行的延迟收尾误清同一任务后来新建的 run。
func (r *Runner) releaseRun(run *cronRun) {
	r.mu.Lock()
	if r.running[run.jobID] == run {
		delete(r.running, run.jobID)
	}
	r.mu.Unlock()
	run.cancel(nil)
	run.cancelTimeout()
	r.inflight.Done()
}

// Wait 关闭执行入口并等待所有在飞执行结束（带超时兜底）。
// 与 CronScheduler.Stop 并行调用是安全的：admission 门保证「关门 + 计数」
// 与「Stop 停止派发」的原子交错——关门后 admit 一律拒绝，不存在
// Add-vs-Wait 竞态；关门瞬间已计入的执行由已取消的 ctx 快速收尾。
// Wait 负责收尾已经开始的执行，避免关闭 MCP/日志时截断正在进行的任务。
func (r *Runner) Wait(timeout time.Duration) {
	r.admission.Lock()
	r.closed = true
	r.admission.Unlock()

	done := make(chan struct{})
	safego.Go("cron.wait", func() {
		r.inflight.Wait()
		close(done)
	})
	select {
	case <-done:
	case <-time.After(timeout):
		slog.Warn("cron: timed out waiting for in-flight runs", "timeout", timeout)
	}
}

// shouldReport 过滤「用户已删除的周期性任务」的迟到结果：
// 一次性任务触发后仅退役调度，仍须播报结果与发通知；
// 周期性任务被用户删除时，被取消的那次运行不应再产生邮件/幽灵事件。
func (r *Runner) shouldReport(job CronJob) bool {
	if r.jobAlive == nil || !job.Recurring {
		return true
	}
	return r.jobAlive(job.ID)
}

// finishRun 收尾一次运行：把执行结果分类成运行记录并落盘。
func (r *Runner) finishRun(job CronJob, res RunResult, ctx context.Context,
	timeout time.Duration, start time.Time) CronRunRecord {
	rec := CronRunRecord{JobID: job.ID, StartedAt: start, Duration: time.Since(start)}
	rec.Status, rec.Error = classifyCronRun(runTermination{
		turnStatus: res.TurnStatus,
		turnErr:    res.TurnErr,
		ctxErr:     ctx.Err(),
		cause:      context.Cause(ctx),
		timeout:    timeout,
	})
	if rec.Status == CronStatusCompleted {
		rec.Output = textutil.TruncateStr(res.FinalText, cronOutputLimit)
	}
	r.recordRun(rec)
	slog.Info("cron run finished", "job", job.ID, "status", rec.Status, "duration", rec.Duration)
	return rec
}

// notificationConfigured 把「开关 / 收件人 / 端口注入」三个互不相关的
// 前置条件收成一个具名判定，notifyByEmail 主体只关心发送。
func (r *Runner) notificationConfigured(job CronJob) bool {
	return job.Notify && strings.TrimSpace(job.NotifyEmail) != "" && r.notifier != nil
}

// notifyByEmail 在任务开启 Notify 且配好收件人时把运行结果发一封邮件。
// 任何缺配置（未开启 / 无收件人 / 未注入 Notifier）都静默跳过；发送失败
// 只记 warn，绝不影响任务本体的执行。
func (r *Runner) notifyByEmail(job CronJob, result, detail string) {
	if !r.notificationConfigured(job) {
		return
	}
	subject := fmt.Sprintf("[定时任务] %s — %s", job.ID, textutil.TruncateStr(job.Prompt, 40))
	body := fmt.Sprintf("任务：%s\n\n%s\n\n%s\n\n—— 由 desktop-agent 自动发送",
		job.Prompt, result, detail)
	if err := r.notifier.NotifyResult(job.NotifyEmail, subject, body); err != nil {
		slog.Warn("cron: notify email failed", "job", job.ID, "to", job.NotifyEmail, "error", err)
		return
	}
	slog.Info("cron: notify email sent", "job", job.ID, "to", job.NotifyEmail)
}

// emitFired 播报任务开始（事件端口未注入时静默）。
func (r *Runner) emitFired(jobID, prompt string) {
	if r.sink != nil {
		r.sink.CronFired(jobID, prompt)
	}
}

// emitEnded 播报任务结束（事件端口未注入时静默）。
func (r *Runner) emitEnded(jobID, status, result, detail string) {
	if r.sink != nil {
		r.sink.CronEnded(jobID, status, result, detail)
	}
}

// 回合结束状态：由 agent 包写入 sessionTurns.Result，本包只按字符串分类。
// 两包互不 import，故各自定义同名常量，字面值必须保持一致。
const (
	turnDone      = "done"
	turnError     = "error"
	turnCancelled = "cancelled"
	turnMaxTokens = "max_tokens"
	turnBlocked   = "blocked"
)

// runTermination 汇总一次运行的全部终止信号，避免 classifyCronRun
// 以五个松散参数表达同一件事。
type runTermination struct {
	turnStatus string
	turnErr    string
	ctxErr     error
	cause      error
	timeout    time.Duration
}

// classifyCronRun 把回合摘要与 ctx 终止原因翻译成运行记录状态。
// 抽成纯函数是为了覆盖四种边界：正常完成、手动取消、真超时、应用退出。
// 注意区分 cause：WithTimeout 到期返回 DeadlineExceeded（真失败），
// 而 Shutdown 取消 baseCtx 返回 Canceled（外部中断，不该算任务失败）。
func classifyCronRun(t runTermination) (status, errText string) {
	switch {
	case t.turnStatus == turnDone:
		return CronStatusCompleted, ""
	// 取消 / 超时 / 应用退出必须排在「空状态」之前：原因来自 ctx，
	// 即使执行器没记录结局也仍然有效，不能被一句 failed 盖掉。
	case errors.Is(t.cause, errCronCancelled):
		return CronStatusCancelled, "已手动取消"
	case errors.Is(t.cause, context.DeadlineExceeded):
		return CronStatusTimeout, "运行超时（" + t.timeout.String() + "）"
	case t.ctxErr != nil:
		return CronStatusCancelled, "应用退出或外部中断，运行已终止"
	case t.turnStatus == "":
		// 执行器没记录结局（异常路径）。旧实现把它当成 done：
		// 会写入 Output 并发出结果邮件，把「没跑出结果」记成成功。
		return CronStatusFailed, "回合未记录结局状态"
	default:
		errText = textutil.TruncateStr(t.turnErr, 500)
		if errText == "" {
			errText = t.turnStatus
		}
		return CronStatusFailed, errText
	}
}

// RemoveJob 任务删除时的统一回收：取消正在运行的执行、清运行态。
// 由调度器的 onCancel 在任务从定义表移除后同步调用。
func (r *Runner) RemoveJob(jobID string) {
	r.mu.Lock()
	run := r.running[jobID]
	delete(r.running, jobID)
	r.mu.Unlock()
	// 锁外调用 cancel：取消只发信号不等回执，持锁调用会放大锁竞争。
	if run != nil && run.cancel != nil {
		run.cancel(errCronCancelled)
	}
}

// Runs 返回指定任务的运行历史（新的在前）。
// 与写入共用 recordMu：读到的环形窗口与写入侧一致。
func (r *Runner) Runs(jobID string) []CronRunRecord {
	r.recordMu.Lock()
	defer r.recordMu.Unlock()
	data, err := os.ReadFile(filepath.Join(r.runsDir, textutil.SanitizeFilename(jobID)+".jsonl"))
	if err != nil {
		return nil
	}
	var recs []CronRunRecord
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var rec CronRunRecord
		if json.Unmarshal([]byte(line), &rec) == nil {
			recs = append(recs, rec)
		}
	}
	// 倒序：最新在前
	for i, j := 0, len(recs)-1; i < j; i, j = i+1, j-1 {
		recs[i], recs[j] = recs[j], recs[i]
	}
	return recs
}

// CancelRun 取消指定任务正在执行中的运行（面板「取消」按钮）。
// 返回 false 表示该任务当前没有运行中的执行。取消传播到执行端口的
// 回合 ctx：LLM 请求/工具执行中止，结果以 cancelled 状态落入运行历史。
func (r *Runner) CancelRun(jobID string) bool {
	r.mu.Lock()
	run, ok := r.running[jobID]
	r.mu.Unlock()
	if !ok || run == nil || run.cancel == nil {
		return false
	}
	run.cancel(errCronCancelled)
	return true
}

// RunningJobs 返回所有正在执行的任务 ID 集合（快照副本，供前端轮询展示「运行中」）。
func (r *Runner) RunningJobs() map[string]bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]bool, len(r.running))
	for id := range r.running {
		out[id] = true
	}
	return out
}

// recordRun 追加一条运行记录并环形截断（保留最近 cronRunsKept 条）。
// 读入旧行时过滤损坏 JSON，避免存量坏行占名额、挤掉有效记录。
// 读-改-写整段持 recordMu：与正常结束路径可能并发落盘，
// 无互斥会互相覆盖丢记录。
func (r *Runner) recordRun(rec CronRunRecord) {
	r.recordMu.Lock()
	defer r.recordMu.Unlock()
	path := filepath.Join(r.runsDir, textutil.SanitizeFilename(rec.JobID)+".jsonl")
	var lines []string
	if data, err := os.ReadFile(path); err == nil {
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if line == "" {
				continue
			}
			// 存量文件可能有老版本崩溃留下的半行 JSON：不让它占环形名额，
			// 整体重写时一并清掉。截断按有效记录数算。
			var old CronRunRecord
			if json.Unmarshal([]byte(line), &old) != nil {
				slog.Warn("cron: drop corrupt run record", "job", rec.JobID)
				continue
			}
			lines = append(lines, line)
		}
	}
	if b, err := json.Marshal(rec); err == nil {
		lines = append(lines, string(b))
	}
	if len(lines) > cronRunsKept {
		lines = lines[len(lines)-cronRunsKept:]
	}
	// 运行记录含任务最终回复，按 0600 原子写；整体重写（已环形截断）而非追加，
	// 避免半行 JSON 污染历史文件。
	if err := fileutil.WriteString(path, strings.Join(lines, "\n")+"\n"); err != nil {
		slog.Warn("cron: run record persist failed", "job", rec.JobID, "error", err)
	}
}
