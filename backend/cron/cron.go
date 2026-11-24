package cron

// Cron 调度器：定时任务注册、匹配、持久化
// CronJob 存储定时任务定义；CronScheduler 封装调度循环和队列管理。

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

	cronlib "github.com/robfig/cron/v3"
)

// CronJob 表示一个定时调度任务。
type CronJob struct {
	ID        string `json:"id"`        // 任务唯一标识
	Cron      string `json:"cron"`      // cron 表达式（5 字段）
	Prompt    string `json:"prompt"`    // 触发时注入的提示
	Recurring bool   `json:"recurring"` // 一次性 vs 周期性：false = 触发一次后自动删除
	//（cron 表达式不含年份，「明天 9 点提醒我」类一次性需求若不删除会在次年同日再次触发）

	// —— 运行状态（由 CronRunner 维护；随任务定义一起持久化）——
	LastRun     time.Time `json:"lastRun,omitempty"`     // 最近一次触发时间
	RunCount    int       `json:"runCount"`              // 累计执行次数
	ConsecFail  int       `json:"consecFail"`            // 连续失败计数（达到阈值自动熔断）
	Paused      bool      `json:"paused"`                // 停用：调度跳过；手动停用与连续失败熔断共用此位
	PauseReason string    `json:"pauseReason,omitempty"` // 停用原因：manual（用户手动）| fuse（连续失败熔断）
	TimeoutSec  int       `json:"timeoutSec"`            // 单次运行超时（秒），0 = 默认 600 秒
	WaitRunning bool      `json:"waitRunning,omitempty"` // 重叠策略：true = 上次未结束时排队等待而非跳过（默认 false，等价 robfig/cron 的 SkipIfStillRunning）
	Notify      bool      `json:"notify"`                // 完成后是否发送邮件通知（默认关闭）
	NotifyEmail string    `json:"notifyEmail,omitempty"` // 邮件通知收件人（Notify 开启时必填）

	// NextRun 是下次触发时刻，仅快照时计算、不落盘（表达式随时可改，
	// 落盘值只会在改表达式后变陈旧）。停用/熔断时为零值。
	NextRun time.Time `json:"-"`
}

// FuseThreshold 是连续「真实失败」触发自动停用的阈值。
// 人为取消、重叠跳过、应用退出导致的中断都不是任务本身出错，
// 绝不能因为用户点了「取消运行」就把周期性任务关掉。
const FuseThreshold = 3

// JobOptions 是定时任务可选行为（新建与编辑共用）。
// 面板与 schedule_cron 工具都通过它设置，避免只有后端字段、没有任何入口。
type JobOptions struct {
	Recurring   bool   // true = 周期性；false = 触发一次后自动删除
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
	jobs      map[string]CronJob          // 已注册的定时任务
	lock      sync.Mutex                  // 保护 jobs、lastFired、scheds、idSeq、onFire 与 onCancel
	lastFired map[string]string           // job_id -> "YYYY-MM-DD HH:MM" 防重复触发
	scheds    map[string]cronlib.Schedule // job_id -> 解析后的调度计划（缓存）
	idSeq     uint64                      // 任务 ID 递增序号（lock 内读写，消除随机碰撞）
	jobsPath  string                      // 任务定义持久化文件路径（全部任务一律持久化）
	onFire    func(CronJob)               // 到点回调（P3 起由 CronRunner 接管；nil 时任务仅记录日志）
	onCancel  func(jobID string)          // 任务删除回调（Cancel 删除后在锁外调用；执行器用它终止该任务的运行）
	stopCh    chan struct{}               // 调度循环停止信号（Stop 关闭；优雅退出）
	stopOnce  sync.Once                   // 保证 stopCh 只被关闭一次
}

// NewCronScheduler 创建 cron 调度器并加载持久化任务。
func NewCronScheduler(workDir string) *CronScheduler {
	cs := &CronScheduler{
		jobs:      make(map[string]CronJob),
		lastFired: make(map[string]string),
		scheds:    make(map[string]cronlib.Schedule),
		jobsPath:  filepath.Join(workDir, ".scheduled_tasks.json"),
		stopCh:    make(chan struct{}),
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

// saveJobs 持久化全部任务到磁盘（加锁版本，供外部调用方使用）。
func (cs *CronScheduler) saveJobs() {
	cs.lock.Lock()
	defer cs.lock.Unlock()
	cs.saveJobsLocked()
}

// saveJobsLocked 持久化全部任务到磁盘。
// 调用方必须已持有 cs.lock —— schedulerLoop 在持锁路径中必须调用本版本，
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

// loadJobs 启动时从磁盘加载持久化任务。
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
		loaded++
	}
	if loaded > 0 {
		slog.Info("cron: jobs loaded", "count", loaded)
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
	cs.lock.Unlock()

	cs.saveJobs()
	slog.Info("cron: registered", "job", job.ID, "cron", cronExpr, "prompt", textutil.TruncateStr(prompt, 40))
	return job, nil
}

// Reschedule 原地更新任务的表达式、内容与可选行为：
// 任务 ID 不变（运行历史、邮件配置与 UI 状态都跟 ID 走），
// 运行状态（LastRun/RunCount/熔断计数）保留。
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
	cs.saveJobsLocked()
	slog.Info("cron: rescheduled", "job", jobID, "cron", cronExpr)
	return j, nil
}

