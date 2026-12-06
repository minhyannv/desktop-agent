package cron

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 运行态标记的基本行为：置位 → 快照可见 → 清除 → 快照为空。
// Execute 的「持锁期间配对置位/清除」由逻辑保证，此处覆盖标记本身。
func TestRunnerRunningJobs(t *testing.T) {
	r := &Runner{running: make(map[string]*cronRun)}

	inner, cancel := context.WithCancel(context.Background())
	_, cancelCause := context.WithCancelCause(inner)
	r.running["job-1"] = &cronRun{cancel: cancelCause}
	r.running["job-2"] = &cronRun{cancel: cancelCause}
	cancel()
	got := r.RunningJobs()
	if len(got) != 2 || !got["job-1"] || !got["job-2"] {
		t.Fatalf("RunningJobs() = %v, want job-1 与 job-2 均在运行中", got)
	}

	// 快照为副本：外部修改不得影响内部状态
	got["job-3"] = true
	if r.RunningJobs()["job-3"] {
		t.Error("RunningJobs() 应返回快照副本，外部写入泄漏到内部状态")
	}

	delete(r.running, "job-1")
	delete(r.running, "job-2")
	if got := r.RunningJobs(); len(got) != 0 {
		t.Errorf("清除后 RunningJobs() = %v, want 空", got)
	}
	cancel() // 与 Execute 的 defer cancelTimeout 配对，释放资源
}

// CancelRun：运行中 → 取消传播（cause 标记）+ 返回 true；未运行 → false。
func TestRunnerCancelRun(t *testing.T) {
	r := &Runner{running: make(map[string]*cronRun)}

	if r.CancelRun("job-x") {
		t.Error("未运行的任务 CancelRun 应返回 false")
	}

	inner, cancel := context.WithCancel(context.Background())
	ctx, cancelCause := context.WithCancelCause(inner)
	r.running["job-1"] = &cronRun{cancel: cancelCause}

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

	// 取消后清除运行态（Execute defer 路径）：再次 CancelRun 返回 false
	delete(r.running, "job-1")
	if r.CancelRun("job-1") {
		t.Error("清除运行态后 CancelRun 应返回 false")
	}
}

