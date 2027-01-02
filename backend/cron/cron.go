package cron

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"desktop-agent/backend/errcode"
	"desktop-agent/backend/fileutil"
	logkit "desktop-agent/backend/logger"
	"desktop-agent/backend/textutil"

	"github.com/go-co-op/gocron/v2"
)

// Kind 是任务的调度类型。
type Kind string

const (
	KindOnce      Kind = "once"      // 一次性：绝对时刻触发一次
	KindRecurring Kind = "recurring" // 周期性：按 cron 表达式重复触发
)

// State 是任务的调度生命周期状态（显式枚举）。
type State string

const (
	StateActive    State = "active"    // 正常参与调度
	StatePaused    State = "paused"    // 手动停用：定义保留，可恢复
	StateCompleted State = "completed" // 一次性任务已触发
	StateMissed    State = "missed"    // 一次性任务到点未执行（如启动时已过期），不补跑
)

// CronJob 表示一个定时调度任务。
type CronJob struct {
	ID          string     `json:"id"`               // 任务唯一标识
	Kind        Kind       `json:"kind"`             // 调度类型：once / recurring
	Cron        string     `json:"cron,omitempty"`   // 周期任务的 cron 表达式（5 字段）
	OnceAt      *time.Time `json:"onceAt,omitempty"` // 一次性任务的绝对执行时刻
	Prompt      string     `json:"prompt"`           // 触发时注入的提示
	Model       string     `json:"model,omitempty"`  // 可选：任务指定模型（空=跟随当前模型）
	WorkspaceID string     `json:"workspaceId"`      // 绑定的工作区 ID（必填）
	State       State      `json:"state"`            // 调度生命周期状态

	// —— 运行统计（随任务定义一起持久化，不参与状态判定）——
	LastRun  time.Time `json:"lastRun,omitempty"` // 最近一次实际运行时间（含手动触发）
	RunCount int       `json:"runCount"`          // 累计运行次数（含手动触发）

	// NextRun 是下次触发时刻，仅快照时计算、不落盘
	// （计划随时可改，落盘值只会在改动后变陈旧）。
	// 非 active 任务为零值。
	NextRun time.Time `json:"-"`
}

// JobSpec 是创建/编辑任务的输入（面板与 create_schedule_task 工具共用）。
// 执行策略（超时）不在此列：它属于全局配置；是否发邮件由任务内容经工具决定。
type JobSpec struct {
	Kind        Kind      // 调度类型
	Cron        string    // Kind=recurring 时的 cron 表达式
	OnceAt      time.Time // Kind=once 时的绝对执行时刻
	Prompt      string    // 触发时注入的提示
	Model       string    // 可选：任务指定模型（空=跟随当前模型）
	WorkspaceID string    // 必填：绑定的工作区 ID
}

// FireHandle 是调度器向执行器申请一次触发的回执。
// Accepted=false 表示执行器拒绝（已关门或同任务执行中）：任务不记账、保留调度待下次重试，Reason 仅供日志。
// Accepted=true 时 start 是已占好名额的启动器，调度器记账后须在锁外调用一次，否则永久占用名额。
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
	gens     map[string]uint64        // 调度代号：每次注册自增，旧回调据此识别自己已过期
	sched    gocron.Scheduler         // gocron 调度器（活跃集的执行层）
	idSeq    uint64                   // 任务 ID 递增序号（lock 内读写，消除随机碰撞）
	jobsPath string                   // 任务定义持久化文件路径（全部任务一律持久化）
	onFire   func(CronJob) FireHandle // 到点准入回调（由 Runner 接管；nil 时只记账）
	onCancel func(jobID string)       // 任务删除回调（Cancel 删除后在锁外调用；执行器用它终止该任务的运行）

	// loadDegraded 表示启动时任务文件读取/解析失败：内存里是「0 个任务」，
	// 此时任何保存都会用空列表覆盖原文件。置位后禁止一切写操作直到 RecoverJobs 成功。
	loadDegraded   bool
	degradedReason string

	log *slog.Logger

	lock sync.Mutex // 保护 jobs、gjobs、idSeq、loadDegraded、onFire 与 onCancel
}

