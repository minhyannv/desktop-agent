package agent

// CronRunner：定时任务独立执行器（架构 P2/P3）。
// 每个 cron 任务由专属 Agent 实例在专属会话中执行，与主对话完全隔离：
//   - 会话延续：同一任务跨触发复用同一会话（模型记得上次进度），
//     历史过长由 Agent 自带的压缩流水线自愈；
//   - 并发控制：per-job 互斥，上次未跑完又到点 → 默认记 skipped 直接返回
//     （不排队），WaitRunning=true 时改为排队顺延；
//   - 超时：job.TimeoutSec（默认 600 秒），超时经 ctx 检查点终止回合；
//   - 熔断：连续「真实失败」3 次由 CronScheduler.MarkJobRun 自动置 Paused；
//     人为取消 / 重叠跳过 / 应用退出导致的中止为中性结果，不参与熔断；
//   - 无人值守安全：权限确认不接 UI asker（需确认的操作安全拒绝），
//     运行历史落盘备查；子 Agent 的事件不进主对话，但其 fire/end 生命周期
//     经 reporter 播报供 UI 即时更新运行态与活动详情；任务开启 Notify 且配置
//     了收件人时，把结果通过 SMTP 发一封邮件（不在主对话注入系统行）。

import (
	"context"
	"desktop-agent/backend/cron"
	"desktop-agent/backend/fileutil"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/mailer"
	"desktop-agent/backend/textutil"
	"desktop-agent/backend/tools"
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
	retired bool          // 由 CronRunner.mu 保护
}

// cronRun 是一次真实执行的运行态条目。用指针身份区分不同 run，
// 避免旧的延迟收尾误清掉同一任务后来新建的 run。
type cronRun struct {
	cancel context.CancelCauseFunc
}

// CronRunner 定时任务执行器：由调度线程经 SetOnFire 直连（见 cron.CronScheduler）。
type CronRunner struct {
	params   Params          // 组装模板（SessionID/SessionTitle/Hooks 按任务覆盖后构造子 Agent）
	baseCtx  context.Context // 生命周期基准 ctx（超时以其为父）
	runsDir  string          // 运行记录目录（dataDir/cron-runs）
	reporter *Agent          // 主代理：仅借用其事件通道播报生命周期（时间线可见）
	mailer   mailer.Sender   // 邮件通知发信器（nil 时按 r.params.Cfg.SMTPInfo() 现构造；测试可注入桩）

	mu      sync.Mutex
	agents  map[string]*Agent   // per-job Agent（惰性构造，跨触发复用以延续会话）
	slots   map[string]*jobSlot // per-job 执行互斥槽（重入 = skip / 排队）
	running map[string]*cronRun // 正在执行的任务 → run 条目：运行态权威来源，
	// 供前端轮询展示「运行中」（落盘记录仅在结束时写入，无法反映进行中状态）
	recordMu sync.Mutex // 运行记录文件的读-改-写互斥：skip 路径不持 job 锁，与正常结束并发写同一文件
}

// NewCronRunner 创建执行器。reporter 为主代理，其事件通道（已接 UI 时间线）
// 用于播报任务开始/结束；子代理自身不接事件通道，避免污染主对话。
func NewCronRunner(p Params, baseCtx context.Context, dataDir string, reporter *Agent) *CronRunner {
	return &CronRunner{
		params:   p,
		baseCtx:  baseCtx,
		runsDir:  filepath.Join(dataDir, "cron-runs"),
		reporter: reporter,
		agents:   make(map[string]*Agent),
		slots:    make(map[string]*jobSlot),
		running:  make(map[string]*cronRun),
	}
}

