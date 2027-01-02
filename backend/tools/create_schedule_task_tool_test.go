package tools

import (
	"testing"

	"desktop-agent/backend/cron"
)

// create_schedule_task 工具必须绑定工作区：共享实例（未绑定）拒绝创建，带工作区的副本创建的任务携带该工作区。
func TestCreateScheduleTaskToolBindsWorkspace(t *testing.T) {
	cs := cron.NewCronScheduler(t.TempDir())
	args := `{"kind":"recurring","cron":"0 9 * * *","prompt":"早安"}`

	if _, status := NewCreateScheduleTaskTool(cs).Execute(args); status == ToolStatusSuccess {
		t.Fatal("未绑定工作区的工具实例不应创建任务")
	}
	if jobs := cs.Jobs(); len(jobs) != 0 {
		t.Fatalf("拒绝后不应有任务: %+v", jobs)
	}

	tool := NewCreateScheduleTaskTool(cs).WithWorkspace("ws-a")
	if out, status := tool.Execute(args); status != ToolStatusSuccess {
		t.Fatalf("绑定工作区后创建失败: %s", out)
	}
	jobs := cs.Jobs()
	if len(jobs) != 1 || jobs[0].WorkspaceID != "ws-a" || jobs[0].Model != "" {
		t.Fatalf("任务应绑定工作区且不固定模型（跟随默认模型）: %+v", jobs)
	}
}

// Agent 创建任务时不需要也不接受 model：任务保留空模型，执行时动态跟随全局默认模型。
func TestCreateScheduleTaskToolLeavesModelEmpty(t *testing.T) {
	cs := cron.NewCronScheduler(t.TempDir())
	tool := NewCreateScheduleTaskTool(cs).WithWorkspace("ws-a")
	if out, status := tool.Execute(`{"kind":"recurring","cron":"0 9 * * *","prompt":"日报","model":"ignored"}`); status != ToolStatusSuccess {
		t.Fatalf("创建任务失败: %s", out)
	}
	jobs := cs.Jobs()
	if len(jobs) != 1 || jobs[0].Model != "" {
		t.Fatalf("任务不应固定模型: %+v", jobs)
	}
}
