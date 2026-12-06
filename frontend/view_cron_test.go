package frontend

import (
	"desktop-agent/backend"
	"testing"
	"time"
)

// TestCronScheduleText 覆盖 cronScheduleText 的常见模式转写与安全回退。
func TestCronScheduleText(t *testing.T) {
	cases := []struct {
		expr string
		want string
	}{
		// 描述符
		{"@yearly", "每年 1 月 1 日 00:00"},
		{"@annually", "每年 1 月 1 日 00:00"},
		{"@monthly", "每月 1 日 00:00"},
		{"@weekly", "每周日 00:00"},
		{"@daily", "每天 00:00"},
		{"@midnight", "每天 00:00"},
		{"@hourly", "每小时整点"},
		{"@every 1h30m", "@every 1h30m"},
		// 频率
		{"* * * * *", "每分钟"},
		{"*/5 * * * *", "每 5 分钟"},
		{"0 */2 * * *", "每 2 小时"},
		// 每天（含多时间点、前后空格）
		{"0 9 * * *", "每天 09:00"},
		{"30 8 * * *", "每天 08:30"},
		{"0,30 9,18 * * *", "每天 09:00、09:30、18:00、18:30"},
		{"  0 7 * * *  ", "每天 07:00"},
		// 工作日 / 每周 / 每月
		{"0 9 * * 1-5", "工作日 09:00"},
		{"0 9 * * MON-FRI", "工作日 09:00"},
		{"0 9 * * 0", "每周日 09:00"},
		{"0 9 * * 1", "每周一 09:00"},
		{"0 9 1 * *", "每月 1 日 09:00"},
		{"0 9 15 * *", "每月 15 日 09:00"},
		// 复杂表达式安全回退（原样返回）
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

// TestCronJobStatusDerivation 覆盖单一状态推导：运行中优先、手动停用与正常调度。
func TestCronJobStatusDerivation(t *testing.T) {
	cases := []struct {
		name    string
		job     backend.CronJob
		running bool
		want    cronJobStatusKind
	}{
		{"未停用正常调度", backend.CronJob{}, false, cronStatusActive},
		{"手动停用", backend.CronJob{Paused: true}, false, cronStatusPaused},
		{"运行中优先于一切", backend.CronJob{Paused: true}, true, cronStatusRunning},
	}
	for _, tc := range cases {
		if got := cronJobStatus(tc.job, tc.running); got != tc.want {
			t.Errorf("%s: cronJobStatus = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestCronJobActionsDerivation 覆盖操作条推导：运行中可取消、
// 空闲未停用可立即运行、停用任务只显示启用。
func TestCronJobActionsDerivation(t *testing.T) {
	cases := []struct {
		name    string
		job     backend.CronJob
		running bool
		want    cronJobActionsSet
	}{
		{"空闲未停用", backend.CronJob{}, false, cronJobActionsSet{runNow: true, pause: true}},
		{"运行中未停用", backend.CronJob{}, true, cronJobActionsSet{cancelRun: true, pause: true}},
		{"运行中已停用", backend.CronJob{Paused: true}, true, cronJobActionsSet{cancelRun: true, enable: true}},
		{"已停用", backend.CronJob{Paused: true}, false, cronJobActionsSet{enable: true}},
	}
	for _, tc := range cases {
		if got := cronJobActions(tc.job, tc.running); got != tc.want {
			t.Errorf("%s: cronJobActions = %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

// TestCronOptionsDraftTimeout 覆盖超时草稿解析：空/0 走默认、
// 合法数字（含首尾空格）放行、非法值报错并阻止 toJobOptions 提交。
func TestCronOptionsDraftTimeout(t *testing.T) {
	okCases := []struct {
		in   string
		want int
	}{
		{"", 0},
		{"0", 0},
		{"15", 15},
		{" 25 ", 25},
	}
	for _, tc := range okCases {
		d := cronOptionsDraft{timeout: tc.in}
		got, err := d.timeoutSeconds()
		if err != nil || got != tc.want {
			t.Errorf("timeoutSeconds(%q) = (%d, %v), want (%d, nil)", tc.in, got, err, tc.want)
		}
	}
	for _, in := range []string{"abc", "12abc", "-5", "1.5"} {
		d := cronOptionsDraft{timeout: in}
		if _, err := d.timeoutSeconds(); err == nil {
			t.Errorf("timeoutSeconds(%q) 应报错", in)
		}
	}
	// 非法超时同时阻止 toJobOptions 提交。
	bad := cronOptionsDraft{timeout: "abc"}
	if _, err := bad.toJobOptions(); err == nil {
		t.Error("toJobOptions 在超时非法时应返回错误")
	}
	// 合法草稿完整转换：notify 指针与各选项映射。
	notify := true
	d := cronOptionsDraft{recurring: "recurring", timeout: "30", notify: &notify, notifyEmail: " ops@example.com "}
	opts, err := d.toJobOptions()
	if err != nil {
		t.Fatalf("toJobOptions 意外出错: %v", err)
	}
	want := backend.JobOptions{Recurring: true, TimeoutSec: 30, Notify: true, NotifyEmail: "ops@example.com"}
	if opts != want {
		t.Errorf("toJobOptions = %+v, want %+v", opts, want)
	}
	// 默认草稿（notify 未设置、单次触发）转换后应全为零值。
	once := cronOptionsDraft{recurring: "once"}
	opts2, err := once.toJobOptions()
	if err != nil {
		t.Fatalf("toJobOptions 意外出错: %v", err)
	}
	if opts2 != (backend.JobOptions{}) {
		t.Errorf("默认草稿转换 = %+v，应全为零值", opts2)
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

// TestParseOnceExpr 覆盖一次性任务时刻输入的规范化：
// 完整日期时刻直接转 5 字段，短格式补当年，其余原样返回。
func TestParseOnceExpr(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"2026-11-25 22:00", "0 22 25 11 *"},
		{"2026-01-02 09:05", "5 9 2 1 *"},
		{" 2026-11-25 22:00 ", "0 22 25 11 *"},
		{"0 9 * * *", "0 9 * * *"},
		{"@daily", "@daily"},
		{"不是表达式", "不是表达式"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := parseOnceExpr(tc.in); got != tc.want {
			t.Errorf("parseOnceExpr(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	// 短格式补当前年份
	year := time.Now().Year()
	if got := parseOnceExpr("11-25 22:00"); got != "0 22 25 11 *" {
		t.Errorf("parseOnceExpr 短格式 = %q（年 %d），应转 5 字段", got, year)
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
	// 全部空闲保持原序
	got = cronJobsOrdered(jobs, nil)
	for i := range jobs {
		if got[i].ID != jobs[i].ID {
			t.Errorf("无运行任务应保持原序: %v", got)
		}
	}
	// 短列表原样返回
	single := []backend.CronJob{{ID: "x"}}
	if got := cronJobsOrdered(single, nil); len(got) != 1 || got[0].ID != "x" {
		t.Errorf("单任务应原样返回: %v", got)
	}
}

// TestCronRunStatusPresentation 锁住 C4 修复前的状态文案现状：
// 未知状态（含空串）被 default 静默当成 skipped，显示成「跳过」。
// 修 C4 时未知状态改为原样显示，skipped 只作为历史数据兼容保留。
func TestCronRunStatusPresentation(t *testing.T) {
	cases := []struct {
		status string
		want   string
	}{
		{"completed", "完成"},
		{"failed", "失败"},
		{"timeout", "超时"},
		{"cancelled", "已取消"},
		{"skipped", "跳过"},
		{"weird", "跳过"},
		{"", "跳过"},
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
		{ID: "a", Paused: false}, {ID: "b", Paused: false},
	}
	app.updateJobLocal("b", func(j *backend.CronJob) { j.Paused = true })
	if !app.cron.jobs[1].Paused || app.cron.jobs[0].Paused {
		t.Errorf("乐观更新应只命中目标行: %+v", app.cron.jobs)
	}
	app.updateJobLocal("missing", func(j *backend.CronJob) { j.Paused = true })
	if app.cron.jobs[0].Paused {
		t.Error("不存在的任务不应影响列表")
	}
}

// TestSaveCronEdit 编辑保存全链路：一次性时刻输入规范化为 cron、
// 成功后收起表单并乐观更新本地快照行。
func TestSaveCronEdit(t *testing.T) {
	app, fake := newTestApp("cron")
	app.cron.jobs = []backend.CronJob{{ID: "j1", Cron: "0 9 * * *", Prompt: "旧内容", Recurring: false}}
	notify := false
	app.cron.editDraft["j1"] = &cronEditDraft{
		expr:   "2026-11-25 22:00",
		prompt: "新内容",
		opts:   cronOptionsDraft{recurring: "once", timeout: "0", notify: &notify},
	}
	app.cron.editing["j1"] = true

	app.saveCronEdit(app.cron.jobs[0])

	if fake.updatedJob.Cron != "0 22 25 11 *" {
		t.Errorf("一次性时刻应规范化为 cron: %+v", fake.updatedJob)
	}
	if fake.updatedJob.Prompt != "新内容" || fake.updatedJob.ID != "j1" {
		t.Errorf("更新快照 = %+v", fake.updatedJob)
	}
	if app.cron.editing["j1"] {
		t.Error("保存后应收起编辑表单")
	}
	if app.cron.jobs[0].Cron != "0 22 25 11 *" || app.cron.jobs[0].Prompt != "新内容" {
		t.Errorf("本地乐观更新 = %+v", app.cron.jobs[0])
	}

	// 空内容就地报错，不落盘
	app.cron.editDraft["j2"] = &cronEditDraft{expr: "0 9 * * *", prompt: " ", opts: defaultCronOptionsDraft()}
	app.cron.editing["j2"] = true
	app.cron.jobs = append(app.cron.jobs, backend.CronJob{ID: "j2"})
	app.saveCronEdit(app.cron.jobs[1])
	if app.cron.editErr["j2"] == "" {
		t.Error("空内容应就地报错")
	}
	if fake.updatedJob.ID != "j1" {
		t.Errorf("空内容不应落盘: %+v", fake.updatedJob)
	}
}
