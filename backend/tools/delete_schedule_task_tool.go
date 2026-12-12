package tools

// delete_schedule_task 工具：按 ID 永久删除定时任务。
// 任务定义与调度在 cron 包，本文件只是工具入口。

import (
	"fmt"
	"strings"

	"desktop-agent/backend/cron"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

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
	// schema 声明 job_id 必填：漏传时空 ID 会走到「task not found」，
	// 误导模型以为 ID 失效而非参数缺失，必须在解析层显式拒绝。
	if strings.TrimSpace(a.JobID) == "" {
		return "Error: 'job_id' is required", ToolStatusError
	}
	// 任务不存在返回错误：模型需要知道该 ID 已失效（如任务已被用户在面板删除），
	// 用 list_schedule_tasks 拿最新列表而不是对陈旧 ID 反复重试。
	if !t.scheduler.Delete(a.JobID) {
		return fmt.Sprintf("Error: task %s not found", a.JobID), ToolStatusError
	}
	return fmt.Sprintf("Deleted task %s", a.JobID), ToolStatusSuccess
}
