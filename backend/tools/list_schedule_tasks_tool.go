package tools

// list_schedule_tasks 工具：列出全部定时任务（含 kind 与状态）。
// 任务定义与调度在 cron 包，本文件只是工具入口。

import (
	"desktop-agent/backend/cron"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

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
