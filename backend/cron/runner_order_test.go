package cron

import (
	"context"
	"testing"
)

type orderCheckSink struct {
	onEnd func(jobID string)
}

func (orderCheckSink) CronFired(string, string) {}
func (s orderCheckSink) CronEnded(jobID, _, _, _ string) {
	if s.onEnd != nil {
		s.onEnd(jobID)
	}
}

// EventCronEnd 发出时运行态必须已经从 RunningJobs 移除（前端按事件版本采信快照的前提）。
func TestCronEndEventEmittedAfterRunningStateReleased(t *testing.T) {
	var r *Runner
	ended := 0
	runningStillTrueAtEnd := false
	sink := orderCheckSink{onEnd: func(jobID string) {
		ended++
		if r.RunningJobs()[jobID] {
			runningStillTrueAtEnd = true
		}
	}}
	r = NewRunner(&fakeExecutor{res: RunResult{TurnStatus: "done", FinalText: "ok"}},
		context.Background(), t.TempDir(), WithEventSink(sink))
	if !r.Execute(CronJob{ID: "j1", Prompt: "hi"}) {
		t.Fatal("Execute 应获准执行")
	}
	if ended != 1 {
		t.Fatalf("CronEnded 应触发一次: %d", ended)
	}
	if runningStillTrueAtEnd {
		t.Error("EventCronEnd 发出时任务仍在 RunningJobs 中")
	}
	if r.RunningJobs()["j1"] {
		t.Error("执行结束后 RunningJobs 仍残留任务")
	}
}