// logger 返回注入的日志器（未注入时回退进程默认日志器）。
func (cs *CronScheduler) logger() *slog.Logger { return logkit.Or(cs.log) }

// NewCronScheduler 创建 cron 调度器并加载持久化任务。
// 加载的任务先注册进 gocron（Start 前入队，Start 时统一激活）。
func NewCronScheduler(workDir string, loggers ...*slog.Logger) *CronScheduler {
	log := logkit.Or(loggers...)
	s, err := gocron.NewScheduler()
	if err != nil {
		// NewScheduler 仅因非法 Option 报错，此处未传 Option。
		// 真发生时调度层不可用，任务定义仍可加载，仅不再触发。
		log.Error("cron: gocron scheduler init failed", "error", err)
	}
	cs := &CronScheduler{
		log:      log,
		jobs:     make(map[string]CronJob),
		gjobs:    make(map[string]gocron.Job),
		gens:     make(map[string]uint64),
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
// 只注册 State=active 的任务：
//   - paused / completed / missed：不注册 —— 定义保留供查看
//
// 注册失败返回错误，由调用方决定回滚（Reschedule）或仅记录日志（loadJobs）。
func (cs *CronScheduler) registerLocked(job CronJob) error {
	if job.State != StateActive {
		return nil
	}
	if cs.sched == nil {
		return fmt.Errorf("cron: scheduler unavailable")
	}
	var def gocron.JobDefinition
	if job.Kind == KindOnce {
		if job.OnceAt == nil {
			return fmt.Errorf("cron: once job %s missing schedule time", job.ID)
		}
		// 一次性任务用绝对时刻注册，错过不会像 cron 表达式那样顺延到明年。
		def = gocron.OneTimeJob(gocron.OneTimeJobStartDateTime(*job.OnceAt))
	} else {
		def = gocron.CronJob(job.Cron, false) // 5 字段表达式，本地时区
	}
	opts := []gocron.JobOption{
		gocron.WithName(job.ID),
		// 上次未结束时跳过本次触发（gocron 内置，不产生 skipped 记录）
		gocron.WithSingletonMode(gocron.LimitModeReschedule),
	}
	// 一次性语义由 fire 在「执行器接纳」后 unregisterLocked 实现，不能交给
	// gocron.WithLimitedRuns(1)：被拒绝的那次也会耗掉唯一额度，任务再也跑不了。
	// 闭包捕获本次注册代号：任务被更新/恢复后重新注册，旧回调到达时因代号不匹配被丢弃。
	cs.gens[job.ID]++
	gen := cs.gens[job.ID]
	gj, err := cs.sched.NewJob(def, gocron.NewTask(func() { cs.fire(job.ID, gen) }), opts...)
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
			cs.logger().Warn("cron: remove scheduled job failed", "job", jobID, "error", err)
		}
		delete(cs.gjobs, jobID)
	}
}

// saveJobsLocked 持久化全部任务到磁盘；失败时返回错误，调用方负责回滚内存与调度状态。
// 调用方必须已持有 cs.lock —— fire 在持锁路径中必须调用本版本，
// 否则会对 sync.Mutex 二次加锁造成自死锁。
func (cs *CronScheduler) saveJobsLocked() error {
	// 加载失败时不得用「0 个任务」覆盖现场：原文件已另行备份，
	// 加载降级期间任何任务变更都只能报错，不能静默清空定义。
	if cs.loadDegraded {
		cs.logger().Error("cron: jobs load degraded, refuse to overwrite file",
			"path", cs.jobsPath, "reason", cs.degradedReason)
		return errcode.New(errcode.ErrTaskFileIsInDegradedStateRepairItAndRestart)
	}
	jobs := make([]CronJob, 0, len(cs.jobs))
	for _, j := range cs.jobs {
		jobs = append(jobs, j)
	}
	data, err := json.MarshalIndent(jobs, "", "  ")
	if err != nil {
		return errcode.Errorf(errcode.ErrFailedToWriteCronFile, err)
	}
	// 任务定义里含用户 prompt，按应用数据走 0600 + 原子写。
	if err := fileutil.WriteFile(cs.jobsPath, data); err != nil {
		cs.logger().Warn("cron: jobs persist failed", "error", err)
		return errcode.Errorf(errcode.ErrFailedToWriteCronFile, err)
	}
	return nil
}

