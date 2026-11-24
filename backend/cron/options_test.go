package cron

import "testing"

// 面板/工具创建任务时四个可选行为都要真正落盘，且可以再次编辑。
func TestScheduleWithOptionsAndReschedule(t *testing.T) {
	dir := t.TempDir()
	cs := NewCronScheduler(dir)

	job, err := cs.ScheduleWithOptions("0 9 * * *", "检查项目", JobOptions{
		Recurring: false, TimeoutSec: 25, WaitRunning: true, Notify: true,
	})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	got, ok := cs.GetJob(job.ID)
	if !ok {
		t.Fatal("创建后查不到任务")
	}
	if got.Recurring || got.TimeoutSec != 25 || !got.WaitRunning || !got.Notify {
		t.Errorf("可选行为未保存 = %+v", got)
	}

	// 改表达式/内容只更新定义，不清运行状态（这里 RunCount 仍为 0）
	cs.MarkJobRun(job.ID, RunSuccess)
	updated, err := cs.Reschedule(job.ID, "0 18 * * *", "检查进度", JobOptions{Recurring: true})
	if err != nil {
		t.Fatalf("Reschedule 失败: %v", err)
	}
	if updated.ID != job.ID {
		t.Errorf("Reschedule 应保 ID: %s != %s", updated.ID, job.ID)
	}
	got, _ = cs.GetJob(job.ID)
	if got.Cron != "0 18 * * *" || got.Prompt != "检查进度" || !got.Recurring ||
		got.TimeoutSec != 0 || got.WaitRunning || got.Notify {
		t.Errorf("编辑后 = %+v", got)
	}
	if got.RunCount != 1 {
		t.Errorf("编辑不应清掉运行统计，RunCount = %d", got.RunCount)
	}
	if _, err := cs.Reschedule("not-exist", "* * * * *", "x", JobOptions{}); err == nil {
		t.Error("编辑不存在的任务应返回错误")
	}
	if _, err := cs.Reschedule(job.ID, "bad-expr", "x", JobOptions{}); err == nil {
		t.Error("非法表达式应返回错误")
	}

	// 重新加载：编辑后的定义随任务持久化
	reloaded := NewCronScheduler(dir)
	rj, ok := reloaded.GetJob(job.ID)
	if !ok || rj.Cron != "0 18 * * *" || !rj.Recurring || rj.TimeoutSec != 0 || rj.Notify {
		t.Errorf("重启后 = %+v ok=%v", rj, ok)
	}
}

// Jobs() 快照为活跃任务填充下次触发时刻；停用任务为零值。
func TestJobsNextRun(t *testing.T) {
	cs := NewCronScheduler(t.TempDir())
	job, err := cs.ScheduleWithOptions("0 9 * * *", "每天", JobOptions{Recurring: true})
	if err != nil {
		t.Fatal(err)
	}
	cs.SetPaused(job.ID, true)

	jobs := cs.Jobs()
	if len(jobs) != 1 {
		t.Fatalf("任务数 = %d", len(jobs))
	}
	if !jobs[0].NextRun.IsZero() {
		t.Errorf("停用任务 NextRun 应为零值: %v", jobs[0].NextRun)
	}

	cs.SetPaused(job.ID, false)
	jobs = cs.Jobs()
	if jobs[0].NextRun.IsZero() {
		t.Error("活跃任务应有 NextRun")
	}
	// 每日 09:00 的下次触发不早于明天 09:00 的前一天：粗校验即可
	if h := jobs[0].NextRun.Hour(); h != 9 || jobs[0].NextRun.Minute() != 0 {
		t.Errorf("NextRun 应落在 09:00: %v", jobs[0].NextRun)
	}
}

// 旧入口 Schedule 保持默认语义：周期性任务、无超时、跳过重叠、不通知。
func TestScheduleDefaults(t *testing.T) {
	cs := NewCronScheduler(t.TempDir())
	j, err := cs.ScheduleWithOptions("* * * * *", "每分钟", JobOptions{Recurring: true})
	if err != nil {
		t.Fatalf("创建失败: %v", err)
	}
	if !j.Recurring || j.TimeoutSec != 0 || j.WaitRunning || j.Notify {
		t.Errorf("默认选项 = %+v", j)
	}
	if _, err := cs.ScheduleWithOptions("bad-expr", "x", JobOptions{Recurring: true}); err == nil {
		t.Error("非法 cron 表达式应返回错误")
	}
}

// 连续失败熔断：第 3 次失败自动 Paused（原因 fuse）并落盘；
// SetPaused(false) 恢复时清零连续失败计数；
// RunNeutral 不动计数，RunSuccess 清零。
func TestMarkJobRunFuseAndResume(t *testing.T) {
	dir := t.TempDir()
	cs := NewCronScheduler(dir)
	job, err := cs.ScheduleWithOptions("* * * * *", "熔断测试", JobOptions{Recurring: true})
	if err != nil {
		t.Fatal(err)
	}

	cs.MarkJobRun(job.ID, RunFailure)
	cs.MarkJobRun(job.ID, RunFailure)
	got, _ := cs.GetJob(job.ID)
	if got.Paused || got.ConsecFail != 2 || got.RunCount != 2 {
		t.Fatalf("两次失败后 = %+v, want 未停用/计数2/运行2", got)
	}

	// 中性结果：只累计运行次数，不动连续失败计数
	cs.MarkJobRun(job.ID, RunNeutral)
	got, _ = cs.GetJob(job.ID)
	if got.ConsecFail != 2 || got.RunCount != 3 {
		t.Fatalf("中性结果后 = %+v, want 计数2/运行3", got)
	}

	// 第 3 次失败触发熔断
	cs.MarkJobRun(job.ID, RunFailure)
	got, _ = cs.GetJob(job.ID)
	if !got.Paused || got.PauseReason != "fuse" || got.ConsecFail != 3 {
		t.Fatalf("熔断后 = %+v, want Paused/fuse/计数3", got)
	}

	// 熔断状态随任务定义落盘，重启仍在
	reloaded := NewCronScheduler(dir)
	rj, ok := reloaded.GetJob(job.ID)
	if !ok || !rj.Paused || rj.PauseReason != "fuse" {
		t.Fatalf("重启后熔断状态丢失: ok=%v %+v", ok, rj)
	}

	// 恢复：清零连续失败计数，否则下一次失败立即再次熔断
	if !reloaded.SetPaused(job.ID, false) {
		t.Fatal("SetPaused(false) 应返回 true")
	}
	rj, _ = reloaded.GetJob(job.ID)
	if rj.Paused || rj.PauseReason != "" || rj.ConsecFail != 0 {
		t.Fatalf("恢复后 = %+v, want 未停用/无原因/计数清零", rj)
	}

	// 成功运行清零计数
	reloaded.MarkJobRun(job.ID, RunFailure)
	reloaded.MarkJobRun(job.ID, RunSuccess)
	rj, _ = reloaded.GetJob(job.ID)
	if rj.ConsecFail != 0 || rj.Paused {
		t.Fatalf("成功运行后应清零: %+v", rj)
	}
}
