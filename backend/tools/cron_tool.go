package tools

// Cron 工具：schedule_cron / list_crons / cancel_cron。
// 任务定义与调度在 cron 包，本文件只是工具入口。

import (
	"fmt"
	"strings"

	"desktop-agent/backend/cron"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// scheduleCronParams 是 schedule_cron 的参数。
type scheduleCronParams struct {
	Cron        string `json:"cron"`
	Prompt      string `json:"prompt"`
	Recurring   *bool  `json:"recurring"`
	WaitRunning *bool  `json:"wait_running"`
	TimeoutSec  *int   `json:"timeout_sec"`
	Notify      *bool  `json:"notify"`
	NotifyEmail string `json:"notify_email"`
}

// ScheduleCronTool 实现 schedule_cron 工具。
type ScheduleCronTool struct {
	scheduler *cron.CronScheduler
}

// NewScheduleCronTool 创建 schedule_cron 工具实例。
func NewScheduleCronTool(cs *cron.CronScheduler) *ScheduleCronTool {
	return &ScheduleCronTool{scheduler: cs}
}

// Name 返回工具名称。
func (t *ScheduleCronTool) Name() string { return "schedule_cron" }

// scheduleCronToolDescription 是 schedule_cron 工具的人类可读描述，Definition 与 Description 共用。
const scheduleCronToolDescription = "Schedule a cron job that fires a prompt at specified times. All jobs persist across restarts."

// Description 返回工具的人类可读描述。
func (t *ScheduleCronTool) Description() string {
	return scheduleCronToolDescription
}

// Definition 返回工具的 JSON Schema 定义。
func (t *ScheduleCronTool) Definition() openai.ChatCompletionToolUnionParam {
	return openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
		Name:        "schedule_cron",
		Description: openai.String(scheduleCronToolDescription),
		Parameters: shared.FunctionParameters{
			"type": "object",
			"properties": map[string]any{
				"cron":         map[string]string{"type": "string", "description": "5-field cron expression (minute hour day month weekday)"},
				"prompt":       map[string]string{"type": "string", "description": "Prompt to inject when the job fires"},
				"recurring":    map[string]string{"type": "boolean", "description": "Optional, defaults to true. Set false only for one-shot reminders (job auto-deletes after firing once); recurring jobs must be cancelled explicitly."},
				"wait_running": map[string]string{"type": "boolean", "description": "Optional, defaults to false. Overlap policy when the previous run is still executing: false = skip this firing (recorded as skipped); true = queue and run after the previous run finishes. Use true only for jobs where every firing must eventually run."},
				"timeout_sec":  map[string]string{"type": "integer", "description": "Optional, per-run timeout in seconds (0 = default 600 seconds)."},
				"notify":       map[string]string{"type": "boolean", "description": "Optional, defaults to false. When true, email the run result to notify_email after each run (requires SMTP configured in Settings)."},
				"notify_email": map[string]string{"type": "string", "description": "Recipient email address for notifications. Required when notify is true."},
			},
			"required": []string{"cron", "prompt"},
		},
	})
}

// Execute 执行 schedule_cron 工具。
// recurring 缺省按周期性处理（*bool 区分「未传」与「显式 false」，
// 防止模型省略参数时任务被一次性删除）。
func (t *ScheduleCronTool) Execute(args string) (string, ToolStatus) {
	a, errMsg, errSt := parseToolArgs[scheduleCronParams](args)
	if errSt != ToolStatusSuccess {
		return errMsg, errSt
	}
	// 空 prompt 直接拒绝：空提示注册出的任务到点只会让模型空转，
	// 返回错误让模型带完整参数重试，而不是静默注册一个坏任务
	if strings.TrimSpace(a.Prompt) == "" {
		return "Error: 'prompt' must be a non-empty prompt to run when the job fires", ToolStatusError
	}
	// notify=true 必须带收件人：缺收件人的通知任务永远发不出邮件，
	// 到运行结束用户才发现通知从未生效
	if a.Notify != nil && *a.Notify && strings.TrimSpace(a.NotifyEmail) == "" {
		return "Error: 'notify_email' is required when notify is true", ToolStatusError
	}
	opts := cron.JobOptions{Recurring: true}
	if a.Recurring != nil {
		opts.Recurring = *a.Recurring
	}
	if a.WaitRunning != nil {
		opts.WaitRunning = *a.WaitRunning
	}
	if a.TimeoutSec != nil && *a.TimeoutSec > 0 {
		opts.TimeoutSec = *a.TimeoutSec
	}
	if a.Notify != nil {
		opts.Notify = *a.Notify
	}
	opts.NotifyEmail = a.NotifyEmail
	job, err := t.scheduler.ScheduleWithOptions(a.Cron, a.Prompt, opts)
	if err != nil {
		return fmt.Sprintf("Error: %v", err), ToolStatusError
	}
	return fmt.Sprintf("Scheduled %s: '%s' -> %s", job.ID, a.Cron, a.Prompt), ToolStatusSuccess
}

