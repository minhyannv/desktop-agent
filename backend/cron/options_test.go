package cron

import (
	"testing"
	"time"
)

// 面板/工具创建任务后，定义、运行统计与编辑都真正落盘。
func TestScheduleAndReschedule(t *testing.T) {
	dir := t.TempDir()
	cs := NewCronScheduler(dir)

	job, err := cs.Schedule(recurringSpec("0 9 * * *", "检查项目"))
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	got, ok := cs.GetJob(job.ID)
	if !ok {
		t.Fatal("创建后查不到任务")
	}
	if got.Kind != KindRecurring || got.Cron != "0 9 * * *" || got.Prompt != "检查项目" {
		t.Errorf("定义未正确保存 = %+v", got)
	}

	// 改表达式/内容只更新定义，不清运行状态（这里 RunCount 记到 1）
	cs.fire(job.ID, cs.gens[job.ID]) // 模拟一次触发：RunCount → 1
	updated, err := cs.Reschedule(job.ID, recurringSpec("0 18 * * *", "检查进度"))
	if err != nil {
		t.Fatalf("Reschedule 失败: %v", err)
	}
	if updated.ID != job.ID {
		t.Errorf("Reschedule 应保 ID: %s != %s", updated.ID, job.ID)
	}
	got, _ = cs.GetJob(job.ID)
	if got.Cron != "0 18 * * *" || got.Prompt != "检查进度" || got.Kind != KindRecurring {
		t.Errorf("编辑后 = %+v", got)
	}
	if got.RunCount != 1 {
		t.Errorf("编辑不应清掉运行统计，RunCount = %d", got.RunCount)
	}
	if _, err := cs.Reschedule("not-exist", recurringSpec("* * * * *", "x")); err == nil {
		t.Error("编辑不存在的任务应返回错误")
	}
	if _, err := cs.Reschedule(job.ID, recurringSpec("bad-expr", "x")); err == nil {
		t.Error("非法表达式应返回错误")
	}

	// 重新加载：编辑后的定义随任务持久化
	reloaded := NewCronScheduler(dir)
	rj, ok := reloaded.GetJob(job.ID)
	if !ok || rj.Cron != "0 18 * * *" || rj.Kind != KindRecurring {
		t.Errorf("重启后 = %+v ok=%v", rj, ok)
	}
}

// Jobs() 快照为活跃任务填充下次触发时刻；停用任务为零值。
func TestJobsNextRun(t *testing.T) {
	cs := NewCronScheduler(t.TempDir())
	job, err := cs.Schedule(recurringSpec("0 9 * * *", "每天"))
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
	// 每日 09:00 的下次触发：粗校验即可
	if h := jobs[0].NextRun.Hour(); h != 9 || jobs[0].NextRun.Minute() != 0 {
		t.Errorf("NextRun 应落在 09:00: %v", jobs[0].NextRun)
	}
}

// 调度定义校验：非法表达式、过去的时刻、缺失时刻都被拒绝。
func TestScheduleValidation(t *testing.T) {
	cs := NewCronScheduler(t.TempDir())
	if _, err := cs.Schedule(recurringSpec("bad-expr", "x")); err == nil {
		t.Error("非法 cron 表达式应返回错误")
	}
	if _, err := cs.Schedule(JobSpec{Kind: KindOnce, OnceAt: time.Now().Add(-time.Hour), Prompt: "过去"}); err == nil {
		t.Error("过去的执行时刻应返回错误")
	}
	if _, err := cs.Schedule(JobSpec{Kind: KindOnce, Prompt: "没时刻"}); err == nil {
		t.Error("一次性任务缺少执行时刻应返回错误")
	}
	if _, err := cs.Schedule(JobSpec{Kind: "unknown", Prompt: "x"}); err == nil {
		t.Error("未知任务类型应返回错误")
	}
}
