package frontend

import (
	"bytes"
	"errors"
	"image/png"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components/chat"

	"desktop-agent/backend"
)

type capturedNote struct {
	title, body, id string
	onClick         func()
}

func captureDesktopNotes(app *chatApp) *[]capturedNote {
	var notes []capturedNote
	app.desktop.notify = func(title, body, id string, onClick func()) {
		notes = append(notes, capturedNote{title: title, body: body, id: id, onClick: onClick})
	}
	return &notes
}

const (
	trayIconTemplatePixels = 32
)

// 托盘图标必须来自内嵌 resources/icon.png：彩色版按 16/32/48 正确缩放，
// macOS 模板由同一图标的字形生成纯黑 alpha，而不是第二套手工绘制。
func TestTrayIconDerivedFromAppIcon(t *testing.T) {
	if src, err := decodeAppIcon(); err != nil {
		t.Fatalf("内嵌应用图标无法解码: %v", err)
	} else if b := src.Bounds(); b.Dx() <= 0 || b.Dx() != b.Dy() {
		t.Fatalf("应用图标应为正方形，got %v", b)
	}

	for _, size := range trayIconSizes {
		data := renderTrayIcon(size, false)
		if len(data) == 0 {
			t.Fatalf("尺寸 %d 未生成托盘图标", size)
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("尺寸 %d 托盘图标不是合法 PNG: %v", size, err)
		}
		b := img.Bounds()
		if b.Dx() != size || b.Dy() != size {
			t.Fatalf("托盘图标尺寸 = %dx%d, want %d", b.Dx(), b.Dy(), size)
		}
		opaque, clear, warm := 0, 0, 0
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				r, g, bl, a := img.At(x, y).RGBA()
				if a == 0 {
					clear++
					continue
				}
				opaque++
				// 保留 resources/icon.png 的暖陶土配色（红 > 绿 > 蓝）。
				if r > g && g > bl {
					warm++
				}
			}
		}
		if opaque == 0 || clear == 0 {
			t.Errorf("尺寸 %d 图标像素异常：opaque=%d clear=%d", size, opaque, clear)
		}
		if warm == 0 {
			t.Errorf("尺寸 %d 托盘图标应保留暖陶土配色", size)
		}
	}

	// macOS 模板：彩色底去掉、只留黑色字形 alpha（由同一 icon.png 的近白字形提取）。
	tmplPNG := renderTrayIcon(trayIconTemplatePixels, true)
	if len(tmplPNG) == 0 {
		t.Fatal("模板托盘图标未生成")
	}
	tmpl, err := png.Decode(bytes.NewReader(tmplPNG))
	if err != nil {
		t.Fatalf("模板托盘图标不是合法 PNG: %v", err)
	}
	if b := tmpl.Bounds(); b.Dx() != trayIconTemplatePixels || b.Dy() != trayIconTemplatePixels {
		t.Fatalf("模板图标尺寸 = %dx%d", b.Dx(), b.Dy())
	}
	clear, glyph := 0, 0
	for y := 0; y < trayIconTemplatePixels; y++ {
		for x := 0; x < trayIconTemplatePixels; x++ {
			r, g, bl, a := tmpl.At(x, y).RGBA()
			if a == 0 {
				clear++
				continue
			}
			glyph++
			if r != 0 || g != 0 || bl != 0 {
				t.Fatalf("模板图标应为纯黑字形，pixel(%d,%d) rgba=(%d,%d,%d,%d)", x, y, r, g, bl, a)
			}
		}
	}
	if clear == 0 || glyph == 0 {
		t.Errorf("模板图标应同时包含字形与透明背景：clear=%d glyph=%d", clear, glyph)
	}
}

func TestTrayIconSizeForScale(t *testing.T) {
	for _, tc := range []struct {
		scale float64
		want  int
	}{
		{1, 16},
		{1.25, 32},
		{1.75, 32},
		{2.5, 48},
		{3, 48},
	} {
		if got := trayIconSizeForScale(tc.scale); got != tc.want {
			t.Errorf("scale %.2f => %d, want %d", tc.scale, got, tc.want)
		}
	}
}