// 已删除的周期性任务不再发结果邮件/幽灵事件；一次性任务仍须播报。
func TestShouldReportSkipsDeletedRecurringJob(t *testing.T) {
	cs := NewCronScheduler(t.TempDir())
	job, err := cs.ScheduleWithOptions("@hourly", "检查", JobOptions{Recurring: true})
	if err != nil {
		t.Fatal(err)
	}
	r := &Runner{jobAlive: func(id string) bool { _, ok := cs.GetJob(id); return ok }}
	if !r.shouldReport(job) {
		t.Error("仍在的周期性任务应播报结果")
	}
	cs.Delete(job.ID)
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
		// C4：空状态不再等于成功，按「未记录结局」归档失败。
		{"空turnStatus→failed", "", "", nil, nil, CronStatusFailed, "未记录"},
		// C4：取消原因排在空状态之前，即使执行器没记录结局也照常归档。
		{"空turnStatus不吞手动取消原因", "", "", context.Canceled, errCronCancelled, CronStatusCancelled, "已手动取消"},
		{"手动取消", "cancelled", "", context.Canceled, errCronCancelled, CronStatusCancelled, "已手动取消"},
		{"真超时", "cancelled", "", context.DeadlineExceeded, context.DeadlineExceeded, CronStatusTimeout, "运行超时"},
		{"应用退出", "cancelled", "", context.Canceled, nil, CronStatusCancelled, "应用退出"},
		{"失败带错误文本", "error", "boom happened", nil, nil, CronStatusFailed, "boom happened"},
		{"失败无文本回退状态", "error", "", nil, nil, CronStatusFailed, "error"},
		// C3：被拦截的回合现在带明确的 blocked 状态，不能再按「完成」归档。
		{"被拦截不再按完成归档", "blocked", "敏感词拦截", nil, nil, CronStatusFailed, "敏感词拦截"},
		// C2：max_tokens 不再被取消覆盖成 cancelled，cron 侧如实归档失败。
		{"max_tokens→failed", "max_tokens", "max_tokens: recovery limit reached", nil, nil, CronStatusFailed, "max_tokens"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			status, errText := classifyCronRun(runTermination{
				turnStatus: c.turnStatus,
				turnErr:    c.turnErr,
				ctxErr:     c.ctxErr,
				cause:      c.cause,
				timeout:    timeout,
			})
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

// Execute 全流程（fake executor）：completed 结果落运行记录并计触发。
func TestRunnerExecuteCompletes(t *testing.T) {
	dir := t.TempDir()
	cs := NewCronScheduler(dir)
	job, err := cs.ScheduleWithOptions("@hourly", "全流程", JobOptions{Recurring: true})
	if err != nil {
		t.Fatal(err)
	}
	ex := &fakeExecutor{res: RunResult{TurnStatus: "done", FinalText: "一切正常"}}
	r := NewRunner(ex, context.Background(), filepath.Join(dir, "cron-runs"))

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
	// 运行态已清：前端不会再看到「运行中」
	if len(r.RunningJobs()) != 0 {
		t.Error("执行完成后运行态应为空")
	}
}

// Execute 全流程：失败结果落 failed 记录。
func TestRunnerExecuteFails(t *testing.T) {
	dir := t.TempDir()
	cs := NewCronScheduler(dir)
	job, err := cs.ScheduleWithOptions("@hourly", "失败", JobOptions{Recurring: true})
	if err != nil {
		t.Fatal(err)
	}
	ex := &fakeExecutor{res: RunResult{TurnStatus: "error", TurnErr: "boom"}}
	r := NewRunner(ex, context.Background(), filepath.Join(dir, "cron-runs"))

	r.Execute(job)

	runs := r.Runs(job.ID)
	if len(runs) != 1 || runs[0].Status != CronStatusFailed || runs[0].Error != "boom" {
		t.Fatalf("运行记录 = %+v", runs)
	}
}

// 存量 jsonl 中的损坏行不得占环形名额：写入时过滤掉，读取时干净。
// 坏行夹在中间而非头部/尾部，确保旧实现「按行数截断」会挤掉一条有效记录。
func TestRecordRunDropsCorruptLines(t *testing.T) {
	dir := t.TempDir()
	runsDir := filepath.Join(dir, "cron-runs")
	if err := os.MkdirAll(runsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	const jobID = "job-corrupt"
	path := filepath.Join(runsDir, jobID+".jsonl")

	var lines []string
	for i := 0; i < cronRunsKept-1; i++ {
		b, err := json.Marshal(CronRunRecord{
			JobID: jobID, StartedAt: time.Unix(int64(i), 0),
			Status: CronStatusCompleted, Output: fmt.Sprintf("old-%d", i),
		})
		if err != nil {
			t.Fatal(err)
		}
		if i == cronRunsKept/2 {
			lines = append(lines, "{broken") // 老版本崩溃遗留的半行
		}
		lines = append(lines, string(b))
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	r := NewRunner(&fakeExecutor{}, context.Background(), runsDir)
	r.recordRun(CronRunRecord{
		JobID: jobID, StartedAt: time.Unix(1000, 0),
		Status: CronStatusCompleted, Output: "new",
	})

	runs := r.Runs(jobID)
	if len(runs) != cronRunsKept {
		t.Fatalf("有效运行记录 = %d, want %d（坏行不应占名额）", len(runs), cronRunsKept)
	}
	if got := runs[len(runs)-1].Output; got != "old-0" { // Runs 最新在前
		t.Errorf("最旧的有效记录被挤掉: 最后一条 = %q, want old-0", got)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "{broken") {
		t.Error("损坏行应随整体重写被清理")
	}
}