// markJobsDegraded 记录加载降级并阻止后续写盘（调用方不得持有 cs.lock）。
func (cs *CronScheduler) markJobsDegraded(reason string) {
	cs.lock.Lock()
	cs.loadDegraded, cs.degradedReason = true, reason
	cs.lock.Unlock()
	cs.logger().Error("cron: jobs load degraded, refuse to overwrite file", "path", cs.jobsPath, "reason", reason)
}

// LoadDegraded 报告任务文件加载是否降级及原因，供 UI 提示修复。
func (cs *CronScheduler) LoadDegraded() (bool, string) {
	cs.lock.Lock()
	defer cs.lock.Unlock()
	return cs.loadDegraded, cs.degradedReason
}

// RecoverJobs 在用户修复任务文件后重新加载定义并解除降级；
// 文件仍不可读时返回错误且保持降级，绝不清除保护。
// 与启动加载共用 installJobsLocked：旧调度全部注销后重建，过期一次性任务置 missed。
func (cs *CronScheduler) RecoverJobs() error {
	data, err := os.ReadFile(cs.jobsPath)
	if err != nil {
		return err
	}
	var jobs []CronJob
	if err := json.Unmarshal(data, &jobs); err != nil {
		return err
	}
	cs.lock.Lock()
	defer cs.lock.Unlock()
	cs.installJobsLocked(jobs)
	cs.loadDegraded, cs.degradedReason = false, ""
	return cs.saveJobsLocked()
}

// loadJobs 启动时从磁盘加载持久化任务：定义全量恢复，
// 活跃集按定义现值推导（非 active 任务不注册调度）。
// 一次性任务若在停机期间已过执行时刻，置为 missed（不补跑）。
func (cs *CronScheduler) loadJobs() {
	data, err := os.ReadFile(cs.jobsPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return // 首次运行：确实没有任务文件
		}
		cs.markJobsDegraded(fmt.Sprintf("任务文件读取失败（%v）", err))
		return
	}
	var jobs []CronJob
	if err := json.Unmarshal(data, &jobs); err != nil {
		// 保留损坏现场，避免下次保存覆盖；备份同样按应用数据 0600 原子写。
		// 备份失败时降级原因必须点明：原文件是唯一副本。
		if berr := fileutil.WriteFile(cs.jobsPath+".corrupt", data); berr != nil {
			cs.markJobsDegraded(fmt.Sprintf("任务文件解析失败（%v），且原文备份失败（%v）：请手动备份 %s", err, berr, cs.jobsPath))
			return
		}
		cs.markJobsDegraded(fmt.Sprintf("任务文件解析失败（%v），原文已备份为 %s.corrupt", err, cs.jobsPath))
		return
	}

	cs.lock.Lock()
	defer cs.lock.Unlock()
	if missed := cs.installJobsLocked(jobs); missed > 0 {
		if err := cs.saveJobsLocked(); err != nil {
			cs.logger().Warn("cron: failed to persist missed one-shot jobs", "error", err)
		}
		cs.logger().Info("cron: one-shot jobs marked missed", "count", missed)
	}
	if len(jobs) > 0 {
		cs.logger().Info("cron: jobs loaded", "total", len(jobs), "active", len(cs.gjobs))
	}
}