func TestSecondInstanceBeforeReadyQueuesMainWindowShow(t *testing.T) {
	app, _ := newTestApp("chat")
	app.handleSecondInstance()
	if !app.desktop.showMainOnReady {
		t.Error("窗口未就绪时收到二次启动应记下待显示标记")
	}
}

func TestQuickAskSubmitsNewTurnAndSwitchesToChat(t *testing.T) {
	app, fake := newTestApp("tools")
	app.quick.draft = "帮我总结一下"
	app.submitQuick()

	if len(fake.submitted) != 1 || fake.submitted[0] != "帮我总结一下" {
		t.Fatalf("提交记录 = %v", fake.submitted)
	}
	if app.quick.draft != "" {
		t.Errorf("成功后应清空快速提问草稿，got %q", app.quick.draft)
	}
	if app.nav != "chat" {
		t.Errorf("快速提问后应切到对话页，nav=%q", app.nav)
	}
	if len(app.chat.entries) != 1 || app.chat.entries[0].turn == nil || len(testUserTexts(app.chat.entries[0].turn)) != 1 || testUserTexts(app.chat.entries[0].turn)[0] != "帮我总结一下" {
		t.Errorf("应追加 Waiting 回合卡，entries=%+v", app.chat.entries)
	}
}

func TestQuickAskSteersRunningTurn(t *testing.T) {
	app, fake := newTestApp("chat")
	tr := app.appendTurn("原始问题", chat.Running)
	app.quick.draft = "补充约束"
	app.submitQuick()

	if len(fake.submitted) != 0 {
		t.Errorf("运行中快速提问不应新起回合，submitted=%v", fake.submitted)
	}
	if len(fake.steerCalls) != 1 || fake.steerCalls[0] != "补充约束" {
		t.Errorf("Steer 调用 = %v", fake.steerCalls)
	}
	if len(tr.queued) != 1 || tr.queued[0] != "补充约束" || len(testUserTexts(tr)) != 1 || testUserTexts(tr)[0] != "原始问题" {
		t.Errorf("补充输入应先进入排队态: queued=%q items=%q", tr.queued, testUserTexts(tr))
	}
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnInput, Text: "补充约束"})
	if len(tr.queued) != 0 || len(testUserTexts(tr)) != 2 || testUserTexts(tr)[1] != "补充约束" {
		t.Errorf("生效后应落入时间线: queued=%q items=%q", tr.queued, testUserTexts(tr))
	}
	if !app.notice.noticeOK || app.quick.draft != "" {
		t.Errorf("插入后应清空草稿并显示成功回执: notice=%q ok=%v draft=%q", app.notice.notice, app.notice.noticeOK, app.quick.draft)
	}
}

func TestQuickAskFailureKeepsDraftAndShowsInlineError(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.submitBusy = true
	app.quick.draft = "稍后重试"
	app.submitQuick()
	if app.quick.draft != "稍后重试" || !strings.Contains(app.quick.err, "上一回合尚未结束") {
		t.Errorf("新回合提交失败应保留草稿并展示原因: draft=%q err=%q", app.quick.draft, app.quick.err)
	}

	tr := app.appendTurn("原始问题", chat.Running)
	fake.steerErr = errors.New("当前回合正在停止")
	app.quick.draft = "插不进去"
	app.submitQuick()
	if app.quick.draft != "插不进去" || !strings.Contains(app.quick.err, "当前回合正在停止") {
		t.Errorf("引导失败应保留草稿并展示原因: draft=%q err=%q", app.quick.draft, app.quick.err)
	}
	if len(testUserTexts(tr)) != 1 || testUserTexts(tr)[0] != "原始问题" {
		t.Errorf("失败不应改动用户输入: %q", testUserTexts(tr))
	}
}

func TestQuickViewSubmitButton(t *testing.T) {
	app, fake := newTestApp("chat")
	app.quick.draft = "快速问题"
	tt := ui.NewTester(app.quickView, 560, 190)
	expectLabel(t, tt, "快速提问", true)
	if err := tt.Click("发送"); err != nil {
		t.Fatalf("点击发送: %v", err)
	}
	if len(fake.submitted) != 1 || fake.submitted[0] != "快速问题" {
		t.Fatalf("提交记录 = %v", fake.submitted)
	}
	if app.quick.draft != "" {
		t.Errorf("提交后草稿 = %q, want 空", app.quick.draft)
	}
}

