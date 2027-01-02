package tools

import (
	"fmt"
	"strings"
	"time"

	"desktop-agent/backend/cron"
	"desktop-agent/backend/errcode"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// createScheduleTaskParams 是 create_schedule_task 的参数。
// 模型只决定「何时 + 跑什么」；超时等执行策略属于全局配置。
type createScheduleTaskParams struct {
	Kind   string `json:"kind"`
	At     string `json:"at"`
	Cron   string `json:"cron"`
	Prompt string `json:"prompt"`
	Model  string `json:"model,omitempty"`
}

// CreateScheduleTaskTool 实现 create_schedule_task 工具。
type CreateScheduleTaskTool struct {
	scheduler   *cron.CronScheduler
	workspaceID string
}

// NewCreateScheduleTaskTool 创建 create_schedule_task 工具实例。
func NewCreateScheduleTaskTool(cs *cron.CronScheduler) *CreateScheduleTaskTool {
	return &CreateScheduleTaskTool{scheduler: cs}
}

// WithWorkspace 返回绑定指定工作区的副本；共享工具实例本身不被修改，可安全并发使用。
func (t *CreateScheduleTaskTool) WithWorkspace(workspaceID string) *CreateScheduleTaskTool {
	cp := *t
	cp.workspaceID = strings.TrimSpace(workspaceID)
	return &cp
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
			"model":  map[string]string{"type": "string", "description": "Optional configured model name to run this task with; omit to use the current model."},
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
	return time.Time{}, errcode.Errorf(errcode.ErrCannotParseTimeUse202611252200OrRfc3339, s)
}

// Execute 执行 create_schedule_task 工具。
func (t *CreateScheduleTaskTool) Execute(args string) (string, ToolStatus) {
	a, err := parseToolArgs[createScheduleTaskParams](args)
	if err != nil {
		return toolError(err)
	}
	// 定时任务必须显式绑定工作区：工具实例未绑定工作区时拒绝创建，避免任务落回默认工作区。
	if strings.TrimSpace(t.workspaceID) == "" {
		return "Error: create_schedule_task requires a workspace context", ToolStatusError
	}
	// 空 prompt 直接拒绝：空提示注册出的任务到点只会让模型空转。
	if strings.TrimSpace(a.Prompt) == "" {
		return "Error: 'prompt' must be a non-empty prompt to run when the task fires", ToolStatusError
	}

	spec := cron.JobSpec{Prompt: a.Prompt, Model: strings.TrimSpace(a.Model), WorkspaceID: t.workspaceID}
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