// getSlot 返回/惰性创建任务专属互斥槽。
func (r *CronRunner) getSlot(jobID string) *jobSlot {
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
// 返回 (slot, queued, ok)；ok=false 表示本次触发放弃（跳过/已退役）。
func (r *CronRunner) acquireJobSlot(job cron.CronJob) (*jobSlot, bool, bool) {
	slot := r.getSlot(job.ID)
	queued := false
	select {
	case slot.gate <- struct{}{}: // 空闲，立即持有
	default:
		if !job.WaitRunning {
			r.recordRun(CronRunRecord{
				JobID: job.ID, StartedAt: time.Now(),
				Status: CronStatusSkipped, Error: "上一次运行尚未结束",
			})
			// skipped 事件只供运行历史刷新；前端不会据此清除仍在运行的任务状态。
			ev := AgentEvent{
				Kind: EventCronEnd, Tool: job.ID, Status: CronStatusSkipped,
				Text: "上一次运行尚未结束，本次已跳过", Detail: "耗时 0s",
			}
			r.reporter.Emit(ev)
			r.notifyByEmail(job, ev.Text, ev.Detail)
			return nil, false, false
		}
		queued = true
		slog.Info("cron run queued", "job", job.ID)
		select {
		case slot.gate <- struct{}{}: // 上一轮结束后轮到本次
		case <-slot.done: // 任务被删除：排队触发一并放弃
			return nil, false, false
		}
	}
	// 拿到 token 后再确认槽未被退役；若已退役立即归还 token 并退出。
	r.mu.Lock()
	retired := slot.retired
	r.mu.Unlock()
	if retired {
		<-slot.gate
		return nil, false, false
	}
	return slot, queued, true
}

// releaseSlot 归还执行槽 token（与 acquireJobSlot 成对）。
func (r *CronRunner) releaseSlot(slot *jobSlot) { <-slot.gate }

// startRun 在持锁状态下原子完成「复查任务/槽有效 → 注册运行态与取消函数」。
// 删除任务的 RemoveJob 也持 r.mu，因此不存在「删完了才注册取消」的窗口。
func (r *CronRunner) startRun(jobID string, slot *jobSlot, cancel context.CancelCauseFunc) *cronRun {
	r.mu.Lock()
	defer r.mu.Unlock()
	if slot.retired || r.slots[jobID] != slot {
		return nil
	}
	if r.params.Cron != nil {
		if _, ok := r.params.Cron.GetJob(jobID); !ok {
			return nil
		}
	}
	run := &cronRun{cancel: cancel}
	r.running[jobID] = run
	return run
}

// clearRun 只清除自己那一次 run，避免旧执行的延迟收尾误清同一任务的新 run。
func (r *CronRunner) clearRun(jobID string, run *cronRun) {
	if run == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running[jobID] == run {
		delete(r.running, jobID)
	}
}

// cleanupAfterRun 在本轮结束时回收已删任务的 Agent/槽缓存。
// 仅当 map 中仍是本轮使用的槽时才回收，避免误删「同 ID 新任务」的缓存。
func (r *CronRunner) cleanupAfterRun(jobID string, slot *jobSlot) {
	r.mu.Lock()
	current := r.slots[jobID]
	r.mu.Unlock()
	if current != slot || r.params.Cron == nil {
		return
	}
	if _, ok := r.params.Cron.GetJob(jobID); !ok {
		r.RemoveJob(jobID)
	}
}

// Execute 执行一次定时任务（跨任务并行；同任务重入按 WaitRunning 策略跳过或排队）。
// 由调度线程经 onFire 异步派发，也可经 RunNow 手动触发。
func (r *CronRunner) Execute(job cron.CronJob) {
	slot, _, ok := r.acquireJobSlot(job)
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
		r.reporter.Emit(AgentEvent{
			Kind: EventCronEnd, Tool: job.ID, Status: CronStatusCancelled,
			Text: "任务已删除，本次触发已取消", Detail: "耗时 0s",
		})
		return
	}
	defer r.clearRun(job.ID, run)
	defer cancel(nil) // 正常完成路径释放 ctx 资源；取消/超时已自带 cause
	defer r.cleanupAfterRun(job.ID, slot)

	start := time.Now()
	r.reporter.Emit(AgentEvent{
		Kind: EventCronFire, Tool: job.ID,
		Text: textutil.TruncateStr(job.Prompt, 120),
	})

	ag := r.agentFor(job)
	ag.Run(ctx, job.Prompt)
	ev, result, detail := r.finishRun(job, ag, ctx, timeout, start)
	// 关键顺序：先清运行态，再发结束事件与邮件。前端收到事件后补拉快照，
	// 读到的必然是已清除的权威状态，不会把「运行中」写回。
	r.clearRun(job.ID, run)
	if r.shouldReport(job) {
		r.reporter.Emit(ev)
		r.notifyByEmail(job, result, detail)
	}
}

// shouldReport 过滤「用户已删除的周期性任务」的迟到结果：
// 一次性任务由调度器在触发时删除，仍须播报结果与发通知；
// 周期性任务被用户删除时，被取消的那次运行不应再产生邮件/幽灵事件。
func (r *CronRunner) shouldReport(job cron.CronJob) bool {
	if r.params.Cron == nil || !job.Recurring {
		return true
	}
	_, ok := r.params.Cron.GetJob(job.ID)
	return ok
}