// installJobsLocked 用给定定义全量重建内存任务表与活跃调度（调用方须持 cs.lock）。
// 先注销全部现有调度再重建，保证 RecoverJobs 重复调用幂等、不叠加 gocron 任务。
// 一次性任务已过执行时刻置为 missed 并计入返回值。
func (cs *CronScheduler) installJobsLocked(jobs []CronJob) (missed int) {
	for id := range cs.gjobs {
		cs.unregisterLocked(id)
	}
	cs.jobs = make(map[string]CronJob, len(jobs))
	now := time.Now()
	for _, job := range jobs {
		if job.Kind == KindOnce && job.State == StateActive &&
			job.OnceAt != nil && !job.OnceAt.After(now) {
			job.State = StateMissed
			missed++
		}
		cs.jobs[job.ID] = job
		if err := cs.registerLocked(job); err != nil {
			cs.logger().Warn("cron: register on load failed", "job", job.ID, "error", err)
		}
	}
	return missed
}

// validateSpec 校验调度定义：一次性要求未来时刻，周期性要求合法表达式。
func validateSpec(spec JobSpec) error {
	switch spec.Kind {
	case KindOnce:
		if spec.OnceAt.IsZero() {
			return errcode.Errorf(errcode.ErrOneOffTasksMustSpecifyAnExecutionTime)
		}
		if !spec.OnceAt.After(time.Now()) {
			return errcode.Errorf(errcode.ErrExecutionTimeMustBeLaterThanNow)
		}
	case KindRecurring:
		return validateExpr(spec.Cron)
	default:
		return errcode.Errorf(errcode.ErrUnknownTaskType, spec.Kind)
	}
	return nil
}

// applySpec 把调度定义与内容写入任务定义（新建与编辑共用）。
// ID 与运行统计（LastRun/RunCount）不在其列。
func applySpec(job *CronJob, spec JobSpec) {
	job.Kind = spec.Kind
	job.Prompt = spec.Prompt
	job.Model = strings.TrimSpace(spec.Model)
	job.WorkspaceID = strings.TrimSpace(spec.WorkspaceID)
	job.Cron = ""
	job.OnceAt = nil
	if spec.Kind == KindOnce {
		at := spec.OnceAt
		job.OnceAt = &at
	} else {
		job.Cron = spec.Cron
	}
}

// Schedule 注册一个新任务（面板与 create_schedule_task 工具的注册入口）。
func (cs *CronScheduler) Schedule(spec JobSpec) (CronJob, error) {
	if err := validateSpec(spec); err != nil {
		return CronJob{}, err
	}

	cs.lock.Lock()
	defer cs.lock.Unlock()
	// 任务文件加载降级时禁止新增：落盘会被 saveJobsLocked 拒绝，
	// 若此处仍返回成功，UI 会显示「已创建」但重启后任务消失。
	if cs.loadDegraded {
		return CronJob{}, errcode.Errorf(errcode.ErrFailedToLoadTaskFileAddingTasksIsBlockedToAvoidOverwritingItFixItAndRestart, cs.degradedReason)
	}

	var job CronJob
	applySpec(&job, spec)
	job.State = StateActive
	cs.idSeq++
	job.ID = fmt.Sprintf("cron_%d_%04d", time.Now().Unix(), cs.idSeq)

	// 定义已通过校验；注册失败直接返回错误，不保存定义，
	// 避免列表里出现一个永远不会触发的任务。
	if err := cs.registerLocked(job); err != nil {
		return CronJob{}, err
	}

	cs.jobs[job.ID] = job
	if err := cs.saveJobsLocked(); err != nil {
		delete(cs.jobs, job.ID)
		cs.unregisterLocked(job.ID)
		return CronJob{}, err
	}
	cs.logger().Info("cron: registered", "job", job.ID, "kind", job.Kind, "prompt", textutil.TruncateStr(spec.Prompt, 40))
	return job, nil
}

