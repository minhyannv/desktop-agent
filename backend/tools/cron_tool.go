package tools

// 定时任务工具：schedule_task / list_tasks / cancel_task。
// 任务定义与调度在 cron 包，本文件只是工具入口。

import (
	"fmt"
	"strings"
	"time"

	"desktop-agent/backend/cron"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// scheduleTaskParams 是 schedule_task 的参数。
// 模型只决定「何时 + 跑什么」；通知、超时等执行策略属于全局配置。
type scheduleTaskParams struct {
	Kind   string `json:"kind"`
	At     string `json:"at"`
	Cron   string `json:"cron"`
	Prompt string `json:"prompt"`
}

// ScheduleTaskTool 实现 schedule_task 工具。
type ScheduleTaskTool struct {
	scheduler *cron.CronScheduler
}

// NewScheduleTaskTool 创建 schedule_task 工具实例。
func NewScheduleTaskTool(cs *cron.CronScheduler) *ScheduleTaskTool {
	return &ScheduleTaskTool{scheduler: cs}
}

// Name 返回工具名称。
func (t *ScheduleTaskTool) Name() string { return "schedule_task" }

// scheduleTaskToolDescription 是 schedule_task 工具的人类可读描述。
const scheduleTaskToolDescription = "Schedule a task to run a prompt in the future. Use kind 'once' with an absolute 'at' time for a single reminder, or kind 'recurring' with a 5-field cron expression for repeated runs. Recurring tasks keep firing until cancelled."

// Description 返回工具的人类可读描述。
func (t *ScheduleTaskTool) Description() string {
	return scheduleTaskToolDescription
}

// Definition 返回工具的 JSON Schema 定义。
func (t *ScheduleTaskTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("schedule_task", scheduleTaskToolDescription, shared.FunctionParameters{
		"type": "object",
		"properties": map[string]any{
			"kind":   map[string]any{"type": "string", "enum": []string{"once", "recurring"}, "description": "'once' for a single run at 'at'; 'recurring' for repeated runs defined by 'cron'."},
			"at":     map[string]string{"type": "string", "description": "Required when kind is 'once': absolute local time, e.g. 2026-11-25 22:00."},
			"cron":   map[string]string{"type": "string", "description": "Required when kind is 'recurring': 5-field cron expression (minute hour day month weekday)."},
			"prompt": map[string]string{"type": "string", "description": "Prompt to inject when the task fires."},
		},
		"required": []string{"kind", "prompt"},
	})
}

// parseAtTime 解析一次性任务的绝对时刻：
// 优先 RFC3339（带时区），其次「2006-01-02 15:04」本地时间。
func parseAtTime(s string) (time.Time, error) {
	e := strings.TrimSpace(s)
	if t, err := time.Parse(time.RFC3339, e); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02 15:04", e, time.Local); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("无法解析时刻 %q，请用 2026-11-25 22:00 或 RFC3339 格式", s)
}

// Execute 执行 schedule_task 工具。
func (t *ScheduleTaskTool) Execute(args string) (string, ToolStatus) {
	a, errMsg, errSt := parseToolArgs[scheduleTaskParams](args)
	if errSt != ToolStatusSuccess {
		return errMsg, errSt
	}
	// 空 prompt 直接拒绝：空提示注册出的任务到点只会让模型空转。
	if strings.TrimSpace(a.Prompt) == "" {
		return "Error: 'prompt' must be a non-empty prompt to run when the task fires", ToolStatusError
	}

	spec := cron.JobSpec{Prompt: a.Prompt}
	switch cron.Kind(strings.TrimSpace(a.Kind)) {
	case cron.KindOnce:
		at, err := parseAtTime(a.At)
		if err != nil {
			return "Error: " + err.Error(), ToolStatusError
		}
		spec.Kind = cron.KindOnce
		spec.OnceAt = at
	case cron.KindRecurring:
		if strings.TrimSpace(a.Cron) == "" {
			return "Error: 'cron' is required when kind is 'recurring'", ToolStatusError
		}
		spec.Kind = cron.KindRecurring
		spec.Cron = a.Cron
	default:
		return "Error: 'kind' must be 'once' or 'recurring'", ToolStatusError
	}

	job, err := t.scheduler.Schedule(spec)
	if err != nil {
		return toolError(err)
	}
	if job.Kind == cron.KindOnce {
		return fmt.Sprintf("Scheduled once at %s: %s -> '%s'",
			job.OnceAt.Format("2006-01-02 15:04"), job.ID, job.Prompt), ToolStatusSuccess
	}
	return fmt.Sprintf("Scheduled %s: %s -> '%s'", job.Cron, job.ID, job.Prompt), ToolStatusSuccess
}

// ListTasksTool 实现 list_tasks 工具。
type ListTasksTool struct {
	scheduler *cron.CronScheduler
}

// NewListTasksTool 创建 list_tasks 工具实例。
func NewListTasksTool(cs *cron.CronScheduler) *ListTasksTool {
	return &ListTasksTool{scheduler: cs}
}

// Name 返回工具名称。
func (t *ListTasksTool) Name() string { return "list_tasks" }

// listTasksToolDescription 是 list_tasks 工具的人类可读描述。
const listTasksToolDescription = "List all scheduled tasks with their kind and state, including paused, completed and missed tasks."

// Description 返回工具的人类可读描述。
func (t *ListTasksTool) Description() string {
	return listTasksToolDescription
}

// Definition 返回工具的 JSON Schema 定义。
func (t *ListTasksTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("list_tasks", listTasksToolDescription, shared.FunctionParameters{
		"type":       "object",
		"properties": map[string]any{},
		"required":   []string{},
	})
}

// Execute 执行 list_tasks 工具。
func (t *ListTasksTool) Execute(args string) (string, ToolStatus) {
	return t.scheduler.List(), ToolStatusSuccess
}

// cancelTaskParams 是 cancel_task 的参数。
type cancelTaskParams struct {
	JobID string `json:"job_id"`
}

// CancelTaskTool 实现 cancel_task 工具。
type CancelTaskTool struct {
	scheduler *cron.CronScheduler
}

// NewCancelTaskTool 创建 cancel_task 工具实例。
func NewCancelTaskTool(cs *cron.CronScheduler) *CancelTaskTool {
	return &CancelTaskTool{scheduler: cs}
}

// Name 返回工具名称。
func (t *CancelTaskTool) Name() string { return "cancel_task" }

// cancelTaskToolDescription 是 cancel_task 工具的人类可读描述。
// 只说「ID 从任务列表获得」，不点名 list_tasks，避免该工具被关闭后无法执行。
const cancelTaskToolDescription = "Permanently delete a scheduled task by its ID; a run in progress is aborted. If you do not know the ID, look it up in the scheduled task list first."

// Description 返回工具的人类可读描述。
func (t *CancelTaskTool) Description() string {
	return cancelTaskToolDescription
}

// Definition 返回工具的 JSON Schema 定义。
func (t *CancelTaskTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("cancel_task", cancelTaskToolDescription, shared.FunctionParameters{
		"type": "object",
		"properties": map[string]any{
			"job_id": map[string]string{"type": "string", "description": "The scheduled task ID to cancel"},
		},
		"required": []string{"job_id"},
	})
}

// Execute 执行 cancel_task 工具。
func (t *CancelTaskTool) Execute(args string) (string, ToolStatus) {
	a, errMsg, errSt := parseToolArgs[cancelTaskParams](args)
	if errSt != ToolStatusSuccess {
		return errMsg, errSt
	}
	// 任务不存在返回错误：模型需要知道该 ID 已失效（如任务已被用户在面板删除），
	// 用 list_tasks 拿最新列表而不是对陈旧 ID 反复重试。
	if !t.scheduler.Delete(a.JobID) {
		return fmt.Sprintf("Error: task %s not found", a.JobID), ToolStatusError
	}
	return fmt.Sprintf("Deleted task %s", a.JobID), ToolStatusSuccess
}
