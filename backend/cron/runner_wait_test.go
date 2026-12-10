package cron

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

type blockingExecutor struct {
	started chan struct{}
	release chan struct{}
}

func (e *blockingExecutor) RunJob(ctx context.Context, _ CronJob) RunResult {
	close(e.started)
	select {
	case <-e.release:
	case <-ctx.Done():
	}
	return RunResult{TurnStatus: "done"}
}

// Shutdown 必须先停调度、再等待仍在执行的任务；Wait 不能在执行结束前返回。
func TestRunnerWaitBlocksForInFlight(t *testing.T) {
	dir := t.TempDir()
	cs := NewCronScheduler(dir)
	job, err := cs.Schedule(JobSpec{Kind: KindRecurring, Cron: "@hourly", Prompt: "等待测试"})
	if err != nil {
		t.Fatal(err)
	}
	ex := &blockingExecutor{started: make(chan struct{}), release: make(chan struct{})}
	r := NewRunner(ex, context.Background(), filepath.Join(dir, "cron-runs"))

	go r.Execute(job)
	select {
	case <-ex.started:
	case <-time.After(time.Second):
		t.Fatal("任务未开始执行")
	}

	done := make(chan struct{})
	go func() {
		r.Wait(2 * time.Second)
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("执行未结束时 Wait 不应返回")
	case <-time.After(50 * time.Millisecond):
	}

	close(ex.release)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("执行结束后 Wait 应返回")
	}
}

// Wait 关门后，新的手动/调度触发必须被拒绝，不能把任务拉回复活。
func TestRunnerWaitRejectsNewExecution(t *testing.T) {
	dir := t.TempDir()
	cs := NewCronScheduler(dir)
	job, err := cs.Schedule(JobSpec{Kind: KindRecurring, Cron: "@hourly", Prompt: "关门测试"})
	if err != nil {
		t.Fatal(err)
	}
	ex := &fakeExecutor{}
	r := NewRunner(ex, context.Background(), filepath.Join(dir, "cron-runs"))

	r.Wait(time.Second)
	r.Execute(job)

	if ex.calls != 0 {
		t.Fatalf("Wait 后不应再执行任务，实际调用 %d 次", ex.calls)
	}
}
