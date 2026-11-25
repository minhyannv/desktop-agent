package cron

// Cron 调度器：定时任务注册、匹配、持久化。
// CronJob 是任务定义（唯一事实源，持久化到 jobs.json）；
// CronScheduler 在定义之上维护活跃调度（gocron v2）：
// 停用/熔断/已触发的一次性任务只保留定义、不再计时，
// 恢复或重启时按定义现值重新推导活跃集。

import (
	"desktop-agent/backend/fileutil"
	"desktop-agent/backend/textutil"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-co-op/gocron/v2"
	cronlib "github.com/robfig/cron/v3"
)

// CronJob 表示一个定时调度任务。
type CronJob struct {
	ID        string `json:"id"`        // 任务唯一标识
	Cron      string `json:"cron"`      // cron 表达式（5 字段）
	Prompt    string `json:"prompt"`    // 触发时注入的提示
	Recurring bool   `json:"recurring"` // 一次性 vs 周期性：false = 触发一次后停止调度（定义保留供查看）
	//（cron 表达式不含年份，「明天 9 点提醒我」类一次性需求若持续调度会在次年同日再次触发）

	// —— 运行状态（由 CronRunner 维护；随任务定义一起持久化）——
	LastRun     time.Time `json:"lastRun,omitempty"`     // 最近一次触发时间；一次性任务非零 = 已触发，不再调度
	RunCount    int       `json:"runCount"`              // 累计执行次数
	ConsecFail  int       `json:"consecFail"`            // 连续失败计数（达到阈值自动熔断）
	Paused      bool      `json:"paused"`                // 停用：不参与调度；手动停用与连续失败熔断共用此位
	PauseReason string    `json:"pauseReason,omitempty"` // 停用原因：manual（用户手动）| fuse（连续失败熔断）
	TimeoutSec  int       `json:"timeoutSec"`            // 单次运行超时（秒），0 = 默认 600 秒
	WaitRunning bool      `json:"waitRunning,omitempty"` // 重叠策略：true = 上次未结束时排队等待而非跳过（默认 false，等价 robfig/cron 的 SkipIfStillRunning）
	Notify      bool      `json:"notify"`                // 完成后是否发送邮件通知（默认关闭）
	NotifyEmail string    `json:"notifyEmail,omitempty"` // 邮件通知收件人（Notify 开启时必填）

	// NextRun 是下次触发时刻，仅快照时计算、不落盘（表达式随时可改，
	// 落盘值只会在改表达式后变陈旧）。停用/熔断/已触发的一次性任务为零值。
	NextRun time.Time `json:"-"`
}

// FuseThreshold 是连续「真实失败」触发自动停用的阈值。
// 人为取消、重叠跳过、应用退出导致的中断都不是任务本身出错，
// 绝不能因为用户点了「取消运行」就把周期性任务关掉。
const FuseThreshold = 3

// JobOptions 是定时任务可选行为（新建与编辑共用）。
// 面板与 schedule_cron 工具都通过它设置，避免只有后端字段、没有任何入口。
type JobOptions struct {
	Recurring   bool   // true = 周期性；false = 触发一次后停止调度（定义保留）
	TimeoutSec  int    // 单次运行超时（秒），0 = 默认 600 秒
	WaitRunning bool   // 上次未结束时排队等待（false = 跳过本次并记 skipped）
	Notify      bool   // 运行结束后是否发送邮件通知
	NotifyEmail string // 邮件通知收件人（Notify 开启时必填）
}

// RunOutcome 是一次运行结果对熔断计数的影响分类。
type RunOutcome int

const (
	RunSuccess RunOutcome = iota // 正常完成：清零连续失败
	RunFailure                   // 真实失败 / 运行超时：累计连续失败
	RunNeutral                   // 人为取消等中性结果：只计运行次数，不动连续失败
)

// CronScheduler 封装 cron 调度器的注册、匹配和到点回调。
type CronScheduler struct {
	jobs     map[string]CronJob         // 任务定义（持久化）：停用/已触发的一次性任务也保留
	gjobs    map[string]gocron.Job      // 活跃调度：job_id -> gocron.Job；停用/熔断/已触发时注销
	sched    gocron.Scheduler           // gocron 调度器（活跃集的执行层）
	scheds   map[string]cronlib.Schedule // robfig 解析缓存（NextRun 计算共用）
	idSeq    uint64                      // 任务 ID 递增序号（lock 内读写，消除随机碰撞）
	jobsPath string                      // 任务定义持久化文件路径（全部任务一律持久化）
	onFire   func(CronJob)               // 到点回调（由 CronRunner 接管；nil 时任务仅记录日志）
	onCancel func(jobID string)          // 任务删除回调（Cancel 删除后在锁外调用；执行器用它终止该任务的运行）

	lock sync.Mutex // 保护 jobs、gjobs、scheds、idSeq、onFire 与 onCancel
}