// Cancel 取消 cron 任务。
// 任务删除后经 onCancel 通知执行器：终止该任务正在执行的运行
// （排队中的触发在获得锁后复查任务存在性时自行放弃），
// 防止已删任务继续执行并发送结果邮件。
func (cs *CronScheduler) Cancel(jobID string) string {
	cs.lock.Lock()
	_, found := cs.jobs[jobID]
	if found {
		delete(cs.jobs, jobID)
		delete(cs.scheds, jobID)
		// 防重复触发记录同步清理：任务已删，残留条目会让 map 随历史任务无限增长
		delete(cs.lastFired, jobID)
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
// 每个副本带 NextRun（下次触发时刻）：停用/熔断任务为零值。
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
		if !j.Paused {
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
		if j.Paused {
			if j.PauseReason == "fuse" || (j.PauseReason == "" && j.ConsecFail >= FuseThreshold) {
				state = fmt.Sprintf(" [PAUSED: 连续失败 %d 次自动停用]", j.ConsecFail)
			} else {
				state = " [PAUSED: 手动停用]"
			}
		} else if j.RunCount > 0 {
			state = fmt.Sprintf(" [已运行 %d 次]", j.RunCount)
		}
		lines = append(lines, fmt.Sprintf("  %s: '%s' -> %s [%s]%s",
			j.ID, j.Cron, textutil.TruncateStr(j.Prompt, 40), tag, state))
	}
	return strings.Join(lines, "\n")
}

// StartLoop 启动调度器 goroutine，每秒轮询匹配任务。
func (cs *CronScheduler) StartLoop() {
	go cs.schedulerLoop()
	slog.Info("cron: scheduler loop started")
}

// Stop 请求调度循环退出（优雅退出；幂等，重复调用安全）。
// 已在执行中的任务由 CronRunner 的 ctx 生命周期管理，此处只停调度。
func (cs *CronScheduler) Stop() {
	cs.stopOnce.Do(func() { close(cs.stopCh) })
}

// SetPaused 设置任务的手动启停状态（面板「停用/启用」按钮）。
// 停用的任务调度循环跳过触发；Paused 字段与熔断自动置位共用，恢复即清。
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
	} else {
		job.PauseReason = ""
		job.ConsecFail = 0
	}
	cs.jobs[jobID] = job
	cs.saveJobsLocked()
	return true
}

// schedulerLoop 每秒轮询，命中任务时经 onFire 回调直接派发执行
// （P3 起由 CronRunner 接管；无回调时仅记录日志，不再经过待消费队列）。
// Stop 关闭 stopCh 后本循环退出。
// 单次 tick 的 panic 不得杀死整个循环：调度是常驻服务，goroutine 一死
// 所有定时任务静默停摆到进程重启。tick 内的锁用 defer 释放，panic 不留
// 死锁，下一秒的 tick 正常继续。
func (cs *CronScheduler) schedulerLoop() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-cs.stopCh:
			return
		case <-ticker.C:
		}

		func() {
			defer func() {
				if r := recover(); r != nil {
					slog.Error("cron: scheduler tick panicked", "err", r)
				}
			}()
			cs.tick()
		}()
	}
}

// tick 执行一次调度轮询（持锁段用 defer 解锁：panic 时锁同样释放）。
func (cs *CronScheduler) tick() {
	now := time.Now()
	minuteMarker := now.Format("2006-01-02 15:04")
	windowStart := now.Truncate(time.Minute)

	var fired []CronJob
	var onFire func(CronJob)

	func() {
		cs.lock.Lock()
		defer cs.lock.Unlock()
		onFire = cs.onFire

		var jobs []CronJob
		for _, j := range cs.jobs {
			jobs = append(jobs, j)
		}

		for _, job := range jobs {
			func() {
				defer func() {
					if r := recover(); r != nil {
						slog.Warn("cron: job panicked", "job", job.ID, "err", r)
					}
				}()

				if job.Paused {
					return // 已停用（手动或熔断）：跳过触发（不更新 lastFired，恢复后从下个窗口继续）
				}

				sched, err := cs.scheduleFor(job)
				if err != nil {
					slog.Warn("cron: schedule parse failed", "job", job.ID, "err", err)
					return
				}
				// Next 返回严格晚于入参的下一次触发时刻；
				// 若从上一分钟起点计算得到的下一次触发正是当前分钟起点，则当前分钟命中。
				next := sched.Next(windowStart.Add(-time.Minute))
				if !next.Equal(windowStart) {
					return
				}
				if cs.lastFired[job.ID] == minuteMarker {
					return
				}

				if j, ok := cs.jobs[job.ID]; ok {
					j.LastRun = now
					cs.jobs[job.ID] = j
				}
				cs.lastFired[job.ID] = minuteMarker
				fired = append(fired, job)
				slog.Info("cron: fired", "job", job.ID, "prompt", textutil.TruncateStr(job.Prompt, 40))

				if !job.Recurring {
					// 一次性任务触发后即删除（并在删除前落盘，防止重启复活）
					delete(cs.jobs, job.ID)
					delete(cs.scheds, job.ID)
					delete(cs.lastFired, job.ID)
					cs.saveJobsLocked()
				}
			}()
		}
	}()

	// 回调在锁外异步派发：Execute 会回调 MarkJobRun 触碰本锁，
	// 持锁同步调用将死锁；goroutine 也避免慢执行阻塞调度节拍。
	if onFire != nil {
		for _, job := range fired {
			go onFire(job)
		}
	}
}

// SetOnFire 注册到点回调（调度线程每次命中任务时异步调用）。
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
		return // one-shot 已删除或任务被取消：状态无处可写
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