// Reschedule 原地更新任务的调度定义与内容：
// 任务 ID 不变（运行历史与 UI 状态都跟 ID 走），运行统计（LastRun/RunCount）保留。
// 旧调度计划作废，任务回到 active 并按新定义重新注册。
// 定义非法或任务不存在返回错误。
func (cs *CronScheduler) Reschedule(jobID string, spec JobSpec) (CronJob, error) {
	if err := validateSpec(spec); err != nil {
		return CronJob{}, err
	}

	cs.lock.Lock()
	defer cs.lock.Unlock()
	if cs.loadDegraded {
		return CronJob{}, errcode.Errorf(errcode.ErrFailedToLoadTaskFileModificationsAreBlockedToAvoidOverwritingItFixItAndRestart, cs.degradedReason)
	}
	old, ok := cs.jobs[jobID]
	if !ok {
		return CronJob{}, errcode.Errorf(errcode.ErrJobDoesNotExist, jobID)
	}
	j := old
	applySpec(&j, spec)
	j.State = StateActive
	cs.unregisterLocked(jobID)
	if err := cs.registerLocked(j); err != nil {
		// 新定义注册失败：恢复旧定义并重新挂回调度。否则调度已被注销、
		// 定义仍是旧值，任务会静默停止却继续显示在列表里，直到重启才恢复。
		cs.jobs[jobID] = old
		if rerr := cs.registerLocked(old); rerr != nil {
			cs.logger().Warn("cron: restore old schedule after failed reschedule", "job", jobID, "error", rerr)
		}
		return CronJob{}, err
	}
	cs.jobs[jobID] = j
	if err := cs.saveJobsLocked(); err != nil {
		cs.unregisterLocked(jobID)
		cs.jobs[jobID] = old
		if rerr := cs.registerLocked(old); rerr != nil {
			cs.logger().Warn("cron: restore old schedule after failed save", "job", jobID, "error", rerr)
		}
		return CronJob{}, err
	}
	cs.logger().Info("cron: rescheduled", "job", jobID, "kind", j.Kind)
	return j, nil
}

// Delete 删除 cron 任务（定义删除，活跃调度一并注销），返回是否找到。
// 任务删除后经 onCancel 通知执行器：终止该任务正在执行的运行
// （已派发但尚未拿锁的迟到触发，在 fire 拿锁复查任务存在性时自行丢弃），
// 防止已删任务继续执行并发送结果邮件。
func (cs *CronScheduler) Delete(jobID string) bool {
	cs.lock.Lock()
	if cs.loadDegraded {
		cs.lock.Unlock()
		return false
	}
	job, ok := cs.jobs[jobID]
	if !ok {
		cs.lock.Unlock()
		return false
	}
	delete(cs.jobs, jobID)
	cs.unregisterLocked(jobID)
	if err := cs.saveJobsLocked(); err != nil {
		// 落盘失败：恢复任务定义与活跃调度，不向界面返回成功。
		cs.jobs[jobID] = job
		if job.State == StateActive {
			if rerr := cs.registerLocked(job); rerr != nil {
				cs.logger().Warn("cron: restore schedule after failed delete", "job", jobID, "error", rerr)
			}
		}
		cs.lock.Unlock()
		return false
	}
	onCancel := cs.onCancel
	cs.lock.Unlock()

	// 锁外回调：执行器内部有自身互斥，持锁同步调用有死锁风险
	if onCancel != nil {
		onCancel(jobID)
	}
	cs.logger().Info("cron: deleted", "job", jobID)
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
// 每个副本带 NextRun（下次触发时刻）：非活跃任务为零值。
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
			if j.Kind == KindOnce && j.OnceAt != nil {
				j.NextRun = *j.OnceAt
			} else if j.Kind == KindRecurring {
				if next := nextFireTime(j.Cron, now); !next.IsZero() {
					j.NextRun = next
				}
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
		return "No scheduled tasks. Use create_schedule_task to add one."
	}

	var lines []string
	for _, id := range cs.sortedJobIDsLocked() {
		j := cs.jobs[id]
		schedule := j.Cron
		if j.Kind == KindOnce && j.OnceAt != nil {
			schedule = j.OnceAt.Format("2006-01-02 15:04")
		}
		state := ""
		switch j.State {
		case StatePaused:
			state = " [已停用]"
		case StateCompleted:
			state = " [已完成]"
		case StateMissed:
			state = " [已错过，未执行]"
		case StateActive:
			if j.RunCount > 0 {
				state = fmt.Sprintf(" [已运行 %d 次]", j.RunCount)
			}
		}
		lines = append(lines, fmt.Sprintf("  %s: '%s' -> %s [%s]%s",
			j.ID, schedule, textutil.TruncateStr(j.Prompt, 40), j.Kind, state))
	}
	return strings.Join(lines, "\n")
}