// NewCronScheduler 创建 cron 调度器并加载持久化任务。
// 加载的任务先注册进 gocron（Start 前入队，Start 时统一激活）。
func NewCronScheduler(workDir string) *CronScheduler {
	s, err := gocron.NewScheduler()
	if err != nil {
		// NewScheduler 仅因非法 Option 报错，此处未传 Option；
		// 真发生时调度层不可用，任务定义仍可加载（仅不再触发）
		slog.Error("cron: gocron scheduler init failed", "error", err)
	}
	cs := &CronScheduler{
		jobs:     make(map[string]CronJob),
		gjobs:    make(map[string]gocron.Job),
		sched:    s,
		scheds:   make(map[string]cronlib.Schedule),
		jobsPath: filepath.Join(workDir, ".scheduled_tasks.json"),
	}
	cs.loadJobs()
	return cs
}

// parseSchedule 解析 5 字段 cron 表达式（支持 @hourly 等描述符），由 robfig/cron 实现。
func parseSchedule(cronExpr string) (cronlib.Schedule, error) {
	return cronlib.ParseStandard(cronExpr)
}

// scheduleFor 返回任务对应的调度计划，优先命中缓存。
func (cs *CronScheduler) scheduleFor(job CronJob) (cronlib.Schedule, error) {
	if sched, ok := cs.scheds[job.ID]; ok {
		return sched, nil
	}
	sched, err := parseSchedule(job.Cron)
	if err != nil {
		return nil, err
	}
	cs.scheds[job.ID] = sched
	return sched, nil
}

// registerLocked 把任务注册进活跃调度（调用方须持 cs.lock）。
// 只注册「应该触发」的任务：
//   - 停用（手动/熔断）：不注册 —— 定义保留，SetPaused(false) 恢复时再注册
//   - 已触发的一次性任务（LastRun 非零）：不注册 —— 定义保留供查看运行统计
//   - 一次性任务 next 已过期：不注册 —— 停机错过触发窗口，不复活
//
// 注册失败只降级为「定义已存、调度未挂」，下次重启 loadJobs 会再尝试。
func (cs *CronScheduler) registerLocked(job CronJob) error {
	if job.Paused {
		return nil
	}
	if !job.Recurring && !job.LastRun.IsZero() {
		return nil
	}
	var def gocron.JobDefinition
	if job.Recurring {
		def = gocron.CronJob(job.Cron, false) // 5 字段表达式，本地时区
	} else {
		sched, err := cs.scheduleFor(job)
		if err != nil {
			return err
		}
		next := sched.Next(time.Now())
		if !next.After(time.Now()) {
			return nil
		}
		def = gocron.OneTimeJob(gocron.OneTimeJobStartDateTime(next))
	}
	gj, err := cs.sched.NewJob(def, gocron.NewTask(cs.fire, job.ID), gocron.WithName(job.ID))
	if err != nil {
		return err
	}
	cs.gjobs[job.ID] = gj
	return nil
}

// unregisterLocked 从活跃调度注销任务（调用方须持 cs.lock）。
// 定义保留在 cs.jobs。
func (cs *CronScheduler) unregisterLocked(jobID string) {
	if gj, ok := cs.gjobs[jobID]; ok {
		if err := cs.sched.RemoveJob(gj.ID()); err != nil {
			slog.Warn("cron: remove scheduled job failed", "job", jobID, "error", err)
		}
		delete(cs.gjobs, jobID)
	}
}

// saveJobs 持久化全部任务到磁盘（加锁版本，供外部调用方使用）。
func (cs *CronScheduler) saveJobs() {
	cs.lock.Lock()
	defer cs.lock.Unlock()
	cs.saveJobsLocked()
}

