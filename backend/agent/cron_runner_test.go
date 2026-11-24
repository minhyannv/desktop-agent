package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"desktop-agent/backend/cron"
)

// 运行态标记的基本行为：置位 → 快照可见 → 清除 → 快照为空。
// Execute 的「持锁期间配对置位/清除」由逻辑保证，此处覆盖标记本身。
func TestCronRunnerRunningJobs(t *testing.T) {
	r := &CronRunner{running: make(map[string]*cronRun)}

	r.markRunning("job-1", func(error) {})
	r.markRunning("job-2", func(error) {})
	got := r.RunningJobs()
	if len(got) != 2 || !got["job-1"] || !got["job-2"] {
		t.Fatalf("RunningJobs() = %v, want job-1 与 job-2 均在运行中", got)
	}

	// 快照为副本：外部修改不得影响内部状态
	got["job-3"] = true
	if r.RunningJobs()["job-3"] {
		t.Error("RunningJobs() 应返回快照副本，外部写入泄漏到内部状态")
	}

	r.clearRunning("job-1")
	r.clearRunning("job-2")
	if got := r.RunningJobs(); len(got) != 0 {
		t.Errorf("清除后 RunningJobs() = %v, want 空", got)
	}
}

// CancelRun：运行中 → 取消传播（cause 标记）+ 返回 true；未运行 → false。
func TestCronRunnerCancelRun(t *testing.T) {
	r := &CronRunner{running: make(map[string]*cronRun)}

	if r.CancelRun("job-x") {
		t.Error("未运行的任务 CancelRun 应返回 false")
	}

	inner, cancel := context.WithCancel(context.Background())
	ctx, cancelCause := context.WithCancelCause(inner)
	r.markRunning("job-1", cancelCause)

	if !r.CancelRun("job-1") {
		t.Error("运行中的任务 CancelRun 应返回 true")
	}
	cancel() // 与 Execute 的 defer cancelTimeout 配对，释放资源

	if ctx.Err() == nil {
		t.Fatal("CancelRun 后 ctx 应已取消")
	}
	if context.Cause(ctx) != errCronCancelled {
		t.Errorf("cause = %v, want errCronCancelled（区分超时与手动取消）", context.Cause(ctx))
	}

	// 取消后 clearRunning（Execute defer 路径）：再次 CancelRun 返回 false
	r.clearRunning("job-1")
	if r.CancelRun("job-1") {
		t.Error("清除运行态后 CancelRun 应返回 false")
	}
}

// 删除任务必须唤醒排队中的触发：排队者拿不到已退役的槽，已删任务不会复活。
func TestCronRunnerRemoveJobWakesQueuedTrigger(t *testing.T) {
	slot := &jobSlot{gate: make(chan struct{}, 1), done: make(chan struct{})}
	r := &CronRunner{
		slots:   map[string]*jobSlot{"job-1": slot},
		running: map[string]*cronRun{},
		agents:  map[string]*Agent{},
	}
	job := cron.CronJob{ID: "job-1", WaitRunning: true}

	// 第一触发持有槽
	if _, _, ok := r.acquireJobSlot(job); !ok {
		t.Fatal("首次获取执行槽应成功")
	}
	result := make(chan bool, 1)
	go func() {
		_, _, ok := r.acquireJobSlot(job)
		result <- ok
	}()
	// 给排队 goroutine 进入 select 的机会；RemoveJob 的 done 关闭会唤醒它
	time.Sleep(20 * time.Millisecond)
	r.RemoveJob("job-1")

	select {
	case ok := <-result:
		if ok {
			t.Error("已删除任务的排队触发不应获得执行槽")
		}
	case <-time.After(time.Second):
		t.Fatal("RemoveJob 未唤醒排队触发")
	}
	r.mu.Lock()
	_, stillRegistered := r.slots["job-1"]
	r.mu.Unlock()
	if stillRegistered {
		t.Error("已删除任务的槽应从 map 移除")
	}
}

// 已删除的周期性任务不再发结果邮件/幽灵事件；一次性任务仍须播报。
func TestShouldReportSkipsDeletedRecurringJob(t *testing.T) {
	cs := cron.NewCronScheduler(t.TempDir())
	job, err := cs.ScheduleWithOptions("@hourly", "检查", cron.JobOptions{Recurring: true})
	if err != nil {
		t.Fatal(err)
	}
	r := &CronRunner{params: Params{Cron: cs}}
	if !r.shouldReport(job) {
		t.Error("仍在的周期性任务应播报结果")
	}
	cs.Cancel(job.ID)
	if r.shouldReport(job) {
		t.Error("已删除的周期性任务不应再播报结果")
	}
	oneShot := cron.CronJob{ID: "one-shot", Recurring: false}
	if !r.shouldReport(oneShot) {
		t.Error("一次性任务由调度器删除后仍应播报结果")
	}
}

