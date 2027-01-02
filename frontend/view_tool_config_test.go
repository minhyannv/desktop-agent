package frontend

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"desktop-agent/backend"
)

// 内置工具只有存在独立配置的才展示齿轮；齿轮位于开关左侧以保持所有开关右对齐，
// 点击打开以工具名命名的配置弹窗。
func TestToolConfigGearOpensDialog(t *testing.T) {
	app, fake := newTestApp("tools")
	fake.tools = []backend.ToolInfo{
		{Name: "send_email", Description: "发送邮件", Enabled: true},
		{Name: "web_search", Description: "联网搜索", Enabled: true},
		{Name: "get_current_time", Description: "查询当前时间", Enabled: true},
		{Name: "bash", Description: "执行命令", Enabled: true},
	}
	app.snapshots.tools = fake.tools
	tt := ui.NewTester(app.view, 1000, 760)
	expectLabel(t, tt, "配置 get_current_time", false)

	if err := tt.Click("配置 send_email"); err != nil {
		t.Fatalf("点击 send_email 配置按钮：%v", err)
	}
	if !app.toolPanel.configOpen || app.toolPanel.configTool != "send_email" {
		t.Fatalf("应打开 send_email 配置弹窗: open=%v tool=%q", app.toolPanel.configOpen, app.toolPanel.configTool)
	}
	expectLabel(t, tt, "SMTP 服务器", true)
	expectLabel(t, tt, "发送测试邮件", true)

	// 填写完整 SMTP 后保存：应写入后端并关闭弹窗。
	app.settings.smtpDraft = backend.SMTPConfig{Host: "smtp.test", User: "u@test.com", Password: "pw"}
	app.settings.smtpPortDraft = "465"
	_ = renderChatView(app, 1000, 760)
	tt = ui.NewTester(app.view, 1000, 760)
	if err := tt.Click("保存"); err != nil {
		t.Fatalf("点击保存：%v", err)
	}
	if len(fake.smtpSet) != 1 || fake.smtpSet[0].Host != "smtp.test" {
		t.Fatalf("SMTP 未保存: %+v", fake.smtpSet)
	}
	if app.toolPanel.configOpen || app.toolPanel.configTool != "" {
		t.Fatalf("保存成功后应关闭配置弹窗: open=%v tool=%q", app.toolPanel.configOpen, app.toolPanel.configTool)
	}

	// web_search 打开独立配置弹窗。
	app.openToolConfig("web_search")
	if !app.toolPanel.configOpen || app.toolPanel.configTool != "web_search" {
		t.Fatalf("应打开 web_search 配置弹窗: open=%v tool=%q", app.toolPanel.configOpen, app.toolPanel.configTool)
	}
	_ = renderChatView(app, 1000, 760)
	tt = ui.NewTester(app.view, 1000, 760)
	expectLabel(t, tt, "配置 web_search", true)
	expectLabel(t, tt, "后端", true)
}

// 设置页不再重复承载工具自身配置，只保留跨工具策略与自动化参数。
func TestToolConfigNotDuplicatedInSettings(t *testing.T) {
	app, _ := newTestApp("settings")
	app.settings.tab = 1
	app.openSettings()
	tt := renderChatView(app, 1000, 760)
	if tt.HasText("联网搜索") || tt.HasText("邮件发送") || tt.HasText("时区") {
		t.Fatal("设置页不应再展示联网搜索/邮件发送/时区配置")
	}
}

// 非工具弹窗打开时拒绝打开工具配置，保持普通弹窗互斥。
func TestToolConfigDialogMutualExclusion(t *testing.T) {
	app, _ := newTestApp("tools")
	app.openSettings()
	app.openToolConfig("send_email")
	if app.toolPanel.configOpen || !strings.Contains(app.notice.notice, "请先关闭当前弹窗") {
		t.Fatalf("设置打开时不应叠开工具配置: open=%v notice=%q", app.toolPanel.configOpen, app.notice.notice)
	}
}