// Start 启动 gocron 调度器：已注册的任务开始计时。
// Stop 停止调度器（优雅退出；幂等，重复调用安全）。
// 已在执行中的任务由 Runner 的 ctx 生命周期管理，此处只停调度。
// 最坏耗时 ≈ 12s（gocron 内部 stopTimeout 10s + 2s）；可与 Runner.Wait
// 并行调用（迟到触发拿已取消的 ctx 立即返回，admission 门防计数竞态）。
func (cs *CronScheduler) Stop() {
	if err := cs.sched.Shutdown(); err != nil {
		cs.logger().Warn("cron: scheduler shutdown", "error", err)
	}
}

// fire 是 gocron 到点回调：先向执行器申请准入，只有被接纳才记账并注销调度。
//
// 准入与记账同处 cs.lock 临界区：删除/停用无法插到两者之间；onFire 只占名额、
// 不跑任务，所以持锁时间很短。真正的执行在解锁后由 handle.Start() 启动。
// gen 是注册时的调度代号：任务被更新/恢复后重新注册，旧调度的迟到回调因代号
// 不匹配直接丢弃，不会误触发新定义。周期性任务被拒绝时保留原调度待下次重试；
// 一次性任务被拒绝时重新挂一个延迟补跑（gocron 的一次性触发不会再来第二次）。
func (cs *CronScheduler) fire(jobID string, gen uint64) {
	cs.lock.Lock()
	j, ok := cs.jobs[jobID]
	if !ok || j.State != StateActive || cs.gens[jobID] != gen {
		// 已删除、已停用、已更新/恢复（旧调度回调），或一次性任务已完成
		cs.lock.Unlock()
		return
	}
	handle := FireHandle{Accepted: true}
	if cs.onFire != nil {
		handle = cs.onFire(j)
	}
	if !handle.Accepted {
		if j.Kind == KindOnce {
			cs.rearmOnceLocked(jobID)
		}
		cs.lock.Unlock()
		cs.logger().Warn("cron: fire rejected, job kept for retry",
			"job", jobID, "reason", handle.Reason)
		return
	}

	j.LastRun = time.Now()
	j.RunCount++
	if j.Kind == KindOnce {
		// 一次性任务接纳即完成，退出调度；定义与运行统计保留。
		j.State = StateCompleted
		cs.unregisterLocked(jobID)
	}
	cs.jobs[jobID] = j
	if err := cs.saveJobsLocked(); err != nil {
		cs.logger().Warn("cron: failed to persist fired job state", "job", jobID, "error", err)
	}
	cs.lock.Unlock()

	cs.logger().Info("cron: fired", "job", jobID, "prompt", textutil.TruncateStr(j.Prompt, 40))
	handle.Start()
}

// onceRetryDelay 是一次性任务被拒后补跑的间隔：拒绝通常来自同一任务正在手动运行
// 或执行器尚未就绪，间隔过短会空转，过长则失效太多。
var onceRetryDelay = 10 * time.Second