// saveJobsLocked 持久化全部任务到磁盘。
// 调用方必须已持有 cs.lock —— fire 在持锁路径中必须调用本版本，
// 否则会对 sync.Mutex 二次加锁造成自死锁。
func (cs *CronScheduler) saveJobsLocked() {
	jobs := make([]CronJob, 0, len(cs.jobs))
	for _, j := range cs.jobs {
		jobs = append(jobs, j)
	}
	data, err := json.MarshalIndent(jobs, "", "  ")
	if err != nil {
		return
	}
	// 任务定义里含用户 prompt，按应用数据走 0600 + 原子写。
	if err := fileutil.WriteFile(cs.jobsPath, data); err != nil {
		slog.Warn("cron: jobs persist failed", "error", err)
	}
}

// loadJobs 启动时从磁盘加载持久化任务：定义全量恢复，
// 活跃集按定义现值推导（停用/已触发的一次性任务不注册调度）。
func (cs *CronScheduler) loadJobs() {
	data, err := os.ReadFile(cs.jobsPath)
	if err != nil {
		return
	}
	var jobs []CronJob
	if err := json.Unmarshal(data, &jobs); err != nil {
		return
	}

	cs.lock.Lock()
	defer cs.lock.Unlock()

	loaded := 0
	for _, job := range jobs {
		sched, err := parseSchedule(job.Cron)
		if err != nil {
			slog.Warn("cron: skipping invalid job", "job", job.ID, "err", err)
			continue
		}
		cs.jobs[job.ID] = job
		cs.scheds[job.ID] = sched
		if err := cs.registerLocked(job); err != nil {
			slog.Warn("cron: register on load failed", "job", job.ID, "error", err)
		}
		loaded++
	}
	if loaded > 0 {
		slog.Info("cron: jobs loaded", "total", loaded, "active", len(cs.gjobs))
	}
}

// applyJobOptions 把表达式、内容与可选行为写入任务定义（新建与编辑共用）。
// ID 与运行状态（LastRun/RunCount/熔断计数等）不在其列：
// 新建时 ID 由 ScheduleWithOptions 生成，编辑时调用方保留原值。
func applyJobOptions(job *CronJob, cronExpr, prompt string, opts JobOptions) {
	job.Cron = cronExpr
	job.Prompt = prompt
	job.Recurring = opts.Recurring
	job.TimeoutSec = opts.TimeoutSec
	job.WaitRunning = opts.WaitRunning
	job.Notify = opts.Notify
	job.NotifyEmail = strings.TrimSpace(opts.NotifyEmail)
}

// ScheduleWithOptions 注册带有完整可选行为的任务（面板与 schedule_cron 工具的注册入口）。
func (cs *CronScheduler) ScheduleWithOptions(cronExpr, prompt string, opts JobOptions) (CronJob, error) {
	sched, err := parseSchedule(cronExpr)
	if err != nil {
		return CronJob{}, err
	}
	var job CronJob
	applyJobOptions(&job, cronExpr, prompt, opts)
	cs.lock.Lock()
	cs.idSeq++
	job.ID = fmt.Sprintf("cron_%d_%04d", time.Now().Unix(), cs.idSeq)
	cs.jobs[job.ID] = job
	cs.scheds[job.ID] = sched
	if err := cs.registerLocked(job); err != nil {
		slog.Warn("cron: register on schedule failed", "job", job.ID, "error", err)
	}
	cs.lock.Unlock()

	cs.saveJobs()
	slog.Info("cron: registered", "job", job.ID, "cron", cronExpr, "prompt", textutil.TruncateStr(prompt, 40))
	return job, nil
}

// Reschedule 原地更新任务的表达式、内容与可选行为：
// 任务 ID 不变（运行历史、邮件配置与 UI 状态都跟 ID 走），
// 运行状态（LastRun/RunCount/熔断计数）保留。
// 旧调度计划随表达式作废，按新定义重新注册。
// 表达式非法或任务不存在返回错误。
func (cs *CronScheduler) Reschedule(jobID, cronExpr, prompt string, opts JobOptions) (CronJob, error) {
	sched, err := parseSchedule(cronExpr)
	if err != nil {
		return CronJob{}, err
	}
	cs.lock.Lock()
	defer cs.lock.Unlock()
	j, ok := cs.jobs[jobID]
	if !ok {
		return CronJob{}, fmt.Errorf("job %s not found", jobID)
	}
	applyJobOptions(&j, cronExpr, prompt, opts)
	cs.jobs[jobID] = j
	cs.scheds[jobID] = sched
	cs.unregisterLocked(jobID)
	if err := cs.registerLocked(j); err != nil {
		slog.Warn("cron: re-register failed on reschedule", "job", jobID, "error", err)
	}
	cs.saveJobsLocked()
	slog.Info("cron: rescheduled", "job", jobID, "cron", cronExpr)
	return j, nil
}

