package cron

// Cron 调度器：定时任务注册、匹配、持久化。
// CronJob 是任务定义（唯一事实源，持久化到 .scheduled_tasks.json）；
// CronScheduler 在定义之上维护活跃调度（gocron v2）：
// 停用/已触发的一次性任务只保留定义、不再计时，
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
)

// CronJob 表示一个定时调度任务。
type CronJob struct {
	ID          string `json:"id"`                    // 任务唯一标识
	Cron        string `json:"cron"`                  // cron 表达式（5 字段）
	Prompt      string `json:"prompt"`                // 触发时注入的提示
	Recurring   bool   `json:"recurring"`             // 一次性 vs 周期性：false = 触发一次后停止调度（定义保留供查看）
	Paused      bool   `json:"paused"`                // 停用：不参与调度（定义保留，SetPaused(false) 恢复）
	TimeoutSec  int    `json:"timeoutSec"`            // 单次运行超时（秒），0 = 默认 600 秒
	Notify      bool   `json:"notify"`                // 完成后是否发送邮件通知（默认关闭）
	NotifyEmail string `json:"notifyEmail,omitempty"` // 邮件通知收件人（Notify 开启时必填）

	// —— 运行状态（由 Runner 维护；随任务定义一起持久化）——
	LastRun  time.Time `json:"lastRun,omitempty"` // 最近一次触发时间；一次性任务非零 = 已触发，不再调度
	RunCount int       `json:"runCount"`          // 累计触发次数

	// NextRun 是下次触发时刻，仅快照时计算、不落盘
	// （表达式随时可改，落盘值只会在改表达式后变陈旧）。
	// 停用/已触发的一次性任务为零值。
	NextRun time.Time `json:"-"`
}

// JobOptions 是定时任务可选行为（新建与编辑共用）。
// 面板与 schedule_cron 工具都通过它设置，避免只有后端字段、没有任何入口。
type JobOptions struct {
	Recurring   bool   // true = 周期性；false = 触发一次后停止调度（定义保留）
	TimeoutSec  int    // 单次运行超时（秒），0 = 默认 600 秒
	Notify      bool   // 运行结束后是否发送邮件通知
	NotifyEmail string // 邮件通知收件人（Notify 开启时必填）
}

// FireHandle 是调度器向执行器申请一次触发的回执。
//
// Accepted=false：执行器拒绝（已关门 / 同任务正在执行），任务不得记账，
// 保留调度让下次到点重试；Reason 只用于日志，模型与用户都看不到。
// Accepted=true：start 是已占好执行名额的启动器，调度器完成记账后
// 必须在锁外调用一次；不调用会永久占用名额。
type FireHandle struct {
	Accepted bool
	Reason   string
	start    func()
}

// Start 启动已准入的执行（只调用一次；拒绝时为空操作）。
func (h FireHandle) Start() {
	if h.start != nil {
		h.start()
	}
}

// CronScheduler 封装 cron 调度器的注册、匹配和到点回调。
type CronScheduler struct {
	jobs     map[string]CronJob       // 任务定义（持久化）：停用/已触发的一次性任务也保留
	gjobs    map[string]gocron.Job    // 活跃调度：job_id -> gocron.Job；停用/已触发时注销
	sched    gocron.Scheduler         // gocron 调度器（活跃集的执行层）
	idSeq    uint64                   // 任务 ID 递增序号（lock 内读写，消除随机碰撞）
	jobsPath string                   // 任务定义持久化文件路径（全部任务一律持久化）
	onFire   func(CronJob) FireHandle // 到点准入回调（由 Runner 接管；nil 时只记账）
	onCancel func(jobID string)       // 任务删除回调（Cancel 删除后在锁外调用；执行器用它终止该任务的运行）

	lock sync.Mutex // 保护 jobs、gjobs、idSeq、onFire 与 onCancel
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
		jobsPath: filepath.Join(workDir, ".scheduled_tasks.json"),
	}
	cs.loadJobs()
	return cs
}

// validateExpr 校验 cron 表达式（由 gocron 内置解析器处理，与注册共用同一套语法）。
func validateExpr(cronExpr string) error {
	return gocron.NewDefaultCron(false).IsValid(cronExpr, time.Local, time.Now())
}

// nextFireTime 计算表达式从 from 起的下次触发时刻；表达式非法返回零值。
func nextFireTime(cronExpr string, from time.Time) time.Time {
	c := gocron.NewDefaultCron(false)
	if err := c.IsValid(cronExpr, time.Local, from); err != nil {
		return time.Time{}
	}
	return c.Next(from)
}