// ListCronsTool 实现 list_crons 工具。
type ListCronsTool struct {
	scheduler *cron.CronScheduler
}

// NewListCronsTool 创建 list_crons 工具实例。
func NewListCronsTool(cs *cron.CronScheduler) *ListCronsTool {
	return &ListCronsTool{scheduler: cs}
}

// Name 返回工具名称。
func (t *ListCronsTool) Name() string { return "list_crons" }

// listCronsToolDescription 是 list_crons 工具的人类可读描述，Definition 与 Description 共用。
const listCronsToolDescription = "List all scheduled cron jobs."

// Description 返回工具的人类可读描述。
func (t *ListCronsTool) Description() string {
	return listCronsToolDescription
}

// Definition 返回工具的 JSON Schema 定义。
func (t *ListCronsTool) Definition() openai.ChatCompletionToolUnionParam {
	return openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
		Name:        "list_crons",
		Description: openai.String(listCronsToolDescription),
		Parameters: shared.FunctionParameters{
			"type":       "object",
			"properties": map[string]any{},
			"required":   []string{},
		},
	})
}

// Execute 执行 list_crons 工具。
func (t *ListCronsTool) Execute(args string) (string, ToolStatus) {
	return t.scheduler.List(), ToolStatusSuccess
}

// cancelCronParams 是 cancel_cron 的参数。
type cancelCronParams struct {
	JobID string `json:"job_id"`
}

// CancelCronTool 实现 cancel_cron 工具。
type CancelCronTool struct {
	scheduler *cron.CronScheduler
}

// NewCancelCronTool 创建 cancel_cron 工具实例。
func NewCancelCronTool(cs *cron.CronScheduler) *CancelCronTool {
	return &CancelCronTool{scheduler: cs}
}

// Name 返回工具名称。
func (t *CancelCronTool) Name() string { return "cancel_cron" }

// cancelCronToolDescription 是 cancel_cron 工具的人类可读描述，Definition 与 Description 共用。
const cancelCronToolDescription = "Cancel a scheduled cron job by ID."

// Description 返回工具的人类可读描述。
func (t *CancelCronTool) Description() string {
	return cancelCronToolDescription
}

// Definition 返回工具的 JSON Schema 定义。
func (t *CancelCronTool) Definition() openai.ChatCompletionToolUnionParam {
	return openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
		Name:        "cancel_cron",
		Description: openai.String(cancelCronToolDescription),
		Parameters: shared.FunctionParameters{
			"type": "object",
			"properties": map[string]any{
				"job_id": map[string]string{"type": "string", "description": "The cron job ID to cancel"},
			},
			"required": []string{"job_id"},
		},
	})
}

// Execute 执行 cancel_cron 工具。
func (t *CancelCronTool) Execute(args string) (string, ToolStatus) {
	a, errMsg, errSt := parseToolArgs[cancelCronParams](args)
	if errSt != ToolStatusSuccess {
		return errMsg, errSt
	}
	// 任务不存在返回错误：模型需要知道该 ID 已失效（可能一次性任务已触发删除），
	// 用 list_crons 拿最新列表而不是对陈旧 ID 反复重试
	if _, ok := t.scheduler.GetJob(a.JobID); !ok {
		return fmt.Sprintf("Error: job %s not found", a.JobID), ToolStatusError
	}
	return t.scheduler.Cancel(a.JobID), ToolStatusSuccess
}