func TestQuickViewEnterSubmits(t *testing.T) {
	app, fake := newTestApp("chat")
	tt := ui.NewTester(app.quickView, 560, 190)
	app.quick.focus = 1
	tt.Frame()
	tt.Type("回车问题")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if len(fake.submitted) != 1 || fake.submitted[0] != "回车问题" {
		t.Fatalf("Enter 提交记录 = %v, texts=%v", fake.submitted, tt.Texts())
	}
	if app.quick.draft != "" {
		t.Errorf("Enter 提交后草稿 = %q, want 空", app.quick.draft)
	}
}

func TestTurnEndNotificationOnlyWhenWindowAway(t *testing.T) {
	app, _ := newTestApp("chat")
	notes := captureDesktopNotes(app)
	app.nav = "chat"
	app.desktop.away = func() bool { return false }
	tr := app.appendTurn("问题", chat.Running)
	tr.final = "答案"
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnEnd})
	if len(*notes) != 0 {
		t.Fatalf("主窗口在前台时不应发系统通知: %+v", *notes)
	}

	app.desktop.away = func() bool { return true }
	app.nav = "cron"
	tr = app.appendTurn("问题二", chat.Running)
	tr.final = "完整答案摘要"
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnEnd})
	if len(*notes) != 1 {
		t.Fatalf("后台回合结束应发一条通知: %+v", *notes)
	}
	n := (*notes)[0]
	if n.title != "回复已完成" || !strings.Contains(n.body, "完整答案摘要") || n.id != "desktop-agent-turn" {
		t.Errorf("通知内容 = %+v", n)
	}
	if n.onClick != nil {
		n.onClick()
		if app.nav != "chat" {
			t.Errorf("点击通知应切回对话页，nav=%q", app.nav)
		}
	}
}

// 定时任务结束不再发桌面系统通知：结果只在定时任务页/运行历史中展示。
func TestCronEndDoesNotSendDesktopNotification(t *testing.T) {
	app, _ := newTestApp("chat")
	notes := captureDesktopNotes(app)
	app.nav = "chat"
	app.cron.jobs = []backend.CronJob{{ID: "j1", Prompt: "每日项目摘要"}}
	app.cron.running["j1"] = true

	for _, status := range []string{"completed", "failed", "timeout", "cancelled"} {
		app.cron.running["j1"] = true
		app.handleEvent(backend.AgentEvent{Kind: backend.EventCronEnd, Tool: "j1", Status: status, Text: "结果"})
		if len(*notes) != 0 {
			t.Fatalf("定时任务结束（%s）不应发系统通知: %+v", status, *notes)
		}
		if app.cron.running["j1"] {
			t.Errorf("事件后应清除运行态: running=%v", app.cron.running)
		}
	}
}

func TestPermissionAndQuestionNotifications(t *testing.T) {
	app, _ := newTestApp("chat")
	notes := captureDesktopNotes(app)
	app.desktop.away = func() bool { return true }

	app.notifyPermissionRequest(backend.PermissionRequest{Tool: "bash", Reason: "执行命令"})
	if len(*notes) != 1 {
		t.Fatalf("权限确认应发通知: %+v", *notes)
	}
	if (*notes)[0].title != "需要确认权限" || !strings.Contains((*notes)[0].body, "bash") || !strings.Contains((*notes)[0].body, "执行命令") {
		t.Errorf("权限通知 = %+v", (*notes)[0])
	}

	*notes = nil
	app.notifyUserQuestion(backend.UserQuestion{Question: "选哪个方案？", Options: []string{"甲", "乙"}})
	if len(*notes) != 1 || (*notes)[0].title != "需要你的回答" || !strings.Contains((*notes)[0].body, "选哪个方案") {
		t.Errorf("提问通知 = %+v", *notes)
	}

	*notes = nil
	app.desktop.away = func() bool { return false }
	app.notifyPermissionRequest(backend.PermissionRequest{Tool: "bash", Reason: "执行命令"})
	if len(*notes) != 0 {
		t.Errorf("主窗口在前台时不应发权限通知: %+v", *notes)
	}
}
