package backend

import (
	"strings"

	"desktop-agent/backend/errcode"
)

func (s *System) ListCronJobs() []CronJob { return toCronJobs(s.cron.Jobs()) }

// validateCronWorkspace 校验定时任务显式绑定的工作区存在且非空。
func (s *System) validateCronWorkspace(workspaceID string) error {
	if workspaceID == "" {
		return errcode.New(errcode.ErrNoWorkspaceFound)
	}
	if s.registry == nil {
		return errcode.New(errcode.ErrWorkspaceIsNotInitialized)
	}
	if _, ok := s.registry.Get(workspaceID); !ok {
		return errcode.New(errcode.ErrWorkspaceNotFound)
	}
	return nil
}

// resolveCronModel 解析定时任务本次执行使用的模型：
// 未指定时取当前全局默认模型（默认模型变化后自动跟随）；显式指定时校验已配置且未停用。
func (s *System) resolveCronModel(model string) (string, error) {
	if s.cfg == nil {
		return "", errcode.New(errcode.ErrConfigurationIsNotInitialized)
	}
	info := s.cfg.LLMInfo()
	name := strings.TrimSpace(model)
	if name == "" {
		name = strings.TrimSpace(info.Model)
		if name == "" {
			return "", errcode.New(errcode.ErrScheduledTaskHasNoModel)
		}
	}
	for _, m := range info.Models {
		if strings.TrimSpace(m.Name) == name && !m.Disabled {
			return name, nil
		}
	}
	return "", errcode.Errorf(errcode.ErrScheduledTaskModelDoesNotExistOrIsDisabled, name)
}

// validateCronModel 校验定时任务模型引用：允许留空跟随默认模型，否则必须是可用模型。
func (s *System) validateCronModel(model string) error {
	_, err := s.resolveCronModel(model)
	return err
}

// CreateCronJob 手动创建一个定时任务（调度定义非法时返回错误）。
// 面板与 LLM 工具共用同一套语义；任务必须显式绑定一个工作区。
func (s *System) CreateCronJob(spec JobSpec) (CronJob, error) {
	defer s.bumpStateVersion()
	if err := s.validateCronWorkspace(spec.WorkspaceID); err != nil {
		return CronJob{}, err
	}
	if err := s.validateCronModel(spec.Model); err != nil {
		return CronJob{}, err
	}

	job, err := s.cron.Schedule(fromJobSpec(spec))
	if err != nil {
		s.logger().Warn("cron create failed", "kind", spec.Kind, "error", err)
		return CronJob{}, err
	}
	s.logger().Info("cron created", "id", job.ID, "kind", job.Kind)
	return toCronJob(job), nil
}

// UpdateCronJob 修改已有定时任务的调度定义与内容
// （保任务 ID 与运行统计；落盘持久化）。
// 定义非法或任务不存在返回错误。
func (s *System) UpdateCronJob(id string, spec JobSpec) error {
	defer s.bumpStateVersion()
	if err := s.validateCronWorkspace(spec.WorkspaceID); err != nil {
		return err
	}
	if err := s.validateCronModel(spec.Model); err != nil {
		return err
	}

	if _, err := s.cron.Reschedule(id, fromJobSpec(spec)); err != nil {
		s.logger().Warn("cron update failed", "id", id, "kind", spec.Kind, "error", err)
		return err
	}
	s.logger().Info("cron updated", "id", id, "kind", spec.Kind)
	return nil
}

// DeleteCronJob 删除一个定时任务；任务不存在返回 false。
func (s *System) DeleteCronJob(id string) bool {
	defer s.bumpStateVersion()

	if !s.cron.Delete(id) {
		return false
	}
	s.logger().Info("cron deleted", "id", id)
	return true
}

// CronRuns 返回指定定时任务的运行历史（新的在前；独立会话执行的记录落盘于此）。
func (s *System) CronRuns(jobID string) []CronRunRecord { return s.cronR.Runs(jobID) }

// RunCronNow 手动触发一次定时任务（与到点触发同一执行路径）。
// 返回是否获准执行：任务不存在、已在执行中或执行器已关闭都返回 false，
// 前端据此区分「已触发」与「未触发」，不会把被拒绝的请求显示成已启动。
// 手动运行是额外执行：不改变调度状态与原定时刻，但计入最近运行时间与运行次数。
func (s *System) RunCronNow(jobID string) bool {
	defer s.bumpStateVersion()

	job, ok := s.cron.GetJob(jobID)
	if !ok {
		return false
	}
	accepted, reason := s.cronR.TryStart(job)
	if !accepted {
		s.logger().Info("cron manual run refused", "id", jobID, "reason", reason)
		return false
	}
	s.cron.RecordManualRun(jobID)
	return true
}

// CronRunning 返回正在执行的定时任务 ID 集合（运行态权威来源；
// 落盘记录仅在结束时写入，进行中状态只能经此查询）。
func (s *System) CronRunning() map[string]bool { return s.cronR.RunningJobs() }

// PauseCronJob 设置定时任务的手动启停状态（面板「停用/启用」；落盘持久化）。
func (s *System) PauseCronJob(jobID string, paused bool) bool {
	defer s.bumpStateVersion()

	return s.cron.SetPaused(jobID, paused)
}

// CancelCronRun 取消指定任务正在执行中的运行（面板「取消」按钮）。
func (s *System) CancelCronRun(jobID string) bool {
	defer s.bumpStateVersion()

	return s.cronR.CancelRun(jobID)
}

// ListTools 返回已注册工具的只读快照（名称 + 描述 + 启用状态，按名称排序）。
// 合并共享工具表与仅主 Agent 注册的工具（memory_read/memory_write/ask_user 等），
// 保证设置页能开关全部内置工具。