// registerLocked 把任务注册进活跃调度（调用方须持 cs.lock）。
// 只注册「应该触发」的任务：
//   - 停用（手动）：不注册 —— 定义保留，SetPaused(false) 恢复时再注册
//   - 已触发的一次性任务（LastRun 非零）：不注册 —— 定义保留供查看运行统计
//
// 注册失败返回错误，由调用方决定回滚（Reschedule）或仅记录日志（loadJobs）。
func (cs *CronScheduler) registerLocked(job CronJob) error {
	if job.Paused {
		return nil
	}
	if !job.Recurring && !job.LastRun.IsZero() {
		return nil
	}
	if cs.sched == nil {
		return fmt.Errorf("cron: scheduler unavailable")
	}
	def := gocron.CronJob(job.Cron, false) // 5 字段表达式，本地时区
	opts := []gocron.JobOption{
		gocron.WithName(job.ID),
		// 上次未结束时跳过本次触发（gocron 内置，不产生 skipped 记录）
		gocron.WithSingletonMode(gocron.LimitModeReschedule),
	}
	// 一次性语义由 fire 在「执行器接纳」后 unregisterLocked 实现，不能交给
	// gocron.WithLimitedRuns(1)：被拒绝的那次也会耗掉唯一额度，任务再也跑不了。
	gj, err := cs.sched.NewJob(def, gocron.NewTask(cs.fire, job.ID), opts...)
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
		cs.jobs[job.ID] = job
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
// ID 与运行状态（LastRun/RunCount）不在其列：
// 新建时 ID 由 ScheduleWithOptions 生成，编辑时调用方保留原值。
func applyJobOptions(job *CronJob, cronExpr, prompt string, opts JobOptions) {
	job.Cron = cronExpr
	job.Prompt = prompt
	job.Recurring = opts.Recurring
	job.TimeoutSec = opts.TimeoutSec
	job.Notify = opts.Notify
	job.NotifyEmail = strings.TrimSpace(opts.NotifyEmail)
}

// ScheduleWithOptions 注册带有完整可选行为的任务（面板与 schedule_cron 工具的注册入口）。
func (cs *CronScheduler) ScheduleWithOptions(cronExpr, prompt string, opts JobOptions) (CronJob, error) {
	if err := validateExpr(cronExpr); err != nil {
		return CronJob{}, err
	}

	cs.lock.Lock()
	defer cs.lock.Unlock()

	var job CronJob
	applyJobOptions(&job, cronExpr, prompt, opts)
	cs.idSeq++
	job.ID = fmt.Sprintf("cron_%d_%04d", time.Now().Unix(), cs.idSeq)

	// 表达式已通过 validateExpr；注册失败直接返回错误，不保存定义，
	// 避免列表里出现一个永远不会触发的任务。
	if err := cs.registerLocked(job); err != nil {
		return CronJob{}, err
	}

	cs.jobs[job.ID] = job
	cs.saveJobsLocked()
	slog.Info("cron: registered", "job", job.ID, "cron", cronExpr, "prompt", textutil.TruncateStr(prompt, 40))
	return job, nil
}

// Reschedule 原地更新任务的表达式、内容与可选行为：
// 任务 ID 不变（运行历史、邮件配置与 UI 状态都跟 ID 走），
// 运行状态（LastRun/RunCount）保留。
// 旧调度计划随表达式作废，按新定义重新注册。
// 表达式非法或任务不存在返回错误。
func (cs *CronScheduler) Reschedule(jobID, cronExpr, prompt string, opts JobOptions) (CronJob, error) {
	if err := validateExpr(cronExpr); err != nil {
		return CronJob{}, err
	}

	cs.lock.Lock()
	defer cs.lock.Unlock()
	old, ok := cs.jobs[jobID]
	if !ok {
		return CronJob{}, fmt.Errorf("job %s not found", jobID)
	}
	j := old
	applyJobOptions(&j, cronExpr, prompt, opts)
	cs.unregisterLocked(jobID)
	if err := cs.registerLocked(j); err != nil {
		// 新定义注册失败：恢复旧定义并重新挂回调度。否则调度已被注销、
		// 定义仍是旧值，任务会静默停止却继续显示在列表里，直到重启才恢复。
		cs.jobs[jobID] = old
		if rerr := cs.registerLocked(old); rerr != nil {
			slog.Warn("cron: restore old schedule after failed reschedule", "job", jobID, "error", rerr)
		}
		return CronJob{}, err
	}
	cs.jobs[jobID] = j
	cs.saveJobsLocked()
	slog.Info("cron: rescheduled", "job", jobID, "cron", cronExpr)
	return j, nil
}

// Delete 删除 cron 任务（定义删除，活跃调度一并注销），返回是否找到。
// 任务删除后经 onCancel 通知执行器：终止该任务正在执行的运行
// （已派发但尚未拿锁的迟到触发，在 fire 拿锁复查任务存在性时自行丢弃），
// 防止已删任务继续执行并发送结果邮件。
func (cs *CronScheduler) Delete(jobID string) bool {
	cs.lock.Lock()
	_, found := cs.jobs[jobID]
	if found {
		delete(cs.jobs, jobID)
		cs.unregisterLocked(jobID)
	}
	onCancel := cs.onCancel
	cs.lock.Unlock()

	if !found {
		return false
	}
	cs.saveJobs()
	// 锁外回调：执行器内部有自身互斥，持锁同步调用有死锁风险
	if onCancel != nil {
		onCancel(jobID)
	}
	slog.Info("cron: deleted", "job", jobID)
	return true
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
// 每个副本带 NextRun（下次触发时刻）：停用/已触发的一次性任务为零值。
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
		// 活跃任务（在 gocron 调度中）才有下次触发时刻
		if _, active := cs.gjobs[id]; active {
			if next := nextFireTime(j.Cron, now); !next.IsZero() {
				j.NextRun = next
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
			state = " [已停用]"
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
// 已在执行中的任务由 Runner 的 ctx 生命周期管理，此处只停调度。
// 最坏耗时 ≈ 12s（gocron 内部 stopTimeout 10s + 2s）；可与 Runner.Wait
// 并行调用（迟到触发拿已取消的 ctx 立即返回，admission 门防计数竞态）。
func (cs *CronScheduler) Stop() {
	if err := cs.sched.Shutdown(); err != nil {
		slog.Warn("cron: scheduler shutdown", "error", err)
	}
}

// fire 是 gocron 到点回调：先向执行器申请准入，只有被接纳才记账并注销调度。
//
// 准入与记账同处 cs.lock 临界区：删除/停用无法插到两者之间；onFire 只占名额、
// 不跑任务，所以持锁时间很短。真正的执行在解锁后由 handle.Start() 启动。
// 拒绝时任务保持原样，下次到点重试——一次性任务因此不会因关门或重入而静默丢失。
func (cs *CronScheduler) fire(jobID string) {
	cs.lock.Lock()
	j, ok := cs.jobs[jobID]
	if !ok || j.Paused || (!j.Recurring && !j.LastRun.IsZero()) {
		// 已删除、已停用，或一次性任务已记账（注销 gocron job 前的迟到触发）
		cs.lock.Unlock()
		return
	}
	handle := FireHandle{Accepted: true}
	if cs.onFire != nil {
		handle = cs.onFire(j)
	}
	if !handle.Accepted {
		cs.lock.Unlock()
		slog.Warn("cron: fire rejected, job kept for retry",
			"job", jobID, "reason", handle.Reason)
		return
	}

	j.LastRun = time.Now()
	j.RunCount++
	cs.jobs[jobID] = j
	if !j.Recurring {
		cs.unregisterLocked(jobID)
	}
	cs.saveJobsLocked()
	cs.lock.Unlock()

	slog.Info("cron: fired", "job", jobID, "prompt", textutil.TruncateStr(j.Prompt, 40))
	handle.Start()
}

// SetPaused 设置任务的手动启停状态（面板「停用/启用」按钮）。
// 停用即从活跃调度注销（定义保留）；启用时按定义重新注册
// （已触发的一次性任务不会复活，registerLocked 内部跳过）。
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
		cs.unregisterLocked(jobID)
	} else {
		if err := cs.registerLocked(job); err != nil {
			slog.Warn("cron: re-register failed on resume", "job", jobID, "error", err)
		}
	}
	cs.jobs[jobID] = job
	cs.saveJobsLocked()
	return true
}

// SetOnFire 注册到点准入回调（gocron task goroutine 每次命中任务时调用）。
func (cs *CronScheduler) SetOnFire(fn func(CronJob) FireHandle) {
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

// GetJob 返回指定任务（含运行状态）。
func (cs *CronScheduler) GetJob(id string) (CronJob, bool) {
	cs.lock.Lock()
	defer cs.lock.Unlock()
	j, ok := cs.jobs[id]
	return j, ok
}
