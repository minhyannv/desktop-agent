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

	if out, status := NewCreateScheduleTaskTool(cs).WithWorkspace("ws-a").Execute(args); status != ToolStatusSuccess {
		t.Fatalf("绑定工作区后创建失败: %s", out)
	}
	jobs := cs.Jobs()
	if len(jobs) != 1 || jobs[0].WorkspaceID != "ws-a" {
		t.Fatalf("任务未绑定工作区: %+v", jobs)
	}
}