// rearmOnceLocked 为被拒绝的一次性任务重新挂一个稍后触发的调度（调用方须持 cs.lock）。
// 定义里的 OnceAt 保持不变（它是用户设定的时刻），只在 gocron 侧用延迟时刻补跑。
func (cs *CronScheduler) rearmOnceLocked(jobID string) {
	j, ok := cs.jobs[jobID]
	if !ok || j.Kind != KindOnce || j.State != StateActive {
		return
	}
	retry := j
	at := time.Now().Add(onceRetryDelay)
	retry.OnceAt = &at
	cs.unregisterLocked(jobID)
	if err := cs.registerLocked(retry); err != nil {
		cs.logger().Warn("cron: rearm once job failed", "job", jobID, "error", err)
	}
}

// SetPaused 设置任务的手动启停状态（面板「停用/启用」按钮）。
// 停用：active → paused，从活跃调度注销；启用：paused → active，按定义重新注册。
// completed / missed 是终态，不参与启停（启用操作对其无效果）。
// 一次性任务若在停用期间已过执行时刻，恢复时直接置为 missed（不补跑）。
// 任务不存在返回 false。落盘持久化，重启保留。
func (cs *CronScheduler) SetPaused(jobID string, paused bool) bool {
	cs.lock.Lock()
	defer cs.lock.Unlock()
	if cs.loadDegraded {
		return false
	}
	job, ok := cs.jobs[jobID]
	if !ok {
		return false
	}
	old := job
	switch {
	case paused:
		if job.State != StateActive {
			return true
		}
		job.State = StatePaused
		cs.unregisterLocked(jobID)
	case job.State != StatePaused:
		return true
	default:
		job.State = StateActive
		if job.Kind == KindOnce && job.OnceAt != nil && !job.OnceAt.After(time.Now()) {
			job.State = StateMissed
		} else if err := cs.registerLocked(job); err != nil {
			// 注册失败回滚为停用：保留 active 会让任务显示已启用却永不触发。
			job.State = StatePaused
			cs.logger().Warn("cron: re-register failed on resume", "job", jobID, "error", err)
		}
	}
	cs.jobs[jobID] = job
	if err := cs.saveJobsLocked(); err != nil {
		// 落盘失败：恢复旧状态与调度，不向界面返回成功。
		cs.unregisterLocked(jobID)
		cs.jobs[jobID] = old
		if old.State == StateActive {
			if rerr := cs.registerLocked(old); rerr != nil {
				cs.logger().Warn("cron: restore schedule after failed pause toggle", "job", jobID, "error", rerr)
			}
		}
		return false
	}
	return true
}

// RecordManualRun 记录一次已获准的手动立即运行：只更新最近运行时间与累计运行次数，
// 不改变任务调度状态、原定执行时刻或启停状态（手动运行是额外执行，不消耗一次性计划）。
// 任务不存在时静默忽略；落盘失败与到点触发一致，仅告警不改回内存统计。
func (cs *CronScheduler) RecordManualRun(jobID string) {
	cs.lock.Lock()
	defer cs.lock.Unlock()
	job, ok := cs.jobs[jobID]
	if !ok {
		return
	}
	job.LastRun = time.Now()
	job.RunCount++
	cs.jobs[jobID] = job
	if err := cs.saveJobsLocked(); err != nil {
		cs.logger().Warn("cron: failed to persist manual run stats", "job", jobID, "error", err)
	}
}

// Start 装配到点准入与任务删除回调并启动调度循环。
// 回调作为启动参数一次性注入，装配后不再变更（无运行期 setter）。
func (cs *CronScheduler) Start(onFire func(CronJob) FireHandle, onCancel func(jobID string)) {
	cs.lock.Lock()
	cs.onFire = onFire
	cs.onCancel = onCancel
	cs.lock.Unlock()
	cs.sched.Start()
	cs.logger().Info("cron: scheduler started")
}

// GetJob 返回指定任务（含运行状态）。
func (cs *CronScheduler) GetJob(id string) (CronJob, bool) {
	cs.lock.Lock()
	defer cs.lock.Unlock()
	j, ok := cs.jobs[id]
	return j, ok
}