// Cancel 取消 cron 任务（定义删除，活跃调度一并注销）。
// 任务删除后经 onCancel 通知执行器：终止该任务正在执行的运行
// （排队中的触发在获得锁后复查任务存在性时自行放弃），
// 防止已删任务继续执行并发送结果邮件。
func (cs *CronScheduler) Cancel(jobID string) string {
	cs.lock.Lock()
	_, found := cs.jobs[jobID]
	if found {
		delete(cs.jobs, jobID)
		delete(cs.scheds, jobID)
		cs.unregisterLocked(jobID)
	}
	onCancel := cs.onCancel
	cs.lock.Unlock()

	if !found {
		return fmt.Sprintf("Job %s not found", jobID)
	}
	cs.saveJobs()
	// 锁外回调：执行器内部有自身互斥，持锁同步调用有死锁风险
	if onCancel != nil {
		onCancel(jobID)
	}
	slog.Info("cron: cancelled", "job", jobID)
	return fmt.Sprintf("Cancelled %s", jobID)
}

// sortedJobIDsLocked 返回按 ID 排序的任务 ID 列表（调用方须持 cs.lock）。
// Jobs 与 List 共用，保证 UI 与模型侧列表的展示顺序口径一致。
func (cs *CronScheduler) sortedJobIDsLocked() []string {
	ids := make([]string, 0, len(cs.jobs))
	for id := range cs.jobs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// Jobs 返回全部 cron 任务的副本，按 ID 排序（供前端 UI 展示）。
// 每个副本带 NextRun（下次触发时刻）：停用/熔断/已触发的一次性任务为零值。
func (cs *CronScheduler) Jobs() []CronJob {
	cs.lock.Lock()
	defer cs.lock.Unlock()
	if len(cs.jobs) == 0 {
		return nil
	}
	ids := cs.sortedJobIDsLocked()
	now := time.Now()
	jobs := make([]CronJob, 0, len(ids))
	for _, id := range ids {
		j := cs.jobs[id]
		if !j.Paused && (j.Recurring || j.LastRun.IsZero()) {
			if sched, err := cs.scheduleFor(j); err == nil {
				j.NextRun = sched.Next(now)
			}
		}
		jobs = append(jobs, j)
	}
	return jobs
}

// List 返回所有 cron 任务的字符串表示。
func (cs *CronScheduler) List() string {
	cs.lock.Lock()
	defer cs.lock.Unlock()

	if len(cs.jobs) == 0 {
		return "No cron jobs. Use schedule_cron to add one."
	}

	var lines []string
	for _, id := range cs.sortedJobIDsLocked() {
		j := cs.jobs[id]
		tag := "recurring"
		if !j.Recurring {
			tag = "one-shot"
		}
		state := ""
		switch {
		case j.Paused:
			if j.PauseReason == "fuse" || (j.PauseReason == "" && j.ConsecFail >= FuseThreshold) {
				state = fmt.Sprintf(" [PAUSED: 连续失败 %d 次自动停用]", j.ConsecFail)
			} else {
				state = " [PAUSED: 手动停用]"
			}
		case !j.Recurring && !j.LastRun.IsZero():
			state = " [已触发，仅保留记录]"
		case j.RunCount > 0:
			state = fmt.Sprintf(" [已运行 %d 次]", j.RunCount)
		}
		lines = append(lines, fmt.Sprintf("  %s: '%s' -> %s [%s]%s",
			j.ID, j.Cron, textutil.TruncateStr(j.Prompt, 40), tag, state))
	}
	return strings.Join(lines, "\n")
}

// Start 启动 gocron 调度器：此前注册的任务开始计时。
func (cs *CronScheduler) Start() {
	cs.sched.Start()
	slog.Info("cron: scheduler started")
}

// Stop 停止调度器（优雅退出；幂等，重复调用安全）。
// 已在执行中的任务由 CronRunner 的 ctx 生命周期管理，此处只停调度。
func (cs *CronScheduler) Stop() {
	if err := cs.sched.Shutdown(); err != nil {
		slog.Warn("cron: scheduler shutdown", "error", err)
	}
}

// fire 是 gocron 到点回调：更新触发时间并派发 onFire。
// 一次性任务触发后从活跃调度注销，定义保留（运行统计可查）。
func (cs *CronScheduler) fire(jobID string) {
	cs.lock.Lock()
	j, ok := cs.jobs[jobID]
	if !ok || j.Paused {
		// 任务已删除或已停用：注册与注销竞态窗口内的迟到触发，直接丢弃
		cs.lock.Unlock()
		return
	}
	j.LastRun = time.Now()
	cs.jobs[jobID] = j
	if !j.Recurring {
		cs.unregisterLocked(jobID)
	}
	cs.saveJobsLocked()
	onFire := cs.onFire
	cs.lock.Unlock()

	slog.Info("cron: fired", "job", jobID, "prompt", textutil.TruncateStr(j.Prompt, 40))
	if onFire != nil {
		onFire(j) // gocron task 本就在独立 goroutine，同步派发不阻塞其他任务节拍
	}
}

// SetPaused 设置任务的手动启停状态（面板「停用/启用」按钮）。
// 停用即从活跃调度注销（定义保留）；启用时按定义重新注册
// （已触发的一次性任务不会复活，registerLocked 内部跳过）。
// 启用时一并清零连续失败计数：否则熔断过的任务只要再出现一次失败就会
// 立刻被重新停用，用户「启用」看起来毫无效果。
// 任务不存在返回 false。落盘持久化，重启保留。
func (cs *CronScheduler) SetPaused(jobID string, paused bool) bool {
	cs.lock.Lock()
	defer cs.lock.Unlock()
	job, ok := cs.jobs[jobID]
	if !ok {
		return false
	}
	job.Paused = paused
	if paused {
		job.PauseReason = "manual"
		cs.unregisterLocked(jobID)
	} else {
		job.PauseReason = ""
		job.ConsecFail = 0
		if err := cs.registerLocked(job); err != nil {
			slog.Warn("cron: re-register failed on resume", "job", jobID, "error", err)
		}
	}
	cs.jobs[jobID] = job
	cs.saveJobsLocked()
	return true
}

// SetOnFire 注册到点回调（gocron task goroutine 每次命中任务时调用）。
func (cs *CronScheduler) SetOnFire(fn func(CronJob)) {
	cs.lock.Lock()
	cs.onFire = fn
	cs.lock.Unlock()
}

// SetOnCancel 注册任务删除回调（Cancel 删除任务后在锁外同步调用）。
func (cs *CronScheduler) SetOnCancel(fn func(jobID string)) {
	cs.lock.Lock()
	cs.onCancel = fn
	cs.lock.Unlock()
}

// MarkJobRun 记录一次运行结果：更新 LastRun/RunCount/连续失败计数。
// outcome 决定熔断行为：
//   - RunFailure：连续失败 +1，达到 FuseThreshold 自动置 Paused（原因 fuse）
//     并从活跃调度注销（定义保留，SetPaused(false) 可恢复）
//   - RunSuccess：连续失败清零
//   - RunNeutral：人为取消等中性结果，只累计运行次数，既不增也不清零
//
// 把「取消运行」算作失败会让用户点几次取消后定时任务被自动停用，
// 且 Paused 会落盘、重启仍在，表现为「任务莫名其妙被关掉」。
// 运行状态随任务定义一起持久化。
func (cs *CronScheduler) MarkJobRun(id string, outcome RunOutcome) {
	cs.lock.Lock()
	defer cs.lock.Unlock()
	j, ok := cs.jobs[id]
	if !ok {
		return // 任务已删除：状态无处可写
	}
	j.RunCount++
	switch outcome {
	case RunSuccess:
		j.ConsecFail = 0
	case RunFailure:
		j.ConsecFail++
		if j.ConsecFail >= FuseThreshold {
			j.Paused = true
			j.PauseReason = "fuse"
			cs.unregisterLocked(id)
			slog.Warn("cron: fuse tripped, auto-paused", "job", id, "consecFail", j.ConsecFail)
		}
	}
	cs.jobs[id] = j
	cs.saveJobsLocked()
}

// GetJob 返回指定任务（含运行状态）。
func (cs *CronScheduler) GetJob(id string) (CronJob, bool) {
	cs.lock.Lock()
	defer cs.lock.Unlock()
	j, ok := cs.jobs[id]
	return j, ok
}
