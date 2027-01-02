package cron

import (
	"strings"
	"testing"
)

// 一次性任务触发后：定义保留（运行统计可查）、LastRun 更新、
// 从活跃调度注销；持久化重启后定义仍在且不复活。
func TestOneShotKeepsDefinitionAfterFire(t *testing.T) {
	dir := t.TempDir()
	cs := NewCronScheduler(dir)

	job, err := cs.Schedule(onceSpec("一次性提醒"))
	if err != nil {
		t.Fatalf("创建失败: %v", err)
	}
	if _, active := cs.gjobs[job.ID]; !active {
		t.Fatal("未触发的一次性任务应在活跃调度中")
	}

	fired := ""
	cs.onFire = func(j CronJob) FireHandle {
		fired = j.ID
		return FireHandle{Accepted: true}
	}
	// 直接调 fire 模拟到点：绕过 gocron 计时，只验证一次性任务的调度语义
	cs.fire(job.ID, cs.gens[job.ID])

	if fired != job.ID {
		t.Fatalf("onFire 未派发: %q", fired)
	}
	got, ok := cs.GetJob(job.ID)
	if !ok {
		t.Fatal("一次性任务触发后定义应保留")
	}
	if got.LastRun.IsZero() {
		t.Error("触发后 LastRun 应更新")
	}
	if got.RunCount != 1 {
		t.Errorf("触发后 RunCount = %d, want 1", got.RunCount)
	}
	if _, active := cs.gjobs[job.ID]; active {
		t.Error("一次性任务触发后应从活跃调度注销")
	}

	// 持久化：重启后定义仍在、不复活调度
	reloaded := NewCronScheduler(dir)
	rj, ok := reloaded.GetJob(job.ID)
	if !ok || rj.LastRun.IsZero() {
		t.Fatalf("重启后定义丢失: ok=%v %+v", ok, rj)
	}
	if _, active := reloaded.gjobs[job.ID]; active {
		t.Error("已触发的一次性任务重启后不应重新注册调度")
	}
	// List 应标注已完成状态，模型能看到它为何不再运行
	listed := reloaded.List()
	if !strings.Contains(listed, "已完成") {
		t.Errorf("List 应标注已触发: %s", listed)
	}
}

// 手动立即运行计入最近运行时间与运行次数，但不改变任务状态、原定时刻与调度注册；
// 已完成的一次性任务补跑后仍保持已完成。
func TestRecordManualRunKeepsScheduleState(t *testing.T) {
	dir := t.TempDir()
	cs := NewCronScheduler(dir)
	job, err := cs.Schedule(onceSpec("手动补跑"))
	if err != nil {
		t.Fatalf("创建失败: %v", err)
	}
	before, _ := cs.GetJob(job.ID)
	cs.RecordManualRun(job.ID)
	got, _ := cs.GetJob(job.ID)
	if got.RunCount != 1 || got.LastRun.IsZero() {
		t.Fatalf("手动运行应更新统计: count=%d last=%v", got.RunCount, got.LastRun)
	}
	if got.State != StateActive || got.OnceAt == nil || !got.OnceAt.Equal(*before.OnceAt) {
		t.Fatalf("手动运行不应改变状态或原定时刻: %+v", got)
	}
	if _, active := cs.gjobs[job.ID]; !active {
		t.Fatal("未到点的一次性任务手动运行后仍应保留调度")
	}

	cs.onFire = func(CronJob) FireHandle { return FireHandle{Accepted: true} }
	cs.fire(job.ID, cs.gens[job.ID])
	completed, _ := cs.GetJob(job.ID)
	if completed.State != StateCompleted || completed.RunCount != 2 {
		t.Fatalf("到点触发后状态/次数不符: %+v", completed)
	}
	cs.RecordManualRun(job.ID)
	afterManual, _ := cs.GetJob(job.ID)
	if afterManual.State != StateCompleted || afterManual.RunCount != 3 {
		t.Fatalf("已完成任务手动补跑应只累计统计并保持终态: %+v", afterManual)
	}
	reloaded := NewCronScheduler(dir)
	reloadedJob, ok := reloaded.GetJob(job.ID)
	if !ok || reloadedJob.RunCount != 3 || reloadedJob.LastRun.IsZero() {
		t.Fatalf("手动运行统计应落盘: ok=%v %+v", ok, reloadedJob)
	}
}

// 停用即从活跃调度注销；启用时按定义重新注册。
func TestSetPausedUnregistersSchedule(t *testing.T) {
	cs := NewCronScheduler(t.TempDir())
	job, err := cs.Schedule(recurringSpec("* * * * *", "每分钟"))
	if err != nil {
		t.Fatal(err)
	}
	if _, active := cs.gjobs[job.ID]; !active {
		t.Fatal("新任务应在活跃调度中")
	}

	if !cs.SetPaused(job.ID, true) {
		t.Fatal("SetPaused(true) 应返回 true")
	}
	if _, active := cs.gjobs[job.ID]; active {
		t.Error("停用后应从活跃调度注销")
	}
	got, _ := cs.GetJob(job.ID)
	if got.State != StatePaused {
		t.Error("停用后定义应保留且 State=paused")
	}

	if !cs.SetPaused(job.ID, false) {
		t.Fatal("SetPaused(false) 应返回 true")
	}
	if _, active := cs.gjobs[job.ID]; !active {
		t.Error("启用后应重新注册调度")
	}
}