// Reload 重新读取持久化任务文件并全量重建内存任务与调度（备份恢复后使用）。
// 读取/解析失败时保持现有内存状态不变并返回错误，不破坏当前调度。
// ValidateJobsJSON 纯校验备份/导入的任务定义 JSON（不读磁盘、不改内存），
// 供备份导入在覆盖 config.json 之前先行验证 cron 段合法性。
func (cs *CronScheduler) ValidateJobsJSON(data []byte) error {
	_, err := parseImportJobs(data)
	return err
}

func parseImportJobs(data []byte) ([]CronJob, error) {
	var jobs []CronJob
	if err := json.Unmarshal(data, &jobs); err != nil {
		return nil, errcode.Errorf(errcode.ErrCronDefinitionsAreNotAValidJsonArray, err)
	}
	seen := make(map[string]bool, len(jobs))
	out := make([]CronJob, 0, len(jobs))
	for _, j := range jobs {
		j.ID = strings.TrimSpace(j.ID)
		if j.ID == "" {
			return nil, errcode.Errorf(errcode.ErrTaskIdIsRequired)
		}
		if seen[j.ID] {
			return nil, errcode.Errorf(errcode.ErrDuplicateTaskId, j.ID)
		}
		seen[j.ID] = true
		if strings.TrimSpace(j.Prompt) == "" {
			return nil, errcode.Errorf(errcode.ErrTaskPromptCannotBeEmpty, j.ID)
		}
		switch j.Kind {
		case KindRecurring:
			if err := validateExpr(j.Cron); err != nil {
				return nil, errcode.Errorf(errcode.ErrTaskHasAnInvalidCronExpression, j.ID, err)
			}
		case KindOnce:
			if j.OnceAt == nil || j.OnceAt.IsZero() {
				return nil, errcode.Errorf(errcode.ErrOneOffTaskIsMissingAnExecutionTime, j.ID)
			}
		default:
			return nil, errcode.Errorf(errcode.ErrTaskHasInvalidType, j.ID, j.Kind)
		}
		switch j.State {
		case StateActive, StatePaused, StateCompleted, StateMissed:
		default:
			return nil, errcode.Errorf(errcode.ErrTaskHasInvalidStatus, j.ID, j.State)
		}
		j.NextRun = time.Time{}
		out = append(out, j)
	}
	return out, nil
}

// ImportJobsData 原子替换定时任务定义：先完整校验 JSON 与每条任务定义，
// 再落盘文件，最后替换内存与 gocron 注册；任一步失败都恢复原文件与旧内存定义，
// 杜绝「导入报错但磁盘已被坏文件覆盖、重启后 cron 降级锁死」。
func (cs *CronScheduler) ImportJobsData(data []byte) error {
	jobs, err := parseImportJobs(data)
	if err != nil {
		return err
	}
	cs.lock.Lock()
	defer cs.lock.Unlock()
	if cs.loadDegraded {
		return errcode.Errorf(errcode.ErrTaskFileIsInDegradedStateRepairItAndRestart)
	}
	if err := fileutil.WriteFile(cs.jobsPath, data); err != nil {
		return errcode.Errorf(errcode.ErrFailedToWriteCronFile, err)
	}
	missed := cs.installJobsLocked(jobs)
	if missed > 0 {
		if err := cs.saveJobsLocked(); err != nil {
			return err
		}
	}
	return nil
}

func (cs *CronScheduler) Reload() error {
	data, err := os.ReadFile(cs.jobsPath)
	if err != nil {
		return err
	}
	var jobs []CronJob
	if err := json.Unmarshal(data, &jobs); err != nil {
		return err
	}
	cs.lock.Lock()
	defer cs.lock.Unlock()
	if cs.loadDegraded {
		return errcode.Errorf(errcode.ErrTaskFileIsInDegradedStateRepairItAndRestart)
	}
	missed := cs.installJobsLocked(jobs)
	if missed > 0 {
		if err := cs.saveJobsLocked(); err != nil {
			return err
		}
	}
	cs.logger().Info("cron: jobs reloaded", "total", len(jobs), "active", len(cs.gjobs))
	return nil
}
