package cron

import (
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 运行态标记的基本行为：置位 → 快照可见 → 清除 → 快照为空。
// Execute 的「持锁期间配对置位/清除」由逻辑保证，此处覆盖标记本身。
func TestRunnerRunningJobs(t *testing.T) {
	r := &Runner{running: make(map[string]*cronRun)}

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
func TestRunnerCancelRun(t *testing.T) {
	r := &Runner{running: make(map[string]*cronRun)}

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
func TestRunnerRemoveJobWakesQueuedTrigger(t *testing.T) {
	slot := &jobSlot{gate: make(chan struct{}, 1), done: make(chan struct{})}
	r := &Runner{
		slots:   map[string]*jobSlot{"job-1": slot},
		running: map[string]*cronRun{},
	}
	job := CronJob{ID: "job-1", WaitRunning: true}

	// 第一触发持有槽
	if _, ok := r.acquireJobSlot(job); !ok {
		t.Fatal("首次获取执行槽应成功")
	}
	// 以「排队日志」为确定性同步点：acquireJobSlot 排队分支的 slog.Info
	// 一到即证明排队者即将阻塞在 select{gate, done}。固定 sleep 在并行包
	// 测试的高负载下不可靠——排队 goroutine 可能远晚于窗口才被调度。
	// close(done) 是持久状态：即使 RemoveJob 抢在排队者进入 select 前执行，
	// 排队者进入 select 时也立即被唤醒，无竞态窗口。
	queued := make(chan struct{}, 1)
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&signalWriter{ch: queued}, nil)))
	defer slog.SetDefault(prevLogger)

	result := make(chan bool, 1)
	go func() {
		_, ok := r.acquireJobSlot(job)
		result <- ok
	}()
	select {
	case <-queued: // 排队者已进入排队等待
	case <-time.After(5 * time.Second):
		t.Fatal("排队触发未进入等待")
	}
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

// signalWriter 把任意一条日志写入转发为一次性信号（测试同步用）。
type signalWriter struct{ ch chan struct{} }

func (w *signalWriter) Write(p []byte) (int, error) {
	select {
	case w.ch <- struct{}{}:
	default:
	}
	return len(p), nil
}

// 已删除的周期性任务不再发结果邮件/幽灵事件；一次性任务仍须播报。
func TestShouldReportSkipsDeletedRecurringJob(t *testing.T) {
	cs := NewCronScheduler(t.TempDir())
	job, err := cs.ScheduleWithOptions("@hourly", "检查", JobOptions{Recurring: true})
	if err != nil {
		t.Fatal(err)
	}
	r := &Runner{sched: cs}
	if !r.shouldReport(job) {
		t.Error("仍在的周期性任务应播报结果")
	}
	cs.Cancel(job.ID)
	if r.shouldReport(job) {
		t.Error("已删除的周期性任务不应再播报结果")
	}
	oneShot := CronJob{ID: "one-shot", Recurring: false}
	if !r.shouldReport(oneShot) {
		t.Error("一次性任务触发后仍应播报结果")
	}
}

// fakeNotifier 是通知桩，记录调用次数与最后一封邮件内容。
type fakeNotifier struct {
	calls   int
	to      string
	subject string
	body    string
	err     error
}

func (f *fakeNotifier) NotifyResult(to, subject, body string) error {
	f.calls++
	f.to, f.subject, f.body = to, subject, body
	return f.err
}

// 邮件通知仅在 Notify 开启且收件人非空时发出，内容含任务提示与结果。
func TestNotifyByEmail(t *testing.T) {
	job := CronJob{ID: "cron_test", Prompt: "检查每日构建", Notify: true, NotifyEmail: "me@example.com"}

	t.Run("notify+收件人=发信", func(t *testing.T) {
		fn := &fakeNotifier{}
		r := &Runner{notifier: fn}
		r.notifyByEmail(job, "构建成功", "耗时 3s")
		if fn.calls != 1 {
			t.Fatalf("发信次数 = %d, want 1", fn.calls)
		}
		if fn.to != "me@example.com" {
			t.Errorf("收件人 = %q", fn.to)
		}
		if !strings.Contains(fn.subject, "cron_test") || !strings.Contains(fn.body, "构建成功") ||
			!strings.Contains(fn.body, "检查每日构建") {
			t.Errorf("邮件内容不符：subject=%q body=%q", fn.subject, fn.body)
		}
	})

	t.Run("未开启notify=静默", func(t *testing.T) {
		fn := &fakeNotifier{}
		r := &Runner{notifier: fn}
		j := job
		j.Notify = false
		r.notifyByEmail(j, "结果", "耗时 1s")
		if fn.calls != 0 {
			t.Errorf("未开启 notify 不应发信，calls=%d", fn.calls)
		}
	})

	t.Run("无收件人=静默", func(t *testing.T) {
		fn := &fakeNotifier{}
		r := &Runner{notifier: fn}
		j := job
		j.NotifyEmail = "  "
		r.notifyByEmail(j, "结果", "耗时 1s")
		if fn.calls != 0 {
			t.Errorf("无收件人不应发信，calls=%d", fn.calls)
		}
	})

	t.Run("发信失败仅忽略不影响", func(t *testing.T) {
		fn := &fakeNotifier{err: context.DeadlineExceeded}
		r := &Runner{notifier: fn}
		r.notifyByEmail(job, "结果", "耗时 1s") // 不应 panic 或阻塞
		if fn.calls != 1 {
			t.Errorf("应尝试发信一次，calls=%d", fn.calls)
		}
	})

	t.Run("未注入通知端口=静默", func(t *testing.T) {
		r := &Runner{}
		r.notifyByEmail(job, "结果", "耗时 1s") // 不应 panic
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
		{"done→completed", "done", "", nil, nil, CronStatusCompleted, ""},
		{"空turnStatus→completed", "", "", nil, nil, CronStatusCompleted, ""},
		{"手动取消", "cancelled", "", context.Canceled, errCronCancelled, CronStatusCancelled, "已手动取消"},
		{"真超时", "cancelled", "", context.DeadlineExceeded, context.DeadlineExceeded, CronStatusTimeout, "运行超时"},
		{"应用退出", "cancelled", "", context.Canceled, nil, CronStatusCancelled, "应用退出"},
		{"失败带错误文本", "error", "boom happened", nil, nil, CronStatusFailed, "boom happened"},
		{"失败无文本回退状态", "error", "", nil, nil, CronStatusFailed, "error"},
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

// fakeExecutor 是执行端口桩：按 job ID 返回预设结果。
type fakeExecutor struct {
	calls int
	last  CronJob
	res   RunResult
}

func (f *fakeExecutor) RunJob(_ context.Context, job CronJob) RunResult {
	f.calls++
	f.last = job
	return f.res
}

func (f *fakeExecutor) ApplyConfig() {}

// Execute 全流程（fake executor）：completed 结果落运行记录并计熔断成功。
func TestRunnerExecuteCompletes(t *testing.T) {
	dir := t.TempDir()
	cs := NewCronScheduler(dir)
	job, err := cs.ScheduleWithOptions("@hourly", "全流程", JobOptions{Recurring: true})
	if err != nil {
		t.Fatal(err)
	}
	ex := &fakeExecutor{res: RunResult{TurnStatus: "done", FinalText: "一切正常"}}
	r := NewRunner(cs, ex, context.Background(), filepath.Join(dir, "cron-runs"))

	r.Execute(job) // 同步执行（生产由 onFire 的 task goroutine 承载）

	// 执行端口被调用且收到完整任务定义
	if ex.calls != 1 || ex.last.ID != job.ID {
		t.Fatalf("RunJob 调用 = %d 次, last = %s", ex.calls, ex.last.ID)
	}
	// 运行记录落盘：completed + 最终回复
	runs := r.Runs(job.ID)
	if len(runs) != 1 || runs[0].Status != CronStatusCompleted || runs[0].Output != "一切正常" {
		t.Fatalf("运行记录 = %+v", runs)
	}
	// 熔断计数：成功清零 + 运行次数 +1
	got, _ := cs.GetJob(job.ID)
	if got.RunCount != 1 || got.ConsecFail != 0 {
		t.Errorf("熔断口径 = %+v, want RunCount=1 ConsecFail=0", got)
	}
	// 运行态已清：前端不会再看到「运行中」
	if len(r.RunningJobs()) != 0 {
		t.Error("执行完成后运行态应为空")
	}
}

// Execute 全流程：失败结果计入熔断并落 failed 记录。
func TestRunnerExecuteFails(t *testing.T) {
	dir := t.TempDir()
	cs := NewCronScheduler(dir)
	job, err := cs.ScheduleWithOptions("@hourly", "失败", JobOptions{Recurring: true})
	if err != nil {
		t.Fatal(err)
	}
	ex := &fakeExecutor{res: RunResult{TurnStatus: "error", TurnErr: "boom"}}
	r := NewRunner(cs, ex, context.Background(), filepath.Join(dir, "cron-runs"))

	r.Execute(job)

	runs := r.Runs(job.ID)
	if len(runs) != 1 || runs[0].Status != CronStatusFailed || runs[0].Error != "boom" {
		t.Fatalf("运行记录 = %+v", runs)
	}
	got, _ := cs.GetJob(job.ID)
	if got.ConsecFail != 1 {
		t.Errorf("失败应计入熔断, ConsecFail = %d", got.ConsecFail)
	}
}
