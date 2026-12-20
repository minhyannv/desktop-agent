package cron

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// onceSpec 构造一个未来时刻的一次性任务定义。
func onceSpec(prompt string) JobSpec {
	return JobSpec{Kind: KindOnce, OnceAt: time.Now().Add(time.Hour), Prompt: prompt}
}

// recurringSpec 构造周期性任务定义。
func recurringSpec(expr, prompt string) JobSpec {
	return JobSpec{Kind: KindRecurring, Cron: expr, Prompt: prompt}
}

// 执行器拒绝接纳时不得记账：周期任务保持活跃、计数不变；一次性任务
// 也不该被这次「到点」耗掉——否则下次到点（或重启）永远不会再跑。
func TestRejectedFireKeepsJobConsumable(t *testing.T) {
	for _, recurring := range []bool{false, true} {
		dir := t.TempDir()
		cs := NewCronScheduler(dir)
		spec := onceSpec("拒绝接纳")
		if recurring {
			spec = recurringSpec("0 9 * * *", "拒绝接纳")
		}
		job, err := cs.Schedule(spec)
		if err != nil {
			t.Fatal(err)
		}
		called := false
		cs.onFire = func(CronJob) FireHandle {
			called = true
			return FireHandle{Reason: "测试拒绝"}
		}

		cs.fire(job.ID, cs.gens[job.ID])
		if !called {
			t.Fatal("onFire 未派发")
		}
		got, _ := cs.GetJob(job.ID)
		if got.RunCount != 0 || !got.LastRun.IsZero() {
			t.Errorf("recurring=%v 拒绝后不应记账，got RunCount=%d LastRun=%v",
				recurring, got.RunCount, got.LastRun)
		}
		if _, active := cs.gjobs[job.ID]; !active {
			t.Errorf("recurring=%v 拒绝后调度应保留", recurring)
		}

		// 重启后仍注册：拒绝不能让一次性任务永久退役
		reloaded := NewCronScheduler(dir)
		if _, active := reloaded.gjobs[job.ID]; !active {
			t.Errorf("recurring=%v 拒绝后重启应重新注册", recurring)
		}
	}
}

// 同一任务首次被拒、再次被接纳：一次性任务的触发额度只由接纳消耗，拒绝不影响后续触发。
func TestRejectedOneShotCanFireAgain(t *testing.T) {
	cs := NewCronScheduler(t.TempDir())
	job, err := cs.Schedule(onceSpec("重试"))
	if err != nil {
		t.Fatal(err)
	}
	reject := true
	cs.onFire = func(CronJob) FireHandle {
		if reject {
			return FireHandle{Reason: "测试拒绝"}
		}
		return FireHandle{Accepted: true}
	}

	cs.fire(job.ID, cs.gens[job.ID])
	got, _ := cs.GetJob(job.ID)
	if got.RunCount != 0 || !got.LastRun.IsZero() {
		t.Fatalf("第一次拒绝后不应记账: %+v", got)
	}

	reject = false
	cs.fire(job.ID, cs.gens[job.ID])
	got, _ = cs.GetJob(job.ID)
	if got.RunCount != 1 || got.LastRun.IsZero() {
		t.Fatalf("第二次接纳后应记账: %+v", got)
	}
	if _, active := cs.gjobs[job.ID]; active {
		t.Error("一次性任务接纳后应注销调度")
	}
}

// 注销 gocron job 前的迟到触发不得二次消费一次性任务。
func TestConsumedOneShotFireIgnored(t *testing.T) {
	cs := NewCronScheduler(t.TempDir())
	job, err := cs.Schedule(onceSpec("迟到"))
	if err != nil {
		t.Fatal(err)
	}
	cs.onFire = func(CronJob) FireHandle { return FireHandle{Accepted: true} }

	cs.fire(job.ID, cs.gens[job.ID])
	cs.fire(job.ID, cs.gens[job.ID])
	got, _ := cs.GetJob(job.ID)
	if got.RunCount != 1 {
		t.Errorf("重复触发后 RunCount = %d, want 1", got.RunCount)
	}
}

