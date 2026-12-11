package tools

// 定时任务工具：create_schedule_task / list_schedule_tasks / delete_schedule_task。
// 任务定义与调度在 cron 包，本文件只是工具入口。

import (
	"fmt"
	"strings"
	"time"

	"desktop-agent/backend/cron"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// createScheduleTaskParams 是 create_schedule_task 的参数。
// 模型只决定「何时 + 跑什么」；通知、超时等执行策略属于全局配置。
type createScheduleTaskParams struct {
	Kind   string `json:"kind"`
	At     string `json:"at"`
	Cron   string `json:"cron"`
	Prompt string `json:"prompt"`
}

// CreateScheduleTaskTool 实现 create_schedule_task 工具。
type CreateScheduleTaskTool struct {
	scheduler *cron.CronScheduler
}

// NewCreateScheduleTaskTool 创建 create_schedule_task 工具实例。
func NewCreateScheduleTaskTool(cs *cron.CronScheduler) *CreateScheduleTaskTool {
	return &CreateScheduleTaskTool{scheduler: cs}
}

// Name 返回工具名称。
func (t *CreateScheduleTaskTool) Name() string { return "create_schedule_task" }

// createScheduleTaskDescription 是 create_schedule_task 工具的人类可读描述。
const createScheduleTaskDescription = "Schedule a task to run a prompt in the future. Use kind 'once' with an absolute 'at' time for a single reminder, or kind 'recurring' with a 5-field cron expression for repeated runs. Recurring tasks keep firing until cancelled."

// Description 返回工具的人类可读描述。
func (t *CreateScheduleTaskTool) Description() string {
	return createScheduleTaskDescription
}

// Definition 返回工具的 JSON Schema 定义。
func (t *CreateScheduleTaskTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("create_schedule_task", createScheduleTaskDescription, shared.FunctionParameters{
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

// Execute 执行 create_schedule_task 工具。
func (t *CreateScheduleTaskTool) Execute(args string) (string, ToolStatus) {
	a, errMsg, errSt := parseToolArgs[createScheduleTaskParams](args)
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

// ListScheduleTasksTool 实现 list_schedule_tasks 工具。
type ListScheduleTasksTool struct {
	scheduler *cron.CronScheduler
}

// NewListScheduleTasksTool 创建 list_schedule_tasks 工具实例。
func NewListScheduleTasksTool(cs *cron.CronScheduler) *ListScheduleTasksTool {
	return &ListScheduleTasksTool{scheduler: cs}
}

// Name 返回工具名称。
func (t *ListScheduleTasksTool) Name() string { return "list_schedule_tasks" }

// listScheduleTasksDescription 是 list_schedule_tasks 工具的人类可读描述。
const listScheduleTasksDescription = "List all scheduled tasks with their kind and state, including paused, completed and missed tasks."

// Description 返回工具的人类可读描述。
func (t *ListScheduleTasksTool) Description() string {
	return listScheduleTasksDescription
}

// Definition 返回工具的 JSON Schema 定义。
func (t *ListScheduleTasksTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("list_schedule_tasks", listScheduleTasksDescription, shared.FunctionParameters{
		"type":       "object",
		"properties": map[string]any{},
		"required":   []string{},
	})
}

// Execute 执行 list_schedule_tasks 工具。
func (t *ListScheduleTasksTool) Execute(args string) (string, ToolStatus) {
	return t.scheduler.List(), ToolStatusSuccess
}

// deleteScheduleTaskParams 是 delete_schedule_task 的参数。
type deleteScheduleTaskParams struct {
	JobID string `json:"job_id"`
}

// DeleteScheduleTaskTool 实现 delete_schedule_task 工具。
type DeleteScheduleTaskTool struct {
	scheduler *cron.CronScheduler
}

// NewDeleteScheduleTaskTool 创建 delete_schedule_task 工具实例。
func NewDeleteScheduleTaskTool(cs *cron.CronScheduler) *DeleteScheduleTaskTool {
	return &DeleteScheduleTaskTool{scheduler: cs}
}

// Name 返回工具名称。
func (t *DeleteScheduleTaskTool) Name() string { return "delete_schedule_task" }

// deleteScheduleTaskDescription 是 delete_schedule_task 工具的人类可读描述。
// 只说「ID 从任务列表获得」，不点名 list_schedule_tasks，避免该工具被关闭后无法执行。
const deleteScheduleTaskDescription = "Permanently delete a scheduled task by its ID; a run in progress is aborted. If you do not know the ID, look it up in the scheduled task list first."

// Description 返回工具的人类可读描述。
func (t *DeleteScheduleTaskTool) Description() string {
	return deleteScheduleTaskDescription
}

// Definition 返回工具的 JSON Schema 定义。
func (t *DeleteScheduleTaskTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("delete_schedule_task", deleteScheduleTaskDescription, shared.FunctionParameters{
		"type": "object",
		"properties": map[string]any{
			"job_id": map[string]string{"type": "string", "description": "The scheduled task ID to delete"},
		},
		"required": []string{"job_id"},
	})
}

// Execute 执行 delete_schedule_task 工具。
func (t *DeleteScheduleTaskTool) Execute(args string) (string, ToolStatus) {
	a, errMsg, errSt := parseToolArgs[deleteScheduleTaskParams](args)
	if errSt != ToolStatusSuccess {
		return errMsg, errSt
	}
	// 任务不存在返回错误：模型需要知道该 ID 已失效（如任务已被用户在面板删除），
	// 用 list_schedule_tasks 拿最新列表而不是对陈旧 ID 反复重试。
	if !t.scheduler.Delete(a.JobID) {
		return fmt.Sprintf("Error: task %s not found", a.JobID), ToolStatusError
	}
	return fmt.Sprintf("Deleted task %s", a.JobID), ToolStatusSuccess
}