// fakeMailer 是发信桩，记录调用次数与最后一封邮件内容。
type fakeMailer struct {
	calls   int
	to      string
	subject string
	body    string
	err     error
}

func (f *fakeMailer) Send(to, subject, body string) error {
	f.calls++
	f.to, f.subject, f.body = to, subject, body
	return f.err
}

// 邮件通知仅在 Notify 开启且收件人非空时发出，内容含任务提示与结果。
func TestNotifyByEmail(t *testing.T) {
	job := cron.CronJob{ID: "cron_test", Prompt: "检查每日构建", Notify: true, NotifyEmail: "me@example.com"}

	t.Run("notify+收件人=发信", func(t *testing.T) {
		fm := &fakeMailer{}
		r := &CronRunner{mailer: fm}
		r.notifyByEmail(job, "构建成功", "耗时 3s")
		if fm.calls != 1 {
			t.Fatalf("发信次数 = %d, want 1", fm.calls)
		}
		if fm.to != "me@example.com" {
			t.Errorf("收件人 = %q", fm.to)
		}
		if !strings.Contains(fm.subject, "cron_test") || !strings.Contains(fm.body, "构建成功") ||
			!strings.Contains(fm.body, "检查每日构建") {
			t.Errorf("邮件内容不符：subject=%q body=%q", fm.subject, fm.body)
		}
	})

	t.Run("未开启notify=静默", func(t *testing.T) {
		fm := &fakeMailer{}
		r := &CronRunner{mailer: fm}
		j := job
		j.Notify = false
		r.notifyByEmail(j, "结果", "耗时 1s")
		if fm.calls != 0 {
			t.Errorf("未开启 notify 不应发信，calls=%d", fm.calls)
		}
	})

	t.Run("无收件人=静默", func(t *testing.T) {
		fm := &fakeMailer{}
		r := &CronRunner{mailer: fm}
		j := job
		j.NotifyEmail = "  "
		r.notifyByEmail(j, "结果", "耗时 1s")
		if fm.calls != 0 {
			t.Errorf("无收件人不应发信，calls=%d", fm.calls)
		}
	})

	t.Run("发信失败仅忽略不影响", func(t *testing.T) {
		fm := &fakeMailer{err: context.DeadlineExceeded}
		r := &CronRunner{mailer: fm}
		r.notifyByEmail(job, "结果", "耗时 1s") // 不应 panic 或阻塞
		if fm.calls != 1 {
			t.Errorf("应尝试发信一次，calls=%d", fm.calls)
		}
	})
}

// classifyCronRun 四种状态边界的表驱动测试：
// completed/cancelled/timeout/failed，含 cause 区分与文案断言。
func TestClassifyCronRun(t *testing.T) {
	const timeout = 5 * time.Minute
	cases := []struct {
		name       string
		turnStatus string
		turnErr    string
		ctxErr     error
		cause      error
		wantStatus string
		wantErrSub string // errText 应包含的子串；空串断言 errText 为空
	}{
		{"done→completed", "done", "", nil, nil, "completed", ""},
		{"空turnStatus→completed", "", "", nil, nil, "completed", ""},
		{"手动取消", "cancelled", "", context.Canceled, errCronCancelled, "cancelled", "已手动取消"},
		{"真超时", "cancelled", "", context.DeadlineExceeded, context.DeadlineExceeded, "timeout", "运行超时"},
		{"应用退出", "cancelled", "", context.Canceled, nil, "cancelled", "应用退出"},
		{"失败带错误文本", "error", "boom happened", nil, nil, "failed", "boom happened"},
		{"失败无文本回退状态", "error", "", nil, nil, "failed", "error"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			status, errText := classifyCronRun(c.turnStatus, c.turnErr, c.ctxErr, c.cause, timeout)
			if status != c.wantStatus {
				t.Errorf("status = %q, want %q", status, c.wantStatus)
			}
			if c.wantErrSub == "" {
				if errText != "" {
					t.Errorf("errText = %q, want 空", errText)
				}
			} else if !strings.Contains(errText, c.wantErrSub) {
				t.Errorf("errText = %q, 应包含 %q", errText, c.wantErrSub)
			}
		})
	}
}