// Wait 关门后到点触发：一次性任务必须保留，重启后仍能注册。
func TestClosedRunnerKeepsOneShotJob(t *testing.T) {
	dir := t.TempDir()
	cs := NewCronScheduler(dir)
	job, err := cs.Schedule(onceSpec("关门保留"))
	if err != nil {
		t.Fatal(err)
	}
	r := NewRunner(&fakeExecutor{}, context.Background(), filepath.Join(dir, "cron-runs"))
	cs.onFire = r.Fire
	r.Wait(time.Second)

	cs.fire(job.ID, cs.gens[job.ID])
	got, _ := cs.GetJob(job.ID)
	if got.RunCount != 0 || !got.LastRun.IsZero() {
		t.Fatalf("关门拒绝后不应记账: %+v", got)
	}
	reloaded := NewCronScheduler(dir)
	if _, ok := reloaded.GetJob(job.ID); !ok {
		t.Fatal("任务定义丢失")
	}
	if _, active := reloaded.gjobs[job.ID]; !active {
		t.Error("关门拒绝的一次性任务重启后应重新注册")
	}
}

// 同任务正在执行时到点触发被拒，同样不得记账。
func TestReentryFireKeepsJobConsumable(t *testing.T) {
	dir := t.TempDir()
	cs := NewCronScheduler(dir)
	job, err := cs.Schedule(onceSpec("重入"))
	if err != nil {
		t.Fatal(err)
	}
	ex := &blockingExecutor{started: make(chan struct{}), release: make(chan struct{})}
	r := NewRunner(ex, context.Background(), filepath.Join(dir, "cron-runs"))
	cs.onFire = r.Fire

	done := make(chan bool, 1)
	go func() { done <- r.Execute(job) }()
	select {
	case <-ex.started:
	case <-time.After(time.Second):
		t.Fatal("第一次执行未开始")
	}

	cs.fire(job.ID, cs.gens[job.ID])
	got, _ := cs.GetJob(job.ID)
	if got.RunCount != 0 || !got.LastRun.IsZero() {
		t.Errorf("重入拒绝后不应记账: %+v", got)
	}
	if _, active := cs.gjobs[job.ID]; !active {
		t.Error("重入拒绝后调度应保留")
	}

	close(ex.release)
	select {
	case ok := <-done:
		if !ok {
			t.Error("第一次手动执行应获准")
		}
	case <-time.After(time.Second):
		t.Fatal("第一次执行未结束")
	}
}

// 接纳路径：记账、注销一次性调度、真正调用执行器并落运行记录。
func TestAcceptedFireRunsAndConsumesOneShot(t *testing.T) {
	dir := t.TempDir()
	cs := NewCronScheduler(dir)
	job, err := cs.Schedule(onceSpec("接纳"))
	if err != nil {
		t.Fatal(err)
	}
	ex := &fakeExecutor{res: RunResult{TurnStatus: turnDone, FinalText: "完成"}}
	r := NewRunner(ex, context.Background(), filepath.Join(dir, "cron-runs"))
	cs.onFire = r.Fire

	cs.fire(job.ID, cs.gens[job.ID])
	got, _ := cs.GetJob(job.ID)
	if got.RunCount != 1 || got.LastRun.IsZero() {
		t.Fatalf("接纳后应记账: %+v", got)
	}
	if _, active := cs.gjobs[job.ID]; active {
		t.Error("一次性任务接纳后应注销调度")
	}
	if ex.calls != 1 {
		t.Errorf("执行器调用次数 = %d, want 1", ex.calls)
	}
	if recs := r.Runs(job.ID); len(recs) != 1 || recs[0].Status != CronStatusCompleted {
		t.Errorf("运行记录 = %+v, want 一条 completed", recs)
	}
	if running := r.RunningJobs(); len(running) != 0 {
		t.Errorf("执行结束后运行态应清空: %v", running)
	}
}