// finishRun 收尾一次运行：从回合摘要读取结束状态并分类、落运行记录、
// 上报熔断计数，并把结束事件交给 Execute 在清运行态之后播报。
func (r *CronRunner) finishRun(job cron.CronJob, ag *Agent, ctx context.Context,
	timeout time.Duration, start time.Time) (AgentEvent, string, string) {
	rec := CronRunRecord{JobID: job.ID, StartedAt: start, Duration: time.Since(start)}
	// Run 无返回值：结束状态从本回合摘要读取（saveSession 在回合结束时落档）
	turnStatus, turnErr := "", ""
	if turns := ag.HistoryTurns(); len(turns) > 0 {
		turnStatus, turnErr = turns[len(turns)-1].Result, turns[len(turns)-1].Error
	}
	rec.Status, rec.Error = classifyCronRun(turnStatus, turnErr, ctx.Err(), context.Cause(ctx), timeout)
	if rec.Status == CronStatusCompleted {
		rec.Output = textutil.TruncateStr(ag.LastAssistantText(), cronOutputLimit)
	}
	r.recordRun(rec)
	// 只有真实失败/超时参与熔断：点「取消运行」不该把周期性任务停用
	r.params.Cron.MarkJobRun(job.ID, cronOutcomeFor(rec.Status))
	result := rec.Output
	if rec.Status != CronStatusCompleted {
		result = rec.Error
	}
	detail := "耗时 " + rec.Duration.Truncate(time.Second).String()
	ev := AgentEvent{
		Kind:   EventCronEnd,
		Tool:   job.ID,
		Status: rec.Status,
		Text:   result,
		Detail: detail,
	}
	slog.Info("cron run finished", "job", job.ID, "status", rec.Status, "duration", rec.Duration)
	return ev, result, detail
}

// notifyByEmail 在任务开启 Notify 且配好收件人时把运行结果发一封邮件。
// 任何缺配置（未开启 / 无收件人 / SMTP 未就绪）都静默跳过；发送失败只记 warn，
// 绝不影响任务本体的执行与熔断判定。发信器每次现取最新 SMTP 配置，支持设置页热更新。
func (r *CronRunner) notifyByEmail(job cron.CronJob, result, detail string) {
	if !job.Notify || strings.TrimSpace(job.NotifyEmail) == "" {
		return
	}
	sender := r.mailer
	if sender == nil {
		if r.params.Cfg == nil {
			return // 防御：配置中心缺失时静默跳过，绝不因通知拖垮定时任务
		}
		sender = mailer.New(r.params.Cfg.SMTPInfo())
	}
	if sm, ok := sender.(*mailer.SMTPMailer); ok && !sm.Config().EnabledConfigured() {
		return // SMTP 未配置完整：静默跳过，不刷屏日志
	}
	subject := fmt.Sprintf("[定时任务] %s — %s", job.ID, textutil.TruncateStr(job.Prompt, 40))
	body := fmt.Sprintf("任务：%s\n\n%s\n\n%s\n\n—— 由 desktop-agent 自动发送",
		job.Prompt, result, detail)
	if err := sender.Send(job.NotifyEmail, subject, body); err != nil {
		slog.Warn("cron: notify email failed", "job", job.ID, "to", job.NotifyEmail, "error", err)
		return
	}
	slog.Info("cron: notify email sent", "job", job.ID, "to", job.NotifyEmail)
}

// classifyCronRun 把回合摘要与 ctx 终止原因翻译成运行记录状态。
// 抽成纯函数是为了覆盖四种边界：正常完成、手动取消、真超时、应用退出。
// 注意区分 cause：WithTimeout 到期返回 DeadlineExceeded（真失败），
// 而 Shutdown 取消 baseCtx 返回 Canceled（外部中断，不该算任务失败）。
func classifyCronRun(turnStatus, turnErr string, ctxErr, cause error, timeout time.Duration) (status, errText string) {
	switch {
	case turnStatus == "" || turnStatus == "done":
		return "completed", ""
	case errors.Is(cause, errCronCancelled):
		return "cancelled", "已手动取消"
	case errors.Is(cause, context.DeadlineExceeded):
		return "timeout", "运行超时（" + timeout.String() + "）"
	case ctxErr != nil:
		return "cancelled", "应用退出或外部中断，运行已终止"
	default:
		errText = textutil.TruncateStr(turnErr, 500)
		if errText == "" {
			errText = turnStatus
		}
		return "failed", errText
	}
}

// cronOutcomeFor 把运行状态映射到熔断计数口径：
// completed 清零、failed/timeout 累计、cancelled 等中性结果保持计数不变。
func cronOutcomeFor(status string) cron.RunOutcome {
	switch status {
	case "completed":
		return cron.RunSuccess
	case "failed", "timeout":
		return cron.RunFailure
	default:
		return cron.RunNeutral
	}
}

// RunNow 手动触发一次指定任务（调试/面板用；与到点触发同一执行路径）。
// 任务不存在返回 false。
func (r *CronRunner) RunNow(jobID string) bool {
	job, ok := r.params.Cron.GetJob(jobID)
	if !ok {
		return false
	}
	go r.Execute(job)
	return true
}

