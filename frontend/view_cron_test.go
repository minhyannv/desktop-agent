package frontend

import (
	"desktop-agent/backend"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// TestCronScheduleText 覆盖 cronScheduleText 的常见模式转写与安全回退。
func TestCronScheduleText(t *testing.T) {
	cases := []struct {
		expr string
		want string
	}{
		// 描述符。
		{"@yearly", "每年 1 月 1 日 00:00"},
		{"@annually", "每年 1 月 1 日 00:00"},
		{"@monthly", "每月 1 日 00:00"},
		{"@weekly", "每周日 00:00"},
		{"@daily", "每天 00:00"},
		{"@midnight", "每天 00:00"},
		{"@hourly", "每小时整点"},
		{"@every 1h30m", "@every 1h30m"},
		// 频率。
		{"* * * * *", "每分钟"},
		{"*/5 * * * *", "每 5 分钟"},
		{"0 */2 * * *", "每 2 小时"},
		// 每天（含多时间点、前后空格）。
		{"0 9 * * *", "每天 09:00"},
		{"30 8 * * *", "每天 08:30"},
		{"0,30 9,18 * * *", "每天 09:00、09:30、18:00、18:30"},
		{"  0 7 * * *  ", "每天 07:00"},
		// 工作日 / 每周 / 每月。
		{"0 9 * * 1-5", "工作日 09:00"},
		{"0 9 * * MON-FRI", "工作日 09:00"},
		{"0 9 * * 0", "每周日 09:00"},
		{"0 9 * * 1", "每周一 09:00"},
		{"0 9 1 * *", "每月 1 日 09:00"},
		{"0 9 15 * *", "每月 15 日 09:00"},
		// 复杂表达式安全回退（原样返回）。
		{"0 9 * 1,6 *", "0 9 * 1,6 *"},
		{"5-10 8 * * *", "5-10 8 * * *"},
		{"0 9 L * *", "0 9 L * *"},
		{"not a cron", "not a cron"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := cronScheduleText(tc.expr); got != tc.want {
			t.Errorf("cronScheduleText(%q) = %q, want %q", tc.expr, got, tc.want)
		}
	}
}

// TestCronNumList 验证数字列表判定。
func TestCronNumList(t *testing.T) {
	for _, s := range []string{"0", "9", "9,18", "0,30"} {
		if !cronNumList(s) {
			t.Errorf("cronNumList(%q) 应为 true", s)
		}
	}
	for _, s := range []string{"", "*", "*/5", "1-5", "9,", "MON"} {
		if cronNumList(s) {
			t.Errorf("cronNumList(%q) 应为 false", s)
		}
	}
}

// TestCronJobStatusDerivation 覆盖单一状态推导：运行中优先，
// 其余按 State 映射为停用/已完成/已错过/正常调度。
func TestCronJobStatusDerivation(t *testing.T) {
	cases := []struct {
		name    string
		job     backend.CronJob
		running bool
		want    cronJobStatusKind
	}{
		{"正常调度", backend.CronJob{State: backend.CronStateActive}, false, cronStatusActive},
		{"手动停用", backend.CronJob{State: backend.CronStatePaused}, false, cronStatusPaused},
		{"一次性已完成", backend.CronJob{State: backend.CronStateCompleted}, false, cronStatusCompleted},
		{"一次性已错过", backend.CronJob{State: backend.CronStateMissed}, false, cronStatusMissed},
		{"运行中优先于一切", backend.CronJob{State: backend.CronStatePaused}, true, cronStatusRunning},
	}
	for _, tc := range cases {
		if got := cronJobStatus(tc.job, tc.running); got != tc.want {
			t.Errorf("%s: cronJobStatus = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestCronJobActionsDerivation 覆盖操作条推导：运行中可取消、空闲任务均可立即运行
// （含已停用与一次性终态任务，手动运行不改变调度）。
func TestCronJobActionsDerivation(t *testing.T) {
	cases := []struct {
		name    string
		job     backend.CronJob
		running bool
		want    cronJobActionsSet
	}{
		{"空闲活跃", backend.CronJob{State: backend.CronStateActive}, false, cronJobActionsSet{runNow: true}},
		{"运行中活跃", backend.CronJob{State: backend.CronStateActive}, true, cronJobActionsSet{cancelRun: true}},
		{"运行中已停用", backend.CronJob{State: backend.CronStatePaused}, true, cronJobActionsSet{cancelRun: true}},
		{"已停用", backend.CronJob{State: backend.CronStatePaused}, false, cronJobActionsSet{runNow: true}},
		{"一次性已完成仍可补跑", backend.CronJob{State: backend.CronStateCompleted}, false, cronJobActionsSet{runNow: true}},
		{"一次性已错过仍可补跑", backend.CronJob{State: backend.CronStateMissed}, false, cronJobActionsSet{runNow: true}},
	}
	for _, tc := range cases {
		if got := cronJobActions(tc.job, tc.running); got != tc.want {
			t.Errorf("%s: cronJobActions = %+v, want %+v", tc.name, got, tc.want)
		}
	}
	for _, tc := range []struct {
		name string
		job  backend.CronJob
		want bool
	}{
		{"活跃可切换", backend.CronJob{State: backend.CronStateActive}, true},
		{"停用可切换", backend.CronJob{State: backend.CronStatePaused}, true},
		{"已完成不可切换", backend.CronJob{State: backend.CronStateCompleted}, false},
		{"已错过不可切换", backend.CronJob{State: backend.CronStateMissed}, false},
	} {
		if got := cronJobCanToggle(tc.job); got != tc.want {
			t.Errorf("%s: cronJobCanToggle = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestCronToggleSwitchPersists 启停使用开关：拨动后立即落盘并切换本地状态，
// 不再渲染独立「启用/停用」文字按钮。
func TestCronToggleSwitchPersists(t *testing.T) {
	app, fake := newTestApp("cron")
	app.cron.jobs = []backend.CronJob{{
		ID: "j1", Kind: backend.CronKindRecurring, Cron: "0 9 * * *",
		Prompt: "总结昨天的进展", State: backend.CronStateActive, WorkspaceID: "ws-1",
	}}
	tt := ui.NewTester(app.view, 900, 700)
	expectLabel(t, tt, "启用 总结昨天的进展", true)
	if _, ok := tt.Find("启用"); ok {
		t.Fatal("启停应使用开关，不应再出现独立「启用」按钮")
	}
	if _, ok := tt.Find("停用"); ok {
		t.Fatal("启停应使用开关，不应再出现独立「停用」按钮")
	}
	if err := tt.Click("启用 总结昨天的进展"); err != nil {
		t.Fatalf("点击停用开关: %v", err)
	}
	if paused, ok := fake.pausedJobs["j1"]; !ok || !paused {
		t.Fatalf("拨动开关应调用停用: %v", fake.pausedJobs)
	}
	if app.cron.jobs[0].State != backend.CronStatePaused {
		t.Fatalf("停用后本地状态应立即更新: %+v", app.cron.jobs[0].State)
	}
	tt = ui.NewTester(app.view, 900, 700)
	if err := tt.Click("启用 总结昨天的进展"); err != nil {
		t.Fatalf("点击启用开关: %v", err)
	}
	if paused, ok := fake.pausedJobs["j1"]; !ok || paused {
		t.Fatalf("再次拨动开关应启用: %v", fake.pausedJobs)
	}
	if app.cron.jobs[0].State != backend.CronStateActive {
		t.Fatalf("启用后本地状态应立即更新: %+v", app.cron.jobs[0].State)
	}
}

// TestFmtNextRun 覆盖下次运行时刻格式化：
// 零值返回空串，今天/明天用相对说法，7 天内带星期，更远回退绝对时间。
// 构造时刻避开午夜边界（now 已过 23:00 时跳过「今天」断言）。
func TestFmtNextRun(t *testing.T) {
	if got := fmtNextRun(time.Time{}); got != "" {
		t.Errorf("零值应返回空串，got %q", got)
	}
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 12, 0, 0, 0, now.Location())
	if today.Before(now) {
		today = time.Date(now.Year(), now.Month(), now.Day(), 23, 0, 0, 0, now.Location())
	}
	if today.Before(now) {
		t.Skip("临近午夜，跳过易抖动的相对时间断言")
	}
	if got, want := fmtNextRun(today), "今天 "+today.Format("15:04"); got != want {
		t.Errorf("今天: fmtNextRun = %q, want %q", got, want)
	}
	tomorrow := today.AddDate(0, 0, 1)
	if got, want := fmtNextRun(tomorrow), "明天 "+tomorrow.Format("15:04"); got != want {
		t.Errorf("明天: fmtNextRun = %q, want %q", got, want)
	}
	inWeek := today.AddDate(0, 0, 5)
	want := "周" + string([]rune("日一二三四五六")[int(inWeek.Weekday())]) + " " + inWeek.Format("15:04")
	if got := fmtNextRun(inWeek); got != want {
		t.Errorf("7 天内: fmtNextRun = %q, want %q", got, want)
	}
	far := today.AddDate(0, 0, 10)
	if got, want := fmtNextRun(far), fmtTime(far); got != want {
		t.Errorf("更远: fmtNextRun = %q, want %q", got, want)
	}
}

// TestCronJobsOrdered 运行中任务置顶，其余保持原序（稳定排序）。
func TestCronJobsOrdered(t *testing.T) {
	jobs := []backend.CronJob{
		{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "d"},
	}
	running := map[string]bool{"c": true}
	got := cronJobsOrdered(jobs, running)
	want := []string{"c", "a", "b", "d"}
	for i, id := range want {
		if got[i].ID != id {
			t.Fatalf("顺序 = %v, want %v", []string{got[0].ID, got[1].ID, got[2].ID, got[3].ID}, want)
		}
	}
	// 全部空闲保持原序。
	got = cronJobsOrdered(jobs, nil)
	for i := range jobs {
		if got[i].ID != jobs[i].ID {
			t.Errorf("无运行任务应保持原序: %v", got)
		}
	}
	// 短列表原样返回。
	single := []backend.CronJob{{ID: "x"}}
	if got := cronJobsOrdered(single, nil); len(got) != 1 || got[0].ID != "x" {
		t.Errorf("单任务应原样返回: %v", got)
	}
}

// TestCronRunStatusPresentation 覆盖状态文案：只认当前落盘的状态，
// 其余一律原样显示，空串显示「未知状态」。
func TestCronRunStatusPresentation(t *testing.T) {
	cases := []struct {
		status string
		want   string
	}{
		{"completed", "完成"},
		{"failed", "失败"},
		{"timeout", "超时"},
		{"cancelled", "已取消"},
		{"skipped", "skipped"},
		{"weird", "weird"},
		{"", "未知状态"},
	}
	for _, tc := range cases {
		if got := cronRunStatusText(tc.status); got != tc.want {
			t.Errorf("cronRunStatusText(%q) = %q, want %q", tc.status, got, tc.want)
		}
	}
}

// TestUpdateJobLocal 乐观更新命中目标行，任务不存在时静默跳过。
func TestUpdateJobLocal(t *testing.T) {
	app, _ := newTestApp("cron")
	app.cron.jobs = []backend.CronJob{
		{ID: "a", State: backend.CronStateActive}, {ID: "b", State: backend.CronStateActive},
	}
	app.updateJobLocal("b", func(j *backend.CronJob) { j.State = backend.CronStatePaused })
	if app.cron.jobs[1].State != backend.CronStatePaused || app.cron.jobs[0].State != backend.CronStateActive {
		t.Errorf("乐观更新应只命中目标行: %+v", app.cron.jobs)
	}
	app.updateJobLocal("missing", func(j *backend.CronJob) { j.State = backend.CronStatePaused })
	if app.cron.jobs[0].State != backend.CronStateActive {
		t.Error("不存在的任务不应影响列表")
	}
}

// TestSaveCronEdit 编辑保存全链路：一次性时刻保留为绝对时刻、
// 成功后收起表单并乐观更新本地快照行。
func TestSaveCronEdit(t *testing.T) {
	app, fake := newTestApp("cron")
	app.cron.jobs = []backend.CronJob{{ID: "j1", Kind: backend.CronKindRecurring, Cron: "0 9 * * *", Prompt: "旧内容", WorkspaceID: "ws-1", State: backend.CronStateActive}}
	app.cron.editOpen = true
	app.cron.editID = "j1"
	app.cron.editDraft = &cronEditDraft{
		expr:   "2026-11-25 22:00",
		prompt: "新内容",
		opts:   cronKindDraft{kind: backend.CronKindOnce, workspace: "ws-1", model: "m1"},
	}

	app.saveCronEdit(app.cron.jobs[0])

	if fake.updatedSpec.Kind != backend.CronKindOnce || fake.updatedSpec.OnceAt.IsZero() {
		t.Errorf("一次性时刻应保留为绝对时刻: %+v", fake.updatedSpec)
	}
	if fake.updatedSpec.Prompt != "新内容" || fake.updatedJob.ID != "j1" || fake.updatedSpec.WorkspaceID != "ws-1" {
		t.Errorf("更新快照 = %+v", fake.updatedJob)
	}
	if app.cron.editOpen || app.cron.editDraft != nil {
		t.Error("保存后应关闭编辑弹窗并清理草稿")
	}
	if app.cron.jobs[0].Kind != backend.CronKindOnce || app.cron.jobs[0].OnceAt.IsZero() || app.cron.jobs[0].Prompt != "新内容" {
		t.Errorf("本地乐观更新 = %+v", app.cron.jobs[0])
	}

	// 空内容就地报错，不落盘。
	app.cron.editOpen = true
	app.cron.editID = "j2"
	app.cron.editDraft = &cronEditDraft{expr: "0 9 * * *", prompt: " ", opts: cronKindDraft{kind: backend.CronKindRecurring, workspace: "ws-1", model: "m1"}}
	app.cron.jobs = append(app.cron.jobs, backend.CronJob{ID: "j2"})
	app.saveCronEdit(app.cron.jobs[1])
	if app.cron.editErr == "" {
		t.Error("空内容应就地报错")
	}
	if fake.updatedJob.ID != "j1" {
		t.Errorf("空内容不应落盘: %+v", fake.updatedJob)
	}
}

// 定时任务通常个位数、一屏看完：不提供搜索框，所有任务直接平铺展示（运行中的置顶）。
func TestCronListShowsAllJobsWithoutSearch(t *testing.T) {
	app, _ := newTestApp("cron")
	app.cron.jobs = []backend.CronJob{
		{ID: "j1", Kind: backend.CronKindRecurring, Cron: "0 9 * * *", Prompt: "总结昨天进展", State: backend.CronStateActive},
		{ID: "j2", Kind: backend.CronKindOnce, Cron: "2026-11-25 22:00", Prompt: "提醒交报告", State: backend.CronStatePaused},
		{ID: "j3", Kind: backend.CronKindRecurring, Cron: "*/5 * * * *", Prompt: "检查服务", State: backend.CronStateCompleted},
	}
	app.cron.running = map[string]bool{"j2": true}
	tt := ui.NewTester(app.view, 1000, 700)
	expectLabel(t, tt, "总结昨天进展", true)
	expectLabel(t, tt, "提醒交报告", true)
	expectLabel(t, tt, "检查服务", true)
	if tt.HasText("搜索") {
		t.Errorf("定时任务页不应再有搜索框; texts=%v", tt.Texts())
	}
}

// 一次性时刻解析：短格式今年已过时顺延到明年；完整格式的过去时刻保持过期；
// 过期预览提示与后端校验口径一致。
func TestCronOnceExpiredPreviewAndShortFormatRollover(t *testing.T) {
	yesterday := time.Now().AddDate(0, 0, -1)
	short := yesterday.Format("01-02 15:04")
	got, ok := parseOnceTime(short)
	if !ok {
		t.Fatalf("短格式 %q 应可解析", short)
	}
	if !got.After(time.Now()) {
		t.Errorf("短格式过去时刻应顺延到明年，got %v", got)
	}
	if got.Month() != yesterday.Month() || got.Day() != yesterday.Day() ||
		got.Hour() != yesterday.Hour() || got.Minute() != yesterday.Minute() {
		t.Errorf("短格式顺延应保持月日时分，got %v want %v", got, yesterday)
	}

	full := yesterday.Format("2006-01-02 15:04")
	if got, ok := parseOnceTime(full); !ok || got.After(time.Now()) {
		t.Errorf("完整格式过去时刻不应改写，got=%v ok=%v", got, ok)
	}

	app, _ := newTestApp("cron")
	app.cron.jobs = []backend.CronJob{{ID: "j1", State: backend.CronStateActive}}
	app.cron.editOpen = true
	app.cron.editID = "j1"
	app.cron.editDraft = &cronEditDraft{
		expr:   full,
		prompt: "提醒",
		opts:   cronKindDraft{kind: backend.CronKindOnce, workspace: "ws-1"},
	}
	if tt := ui.NewTester(app.view, 1000, 700); !tt.HasText("→ 已过期，请选择晚于当前时间的时刻") {
		t.Errorf("过期预览文案不符; texts=%v", tt.Texts())
	}
}

// cron 类型草稿转换为后端 JobSpec：周期性保留表达式，一次性解析绝对时刻。
func TestCronKindDraftConversion(t *testing.T) {
	d := cronKindDraft{kind: backend.CronKindOnce, workspace: "ws-1", model: "m1"}
	spec, err := d.toJobSpec("2026-11-25 22:00", "提醒")
	if err != nil {
		t.Fatalf("合法草稿不应报错: %v", err)
	}
	if spec.Kind != backend.CronKindOnce || spec.OnceAt.IsZero() || spec.Prompt != "提醒" || spec.WorkspaceID != "ws-1" {
		t.Errorf("一次性 JobSpec = %+v", spec)
	}
	def := defaultCronKindDraft()
	if _, err := def.toJobSpec("0 9 * * *", "早上好"); err == nil {
		t.Error("未选择工作区应报错")
	}
	def.workspace = "ws-1"
	if spec, err := def.toJobSpec("0 9 * * *", "早上好"); err != nil || spec.Model != "" {
		t.Errorf("未选择模型应保留空模型跟随默认: spec=%+v err=%v", spec, err)
	}
	def.model = "m1"
	spec, err = def.toJobSpec("0 9 * * *", "早上好")
	if err != nil {
		t.Fatalf("默认草稿不应报错: %v", err)
	}
	if spec.Kind != backend.CronKindRecurring || spec.Cron != "0 9 * * *" || spec.Model != "m1" {
		t.Errorf("周期性 JobSpec = %+v", spec)
	}
	if _, err := def.toJobSpec("0 9 * * *", " "); err == nil {
		t.Error("空内容应报错")
	}
	if _, err := d.toJobSpec("不是时刻", "提醒"); err == nil {
		t.Error("非法时刻应报错")
	}
}

// 模型下拉只列真实可用模型并标记全局默认模型；失效/停用的当前值保留并标注原因。
func TestCronModelOptions(t *testing.T) {
	models := []backend.ModelEntry{
		{Name: "gpt-5"}, {Name: "claude"}, {Name: "gpt-5"}, {Name: ""}, {Name: "disabled", Disabled: true},
	}
	opts := cronModelOptions(models, "", "claude")
	if len(opts) != 2 || opts[0].Value != "gpt-5" || opts[0].Label != "gpt-5" ||
		opts[1].Value != "" || opts[1].Label != "claude · 默认" {
		t.Fatalf("模型选项 = %+v", opts)
	}
	opts = cronModelOptions(models, "legacy-model", "claude")
	last := opts[len(opts)-1]
	if last.Value != "legacy-model" || !strings.Contains(last.Label, "未配置") {
		t.Fatalf("未在配置里的模型应保留并标注: %+v", last)
	}
	opts = cronModelOptions(models, "disabled", "claude")
	last = opts[len(opts)-1]
	if last.Value != "disabled" || !strings.Contains(last.Label, "已停用") {
		t.Fatalf("已停用模型应保留并标注: %+v", last)
	}
}

// 运行历史两级展示：点「执行历史」先展开紧凑列表（不直接铺开输出），
// 再点某条记录打开详情弹窗查看完整输出；关闭弹窗后列表仍在，再点「收起历史」关闭列表。
func TestCronRunHistoryCollapsedUntilClicked(t *testing.T) {
	app, _ := newTestApp("cron")
	started := time.Now()
	app.cron.jobs = []backend.CronJob{{
		ID: "j1", Kind: backend.CronKindRecurring, Cron: "0 9 * * *",
		Prompt: "生成日报", State: backend.CronStateActive, RunCount: 3,
	}}
	app.cron.runs = map[string][]backend.CronRunRecord{
		"j1": {{JobID: "j1", Status: "completed", StartedAt: started, Duration: 2 * time.Second, Output: "这是一次历史输出"}},
	}
	tt := ui.NewTester(app.view, 1000, 700)
	expectLabel(t, tt, "执行历史", true)
	expectLabel(t, tt, "这是一次历史输出", false)

	if err := tt.Click("执行历史"); err != nil {
		t.Fatalf("点击执行历史: %v", err)
	}
	tt = ui.NewTester(app.view, 1000, 700)
	expectLabel(t, tt, "收起历史", true)
	expectLabel(t, tt, "最近 1 次执行", false)
	expectLabel(t, tt, "点击查看输出", false)
	expectLabel(t, tt, "这是一次历史输出", false)

	rowLabel := "完成 · " + started.Format("2006-01-02 15:04:05") + " · 2s"
	if err := tt.Click(rowLabel); err != nil {
		t.Fatalf("点击运行记录 %q: %v", rowLabel, err)
	}
	tt = ui.NewTester(app.view, 1000, 700)
	expectLabel(t, tt, "执行记录", true)
	expectLabel(t, tt, "这是一次历史输出", true)
	expectLabel(t, tt, "复制结果", true)
	if err := tt.Click("复制结果"); err != nil {
		t.Fatalf("点击复制结果: %v", err)
	}
	tt = ui.NewTester(app.view, 1000, 700)
	expectLabel(t, tt, "已复制执行结果", true)

	if err := tt.Click("关闭"); err != nil {
		t.Fatalf("关闭执行记录弹窗: %v", err)
	}
	tt = ui.NewTester(app.view, 1000, 700)
	expectLabel(t, tt, "执行记录", false)
	expectLabel(t, tt, "这是一次历史输出", false)
	expectLabel(t, tt, "最近 1 次执行", false)

	if err := tt.Click("收起历史"); err != nil {
		t.Fatalf("点击收起历史: %v", err)
	}
	tt = ui.NewTester(app.view, 1000, 700)
	expectLabel(t, tt, "执行历史", true)
	expectLabel(t, tt, "最近 1 次执行", false)
}

// 每条历史记录在弹窗里展示各自的完整内容：失败记录展示错误，成功记录展示输出。
func TestCronRunHistoryDialogShowsClickedRunOnly(t *testing.T) {
	app, _ := newTestApp("cron")
	first := time.Now().Add(-2 * time.Minute)
	app.cron.jobs = []backend.CronJob{{
		ID: "j1", Kind: backend.CronKindRecurring, Cron: "0 9 * * *",
		Prompt: "生成日报", State: backend.CronStateActive, RunCount: 2,
	}}
	app.cron.runs = map[string][]backend.CronRunRecord{
		"j1": {
			{JobID: "j1", Status: "failed", StartedAt: first, Duration: time.Second, Error: "模型调用超时"},
			{JobID: "j1", Status: "completed", StartedAt: first.Add(time.Minute), Duration: 3 * time.Second, Output: "第二次输出"},
		},
	}
	app.cron.expanded["j1"] = true
	tt := ui.NewTester(app.view, 1000, 700)
	expectLabel(t, tt, "第二次输出", false)
	expectLabel(t, tt, "模型调用超时", false)

	secondRow := "完成 · " + first.Add(time.Minute).Format("2006-01-02 15:04:05") + " · 3s"
	if err := tt.Click(secondRow); err != nil {
		t.Fatalf("点击第二条运行记录: %v", err)
	}
	tt = ui.NewTester(app.view, 1000, 700)
	expectLabel(t, tt, "执行记录", true)
	expectLabel(t, tt, "第二次输出", true)
	expectLabel(t, tt, "模型调用超时", false)
	if err := tt.Click("关闭"); err != nil {
		t.Fatalf("关闭执行记录弹窗: %v", err)
	}

	tt = ui.NewTester(app.view, 1000, 700)
	firstRow := "失败 · " + first.Format("2006-01-02 15:04:05") + " · 1s"
	if err := tt.Click(firstRow); err != nil {
		t.Fatalf("点击失败记录: %v", err)
	}
	tt = ui.NewTester(app.view, 1000, 700)
	expectLabel(t, tt, "模型调用超时", true)
	expectLabel(t, tt, "第二次输出", false)
}

// TestCronCompletedOnceCanRunNow 一次性已完成任务仍可手动补跑；调度终态不提供启停开关。
func TestCronCompletedOnceCanRunNow(t *testing.T) {
	app, _ := newTestApp("cron")
	at := time.Now().Add(-time.Hour)
	app.cron.jobs = []backend.CronJob{{
		ID: "j1", Kind: backend.CronKindOnce, OnceAt: at, Prompt: "一次性提醒",
		State: backend.CronStateCompleted, WorkspaceID: "ws-1",
	}}
	tt := ui.NewTester(app.view, 900, 700)
	expectLabel(t, tt, "立即运行", true)
	expectLabel(t, tt, "已完成", true)
	expectLabel(t, tt, "启用 一次性提醒", false)
}

// 定时任务卡片压缩为两行：标题与操作按钮同一行，调度/模型等元信息在下一行；
// 无法翻译的 cron 表达式只在调度位置显示一次，不再重复成小标签。
func TestCronCardCompactTwoLineLayout(t *testing.T) {
	app, _ := newTestApp("cron")
	lastRun := time.Date(2027, 1, 2, 10, 30, 0, 0, time.Local)
	app.cron.jobs = []backend.CronJob{
		{ID: "j1", Kind: backend.CronKindRecurring, Cron: "0 9 * * *", Prompt: "总结昨天进展", State: backend.CronStateActive, RunCount: 2, LastRun: lastRun},
		{ID: "j2", Kind: backend.CronKindRecurring, Cron: "0 9 L * *", Prompt: "月度汇总", State: backend.CronStateActive},
	}
	tt := ui.NewTester(app.view, 1000, 700)

	prompt, ok := tt.Find("总结昨天进展")
	if !ok {
		t.Fatalf("缺少任务标题，texts=%v", tt.Texts())
	}
	action, ok := tt.Find("立即运行")
	if !ok {
		t.Fatalf("缺少立即运行按钮，texts=%v", tt.Texts())
	}
	if d := (action.Y + action.H/2) - (prompt.Y + prompt.H/2); d < -2 || d > 2 {
		t.Errorf("操作按钮应与任务标题在同一行: prompt=%+v action=%+v", prompt, action)
	}
	meta, ok := tt.Find("每天 09:00")
	if !ok {
		t.Fatalf("缺少调度元信息，texts=%v", tt.Texts())
	}
	if meta.Y <= prompt.Y {
		t.Errorf("元信息应在标题下方: prompt=%+v meta=%+v", prompt, meta)
	}
	if meta.Y-prompt.Y > 32 {
		t.Errorf("标题与元信息行距过大，卡片不够紧凑: prompt=%+v meta=%+v", prompt, meta)
	}
	expectLabel(t, tt, "· 最近运行 2027-01-02 10:30", true)
	expectLabel(t, tt, "· 已运行 2 次", false)
	// 无论是否有历史记录，执行历史按钮都固定占位，避免卡片操作按钮错位。
	historyCount := 0
	for _, text := range tt.Texts() {
		if text == "执行历史" {
			historyCount++
		}
	}
	if historyCount != 4 {
		t.Errorf("无历史任务也应保留执行历史按钮占位，实际出现 %d 次；texts=%v", historyCount, tt.Texts())
	}

	// 原始表达式只作为调度文字出现一次。
	count := 0
	for _, text := range tt.Texts() {
		if text == "0 9 L * *" {
			count++
		}
	}
	if count != 1 {
		t.Errorf("原始 cron 表达式应只出现一次，实际 %d 次；texts=%v", count, tt.Texts())
	}
}

// 定时任务引用的模型被删除后，卡片模型标签应标注「未配置」，避免静默显示失效模型名。
func TestCronCardMarksMissingModel(t *testing.T) {
	app, _ := newTestApp("cron")
	app.model.models = []backend.ModelEntry{{Name: "m1"}}
	app.cron.jobs = []backend.CronJob{
		{ID: "j1", Kind: backend.CronKindRecurring, Cron: "0 9 * * *", Prompt: "任务一", State: backend.CronStateActive, Model: "gone"},
		{ID: "j2", Kind: backend.CronKindRecurring, Cron: "0 9 * * *", Prompt: "任务二", State: backend.CronStateActive, Model: "m1"},
	}
	tt := ui.NewTester(app.view, 1000, 700)
	expectLabel(t, tt, "模型 gone（未配置）", true)
	expectLabel(t, tt, "模型 m1 · 默认", true)

	app.cron.jobs = []backend.CronJob{
		{ID: "j3", Kind: backend.CronKindRecurring, Cron: "0 9 * * *", Prompt: "任务三", State: backend.CronStateActive, Model: ""},
	}
	empty := ui.NewTester(app.view, 1000, 700)
	expectLabel(t, empty, "模型 m1 · 默认", true)

	app.model.defaultModel = ""
	unconfigured := ui.NewTester(app.view, 1000, 700)
	expectLabel(t, unconfigured, "模型 未配置", true)
	app.model.defaultModel = "m1"

	app.model.models = append(app.model.models, backend.ModelEntry{Name: "off", Disabled: true})
	app.cron.jobs = []backend.CronJob{
		{ID: "j4", Kind: backend.CronKindRecurring, Cron: "0 9 * * *", Prompt: "任务四", State: backend.CronStateActive, Model: "off"},
	}
	disabled := ui.NewTester(app.view, 1000, 700)
	expectLabel(t, disabled, "模型 off（已停用）", true)
}

// 没有可用模型时定时任务表单提示去设置配置，且空模型保存被拦截。
func TestCronFormPromptsToConfigureModel(t *testing.T) {
	app, fake := newTestApp("cron")
	app.model.models = nil
	app.model.defaultModel = ""
	app.openCronCreateDialog()
	tt := ui.NewTester(app.view, 1000, 700)
	expectLabel(t, tt, "请先在设置中配置模型", true)
	expectLabel(t, tt, "跟随默认模型", false)

	app.cron.draftExpr = "0 9 * * *"
	app.cron.draftPrompt = "日报"
	app.createCronJob()
	if app.cron.createOpen == false || !strings.Contains(app.cron.err, "请选择模型") {
		t.Fatalf("空模型应拦截创建: open=%v err=%q", app.cron.createOpen, app.cron.err)
	}
	if fake.createdSpec.WorkspaceID != "" || fake.createdSpec.Prompt != "" {
		t.Errorf("空模型不应提交创建: %+v", fake.createdSpec)
	}
}

// TestCronCreateAndEditDialogs 覆盖定时任务新建/编辑弹窗：
// 默认工作区取当前会话所属工作区，弹窗展示工作区路径且可提交创建；
// 编辑弹窗回填任务当前绑定的工作区。
func TestCronCreateAndEditDialogs(t *testing.T) {
	app, fake := newTestApp("cron")
	app.cron.jobs = []backend.CronJob{{
		ID: "j1", Kind: backend.CronKindRecurring, Cron: "0 9 * * *",
		Prompt: "总结昨天的进展", State: backend.CronStateActive, WorkspaceID: "ws-1",
	}}

	app.openCronCreateDialog()
	if !app.cron.createOpen || app.cron.draftOpts.workspace != "ws-1" || app.cron.draftOpts.model != "" {
		t.Fatalf("新建弹窗应默认当前会话工作区并跟随默认模型: open=%v ws=%q model=%q",
			app.cron.createOpen, app.cron.draftOpts.workspace, app.cron.draftOpts.model)
	}
	tt := ui.NewTester(app.view, 1000, 700)
	expectLabel(t, tt, "新建定时任务", true)
	expectLabel(t, tt, "任务工作区", true)
	expectLabel(t, tt, "保存", true)
	expectLabel(t, tt, "m1 · 默认", true)
	expectLabel(t, tt, "跟随默认模型", false)
	if !tt.HasText("/work/default") {
		t.Errorf("新建弹窗应展示所选工作区路径; texts=%v", tt.Texts())
	}

	app.cron.draftExpr = "0 9 * * *"
	app.cron.draftPrompt = "每日总结"
	app.createCronJob()
	if app.cron.createOpen {
		t.Error("创建成功后应关闭弹窗")
	}
	if fake.createdSpec.WorkspaceID != "ws-1" || fake.createdSpec.Prompt != "每日总结" || fake.createdSpec.Model != "" {
		t.Errorf("未指定模型应按空模型提交（跟随默认）: %+v", fake.createdSpec)
	}

	app.openCronEditDialog(app.cron.jobs[0])
	if !app.cron.editOpen || app.cron.editDraft == nil || app.cron.editDraft.opts.workspace != "ws-1" ||
		app.cron.editDraft.opts.model != "" {
		t.Fatalf("编辑弹窗应回填工作区并保持默认模型语义: %+v", app.cron.editDraft)
	}
	tt = ui.NewTester(app.view, 1000, 700)
	expectLabel(t, tt, "编辑定时任务 · 总结昨天的进展", true)
	expectLabel(t, tt, "保存", true)
	if !tt.HasText("/work/default") {
		t.Errorf("编辑弹窗应展示绑定工作区路径; texts=%v", tt.Texts())
	}
	app.cancelCronEdit()
	tt = ui.NewTester(app.view, 1000, 700)
	if !tt.HasText("工作区 默认工作区") {
		t.Errorf("任务卡片应展示绑定工作区; texts=%v", tt.Texts())
	}
}
