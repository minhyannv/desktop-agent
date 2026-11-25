package cron

// Runner 实现定时任务的执行域。
//
// cron 领域的语言统一（读代码时按此追）：
//   - cron.CronScheduler（同包）：调度域——到点触发、任务定义/状态持久化、
//     活跃集管理、熔断计数；
//   - cron.Runner（本文件）：执行域——per-job 并发互斥、超时终止、
//     运行历史落盘、结果播报与邮件通知；
//   - JobExecutor / EventSink / Notifier：执行域的三个端口（依赖倒置）——
//     真正「用一个 Agent 跑一条提示」的细节、事件协议表示与 SMTP 发信
//     都在实现侧，由组装根注入，本包不依赖 agent/mailer。

import (
	"context"
	"desktop-agent/backend/fileutil"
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

// RunResult 是一次任务执行的自然结果（未经熔断/历史加工）。
type RunResult struct {
	TurnStatus string // 回合结束状态（"" | "done" | "failed" | "cancelled" …）
	TurnErr    string // 回合错误信息（失败时）
	FinalText  string // 最终回复文本（completed 时落入运行记录 Output）
}

// JobExecutor 执行一次任务提示：per-job 专属会话/Agent 复用等细节在实现侧。
// 实现须尊重 ctx 的超时与取消（终止进行中的回合）。
type JobExecutor interface {
	// RunJob 在给定 ctx 内执行一次任务提示并返回自然结果。
	RunJob(ctx context.Context, job CronJob) RunResult
	// ApplyConfig 把最新模型/连接配置同步给缓存的执行单元（配置热更新）。
	ApplyConfig()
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
//   - 并发控制：per-job 互斥，上次未跑完又到点 → 默认记 skipped 直接返回
//     （不排队），WaitRunning=true 时改为排队顺延；
//   - 超时：job.TimeoutSec（默认 600 秒），超时经 ctx 检查点终止回合；
//   - 熔断：连续「真实失败」3 次由 CronScheduler.MarkJobRun 自动置 Paused；
//     人为取消 / 重叠跳过 / 应用退出导致的中止为中性结果，不参与熔断；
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

// 运行记录/事件状态。前端据此判断是否该清除「运行中」：
// skipped 表示本次重叠触发被跳过，任务本体可能仍在运行，不能清运行态。
const (
	CronStatusCompleted = "completed"
	CronStatusFailed    = "failed"
	CronStatusTimeout   = "timeout"
	CronStatusCancelled = "cancelled"
	CronStatusSkipped   = "skipped"
)

// CronRunRecord 单次定时任务运行记录（jsonl 落盘，最新在末尾）。
type CronRunRecord struct {
	JobID     string        `json:"jobID"`            // 任务 ID
	StartedAt time.Time     `json:"startedAt"`        // 开始时间
	Duration  time.Duration `json:"duration"`         // 运行时长
	Status    string        `json:"status"`           // completed | failed | timeout | cancelled | skipped
	Output    string        `json:"output,omitempty"` // 最终回复摘要（截断）
	Error     string        `json:"error,omitempty"`  // 失败/超时原因
}

// jobSlot 是 per-job 的可取消互斥槽。用带缓冲 channel 代替 sync.Mutex：
// 任务删除时 close(done) 能同时唤醒「正在跑」和「排队等锁」的触发，
// 排队者不会拿着已脱离 map 的锁继续复活已删任务。
type jobSlot struct {
	gate    chan struct{} // 容量 1，拿到 token = 持锁
	done    chan struct{} // 任务被删除时关闭，唤醒所有等待者
	retired bool          // 由 Runner.mu 保护
}

// cronRun 是一次真实执行的运行态条目。用指针身份区分不同 run，
// 避免旧的延迟收尾误清掉同一任务后来新建的 run。
type cronRun struct {
	cancel context.CancelCauseFunc
}

// Runner 定时任务执行器：由调度器经 CronScheduler.SetOnFire 直连，
// 也可经 RunNow 手动触发。
type Runner struct {
	sched    *CronScheduler // 调度域：任务存在性复查、熔断计数（MarkJobRun）
	executor JobExecutor    // 执行端口：真正跑一次任务提示
	sink     EventSink      // 事件端口：生命周期播报（nil 时静默）
	notifier Notifier       // 通知端口：结果邮件（nil 时跳过）
	baseCtx  context.Context
	runsDir  string // 运行记录目录（dataDir/cron-runs）

	mu      sync.Mutex
	slots   map[string]*jobSlot // per-job 执行互斥槽（重入 = skip / 排队）
	running map[string]*cronRun // 正在执行的任务 → run 条目：运行态权威来源，
	// 供前端轮询展示「运行中」（落盘记录仅在结束时写入，无法反映进行中状态）
	recordMu sync.Mutex // 运行记录文件的读-改-写互斥：skip 路径不持 job 锁，与正常结束并发写同一文件
}

// RunnerOption 是 Runner 的可选依赖注入项。
type RunnerOption func(*Runner)

// WithEventSink 注入生命周期事件播报端口。
func WithEventSink(s EventSink) RunnerOption { return func(r *Runner) { r.sink = s } }

// WithNotifier 注入结果邮件通知端口。
func WithNotifier(n Notifier) RunnerOption { return func(r *Runner) { r.notifier = n } }

// NewRunner 创建执行器。sched/executor 为必选依赖；事件播报与邮件通知
// 为可选端口（测试与最小组装可不注入）。runsDir 为运行记录目录。
func NewRunner(sched *CronScheduler, executor JobExecutor, baseCtx context.Context, runsDir string, opts ...RunnerOption) *Runner {
	r := &Runner{
		sched:    sched,
		executor: executor,
		baseCtx:  baseCtx,
		runsDir:  runsDir,
		slots:    make(map[string]*jobSlot),
		running:  make(map[string]*cronRun),
	}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

// getSlot 返回/惰性创建任务专属互斥槽。
func (r *Runner) getSlot(jobID string) *jobSlot {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.slots[jobID]; ok {
		return s
	}
	s := &jobSlot{gate: make(chan struct{}, 1), done: make(chan struct{})}
	r.slots[jobID] = s
	return s
}

// acquireJobSlot 获取任务执行槽并处理重入。done 通道让「删除任务」能同时
// 唤醒运行中与排队中的触发，避免排队者醒后拿着已退役的锁复活已删任务。
// 返回 (slot, ok)；ok=false 表示本次触发放弃（跳过/已退役）。
func (r *Runner) acquireJobSlot(job CronJob) (*jobSlot, bool) {
	slot := r.getSlot(job.ID)
	select {
	case slot.gate <- struct{}{}: // 空闲，立即持有
	default:
		if !job.WaitRunning {
			r.recordRun(CronRunRecord{
				JobID: job.ID, StartedAt: time.Now(),
				Status: CronStatusSkipped, Error: "上一次运行尚未结束",
			})
			// skipped 事件只供运行历史刷新；前端不会据此清除仍在运行的任务状态。
			r.emitEnded(job.ID, CronStatusSkipped,
				"上一次运行尚未结束，本次已跳过", "耗时 0s")
			r.notifyByEmail(job, "上一次运行尚未结束，本次已跳过", "耗时 0s")
			return nil, false
		}
		slog.Info("cron run queued", "job", job.ID)
		select {
		case slot.gate <- struct{}{}: // 上一轮结束后轮到本次
		case <-slot.done: // 任务被删除：排队触发一并放弃
			return nil, false
		}
	}
	// 拿到 token 后再确认槽未被退役；若已退役立即归还 token 并退出。
	r.mu.Lock()
	retired := slot.retired
	r.mu.Unlock()
	if retired {
		<-slot.gate
		return nil, false
	}
	return slot, true
}

// releaseSlot 归还执行槽 token（与 acquireJobSlot 成对）。
func (r *Runner) releaseSlot(slot *jobSlot) { <-slot.gate }

// startRun 在持锁状态下原子完成「复查任务/槽有效 → 注册运行态与取消函数」。
// 删除任务的 RemoveJob 也持 r.mu，因此不存在「删完了才注册取消」的窗口。
func (r *Runner) startRun(jobID string, slot *jobSlot, cancel context.CancelCauseFunc) *cronRun {
	r.mu.Lock()
	defer r.mu.Unlock()
	if slot.retired || r.slots[jobID] != slot {
		return nil
	}
	if r.sched != nil {
		if _, ok := r.sched.GetJob(jobID); !ok {
			return nil
		}
	}
	run := &cronRun{cancel: cancel}
	r.running[jobID] = run
	return run
}

// clearRun 只清除自己那一次 run，避免旧执行的延迟收尾误清同一任务的新 run。
func (r *Runner) clearRun(jobID string, run *cronRun) {
	if run == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running[jobID] == run {
		delete(r.running, jobID)
	}
}

// cleanupAfterRun 在本轮结束时回收已删任务的槽缓存。
// 仅当 map 中仍是本轮使用的槽时才回收，避免误删「同 ID 新任务」的缓存。
func (r *Runner) cleanupAfterRun(jobID string, slot *jobSlot) {
	r.mu.Lock()
	current := r.slots[jobID]
	r.mu.Unlock()
	if current != slot || r.sched == nil {
		return
	}
	if _, ok := r.sched.GetJob(jobID); !ok {
		r.RemoveJob(jobID)
	}
}

// Execute 执行一次定时任务（跨任务并行；同任务重入按 WaitRunning 策略跳过或排队）。
// 由调度线程经 onFire 异步派发，也可经 RunNow 手动触发。
func (r *Runner) Execute(job CronJob) {
	slot, ok := r.acquireJobSlot(job)
	if !ok {
		return
	}
	defer r.releaseSlot(slot)

	timeout := cronRunTimeoutDefault
	if job.TimeoutSec > 0 {
		timeout = time.Duration(job.TimeoutSec) * time.Second
	}
	// WithCancelCause 区分三种终止：超时（DeadlineExceeded）、手动取消
	//（errCronCancelled cause）、正常完成（cancel(nil)）
	inner, cancelTimeout := context.WithTimeout(r.baseCtx, timeout)
	ctx, cancel := context.WithCancelCause(inner)
	defer cancelTimeout()

	run := r.startRun(job.ID, slot, cancel)
	if run == nil {
		cancel(nil)
		r.recordRun(CronRunRecord{
			JobID: job.ID, StartedAt: time.Now(),
			Status: CronStatusCancelled, Error: "任务已删除，本次触发取消",
		})
		r.emitEnded(job.ID, CronStatusCancelled, "任务已删除，本次触发已取消", "耗时 0s")
		return
	}
	defer r.clearRun(job.ID, run)
	defer cancel(nil) // 正常完成路径释放 ctx 资源；取消/超时已自带 cause
	defer r.cleanupAfterRun(job.ID, slot)

	start := time.Now()
	r.emitFired(job.ID, textutil.TruncateStr(job.Prompt, 120))

	res := r.executor.RunJob(ctx, job)
	rec := r.finishRun(job, res, ctx, timeout, start)
	// 关键顺序：先清运行态，再播报结束事件与邮件。前端收到事件后补拉快照，
	// 读到的必然是已清除的权威状态，不会把「运行中」写回。
	r.clearRun(job.ID, run)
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

// shouldReport 过滤「用户已删除的周期性任务」的迟到结果：
// 一次性任务触发后仅退役调度，仍须播报结果与发通知；
// 周期性任务被用户删除时，被取消的那次运行不应再产生邮件/幽灵事件。
func (r *Runner) shouldReport(job CronJob) bool {
	if r.sched == nil || !job.Recurring {
		return true
	}
	_, ok := r.sched.GetJob(job.ID)
	return ok
}

// finishRun 收尾一次运行：把执行结果分类成运行记录、落盘、上报熔断计数。
func (r *Runner) finishRun(job CronJob, res RunResult, ctx context.Context,
	timeout time.Duration, start time.Time) CronRunRecord {
	rec := CronRunRecord{JobID: job.ID, StartedAt: start, Duration: time.Since(start)}
	rec.Status, rec.Error = classifyCronRun(res.TurnStatus, res.TurnErr, ctx.Err(), context.Cause(ctx), timeout)
	if rec.Status == CronStatusCompleted {
		rec.Output = textutil.TruncateStr(res.FinalText, cronOutputLimit)
	}
	r.recordRun(rec)
	// 只有真实失败/超时参与熔断：点「取消运行」不该把周期性任务停用
	r.sched.MarkJobRun(job.ID, cronOutcomeFor(rec.Status))
	slog.Info("cron run finished", "job", job.ID, "status", rec.Status, "duration", rec.Duration)
	return rec
}

// notifyByEmail 在任务开启 Notify 且配好收件人时把运行结果发一封邮件。
// 任何缺配置（未开启 / 无收件人 / 未注入 Notifier）都静默跳过；发送失败
// 只记 warn，绝不影响任务本体的执行与熔断判定。
func (r *Runner) notifyByEmail(job CronJob, result, detail string) {
	if !job.Notify || strings.TrimSpace(job.NotifyEmail) == "" || r.notifier == nil {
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

// classifyCronRun 把回合摘要与 ctx 终止原因翻译成运行记录状态。
// 抽成纯函数是为了覆盖四种边界：正常完成、手动取消、真超时、应用退出。
// 注意区分 cause：WithTimeout 到期返回 DeadlineExceeded（真失败），
// 而 Shutdown 取消 baseCtx 返回 Canceled（外部中断，不该算任务失败）。
func classifyCronRun(turnStatus, turnErr string, ctxErr, cause error, timeout time.Duration) (status, errText string) {
	switch {
	case turnStatus == "" || turnStatus == "done":
		return CronStatusCompleted, ""
	case errors.Is(cause, errCronCancelled):
		return CronStatusCancelled, "已手动取消"
	case errors.Is(cause, context.DeadlineExceeded):
		return CronStatusTimeout, "运行超时（" + timeout.String() + "）"
	case ctxErr != nil:
		return CronStatusCancelled, "应用退出或外部中断，运行已终止"
	default:
		errText = textutil.TruncateStr(turnErr, 500)
		if errText == "" {
			errText = turnStatus
		}
		return CronStatusFailed, errText
	}
}

// cronOutcomeFor 把运行状态映射到熔断计数口径：
// completed 清零、failed/timeout 累计、cancelled 等中性结果保持计数不变。
func cronOutcomeFor(status string) RunOutcome {
	switch status {
	case CronStatusCompleted:
		return RunSuccess
	case CronStatusFailed, CronStatusTimeout:
		return RunFailure
	default:
		return RunNeutral
	}
}

// RunNow 手动触发一次指定任务（调试/面板用；与到点触发同一执行路径）。
// 任务不存在返回 false。
func (r *Runner) RunNow(jobID string) bool {
	job, ok := r.sched.GetJob(jobID)
	if !ok {
		return false
	}
	go r.Execute(job)
	return true
}

// RemoveJob 任务删除时的统一回收：退役执行槽（唤醒所有排队触发）、
// 取消正在运行的执行、清运行态。
// 由调度器的 onCancel 在任务从定义表移除后同步调用。
func (r *Runner) RemoveJob(jobID string) {
	r.mu.Lock()
	if slot := r.slots[jobID]; slot != nil {
		if !slot.retired {
			slot.retired = true
			close(slot.done)
		}
		delete(r.slots, jobID)
	}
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

// ApplyConfig 把模型/连接配置变更同步给执行端口（其内部缓存的任务
// Agent 需要跟随切换，否则压缩/子代理等辅助调用继续用旧模型）。
func (r *Runner) ApplyConfig() {
	r.executor.ApplyConfig()
}

// markRunning 是测试/便利入口：注册一次运行态。
// 生产路径走 startRun，它以 run 指针身份保证清理不误伤同任务的新 run。
func (r *Runner) markRunning(jobID string, cancel context.CancelCauseFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running == nil {
		r.running = make(map[string]*cronRun)
	}
	r.running[jobID] = &cronRun{cancel: cancel}
}

// clearRunning 是测试/便利入口：按任务 ID 清运行态（生产路径用 clearRun）。
func (r *Runner) clearRunning(jobID string) {
	r.mu.Lock()
	delete(r.running, jobID)
	r.mu.Unlock()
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
// 读-改-写整段持 recordMu：skip 分支不持 job 锁，与持锁运行的
// 正常结束路径可能并发落盘，无互斥会互相覆盖丢记录。
func (r *Runner) recordRun(rec CronRunRecord) {
	r.recordMu.Lock()
	defer r.recordMu.Unlock()
	path := filepath.Join(r.runsDir, textutil.SanitizeFilename(rec.JobID)+".jsonl")
	var lines []string
	if data, err := os.ReadFile(path); err == nil {
		lines = strings.Split(strings.TrimSpace(string(data)), "\n")
		if len(lines) == 1 && lines[0] == "" {
			lines = nil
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