// RemoveJob 任务删除时的统一回收：退役执行槽（唤醒所有排队触发）、
// 取消正在运行的执行、清运行态并回收 Agent 缓存。
// 由 cron 调度器的 onCancel 在任务从定义表移除后同步调用。
func (r *CronRunner) RemoveJob(jobID string) {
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
	delete(r.agents, jobID)
	r.mu.Unlock()
	// 锁外调用 cancel：取消只发信号不等回执，持锁调用会放大锁竞争。
	if run != nil && run.cancel != nil {
		run.cancel(errCronCancelled)
	}
}

// Runs 返回指定任务的运行历史（新的在前）。
// 与写入共用 recordMu：读到的环形窗口与写入侧一致。
func (r *CronRunner) Runs(jobID string) []CronRunRecord {
	r.recordMu.Lock()
	defer r.recordMu.Unlock()
	data, err := os.ReadFile(filepath.Join(r.runsDir, sanitizeJobID(jobID)+".jsonl"))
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

// agentFor 返回任务专属 Agent（惰性构造后长期复用，会话跨触发延续）。
func (r *CronRunner) agentFor(job cron.CronJob) *Agent {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ag, ok := r.agents[job.ID]; ok {
		return ag
	}

	p := r.params
	p.SessionID = "cron-" + sanitizeJobID(job.ID)
	p.SessionTitle = "cron: " + textutil.TruncateStr(job.Prompt, 40)
	// 每个定时任务独立计划存储：与主对话、其它任务的 todo_write 互不串写
	p.Todos = tools.NewTodoStore()

	// 独立 Hook 系统：保留权限/日志/大输出防护，但不注册 UI asker ——
	// 无人值守场景下需要确认的操作一律安全拒绝（绝不弹窗阻塞）。
	cronHooks := hooks.NewHookSystem()
	cronHooks.RegisterPreToolUse(hooks.NewPermissionHook(cronHooks))
	cronHooks.RegisterPreToolUse(hooks.NewLogHook())
	cronHooks.RegisterPostToolUse(hooks.NewLargeOutputHook())
	p.Hooks = cronHooks

	ag := NewAgent(p)
	// 关闭回合末记忆提取：重复任务每次跑相同 prompt，提取只会灌爆记忆库
	ag.memExtractTurns = memExtractDisabled
	r.agents[job.ID] = ag
	return ag
}

// ApplyConfig 把模型/连接配置变更同步给所有已创建的定时任务 Agent。
// 这些 Agent 惰性构造后长期复用，不刷新会让它们的辅助 LLM 调用
// （压缩/子代理）继续用切换前的模型与客户端。主循环本身在每次 Run
// 开头重新绑定模型与客户端，已经天然跟随最新配置。
func (r *CronRunner) ApplyConfig() {
	r.mu.Lock()
	agents := make([]*Agent, 0, len(r.agents))
	for _, ag := range r.agents {
		agents = append(agents, ag)
	}
	r.mu.Unlock() // 不持 r.mu 调 Agent.ApplyConfig，避免锁嵌套
	for _, ag := range agents {
		ag.ApplyConfig()
	}
}

// markRunning 是测试/便利入口：注册一次运行态。
// 生产路径走 startRun，它以 run 指针身份保证清理不误伤同任务的新 run。
func (r *CronRunner) markRunning(jobID string, cancel context.CancelCauseFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running == nil {
		r.running = make(map[string]*cronRun)
	}
	r.running[jobID] = &cronRun{cancel: cancel}
}

// clearRunning 是测试/便利入口：按任务 ID 清运行态（生产路径用 clearRun）。
func (r *CronRunner) clearRunning(jobID string) {
	r.mu.Lock()
	delete(r.running, jobID)
	r.mu.Unlock()
}

// CancelRun 取消指定任务正在执行中的运行（面板「取消」按钮）。
// 返回 false 表示该任务当前没有运行中的执行。取消传播到子 Agent 的回合
// ctx：LLM 请求/工具执行中止，结果以 cancelled 状态落入运行历史。
func (r *CronRunner) CancelRun(jobID string) bool {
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
func (r *CronRunner) RunningJobs() map[string]bool {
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
func (r *CronRunner) recordRun(rec CronRunRecord) {
	r.recordMu.Lock()
	defer r.recordMu.Unlock()
	path := filepath.Join(r.runsDir, sanitizeJobID(rec.JobID)+".jsonl")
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

// sanitizeJobID 把任务 ID 规整为安全的文件名片段（字母数字/下划线/连字符）。
func sanitizeJobID(id string) string {
	var b strings.Builder
	for _, c := range id {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '_', c == '-':
			b.WriteRune(c)
		default:
			b.WriteByte('_')
		}
		if b.Len() >= 60 {
			break
		}
	}
	out := b.String()
	if out == "" {
		out = "job"
	}
	return out
}
