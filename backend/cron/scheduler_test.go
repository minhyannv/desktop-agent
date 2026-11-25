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

	job, err := cs.ScheduleWithOptions("0 9 * * *", "一次性提醒", JobOptions{Recurring: false})
	if err != nil {
		t.Fatalf("创建失败: %v", err)
	}
	if _, active := cs.gjobs[job.ID]; !active {
		t.Fatal("未触发的一次性任务应在活跃调度中")
	}

	fired := ""
	cs.SetOnFire(func(j CronJob) { fired = j.ID })
	// 直接调 fire 模拟到点：绕过 gocron 计时，只验证一次性任务的调度语义
	cs.fire(job.ID)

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
	// List 应标注已触发状态，模型能看到它为何不再运行
	listed := reloaded.List()
	if !strings.Contains(listed, "已触发") {
		t.Errorf("List 应标注已触发: %s", listed)
	}
}

// 停用即从活跃调度注销；启用时按定义重新注册。
func TestSetPausedUnregistersSchedule(t *testing.T) {
	cs := NewCronScheduler(t.TempDir())
	job, err := cs.ScheduleWithOptions("* * * * *", "每分钟", JobOptions{Recurring: true})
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
	if !got.Paused {
		t.Error("停用后定义应保留且 Paused=true")
	}

	if !cs.SetPaused(job.ID, false) {
		t.Fatal("SetPaused(false) 应返回 true")
	}
	if _, active := cs.gjobs[job.ID]; !active {
		t.Error("启用后应重新注册调度")
	}
}

// 熔断（连续失败达阈值）自动停用并从活跃调度注销；定义保留。
func TestFuseUnregistersSchedule(t *testing.T) {
	cs := NewCronScheduler(t.TempDir())
	job, err := cs.ScheduleWithOptions("* * * * *", "熔断", JobOptions{Recurring: true})
	if err != nil {
		t.Fatal(err)
	}

	cs.MarkJobRun(job.ID, RunFailure)
	cs.MarkJobRun(job.ID, RunFailure)
	if _, active := cs.gjobs[job.ID]; !active {
		t.Fatal("两次失败不应提前停调度")
	}

	cs.MarkJobRun(job.ID, RunFailure)
	got, _ := cs.GetJob(job.ID)
	if !got.Paused || got.PauseReason != "fuse" {
		t.Fatalf("第三次失败应熔断: %+v", got)
	}
	if _, active := cs.gjobs[job.ID]; active {
		t.Error("熔断后应从活跃调度注销")
	}

	// 恢复后重新挂调度
	if !cs.SetPaused(job.ID, false) {
		t.Fatal("SetPaused(false) 应返回 true")
	}
	if _, active := cs.gjobs[job.ID]; !active {
		t.Error("熔断恢复后应重新注册调度")
	}
}
