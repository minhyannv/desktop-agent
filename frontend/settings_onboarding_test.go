package frontend

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"desktop-agent/backend"
)

// 配置引导闭环：已有模型时操作行出现「开始对话」，无未保存修改时点击关闭设置并回到对话页。
func TestSettingsStartChatClosesSettings(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg.Models = []backend.ModelEntry{{Name: "m1", BaseURL: "https://x", APIKey: "k"}}
	fake.cfg.ActiveModel = "m1"
	app.openSettings()
	tt := ui.NewTester(app.view, 1000, 760)
	if err := tt.Click("开始对话"); err != nil {
		t.Fatalf("开始对话按钮缺失: %v", err)
	}
	if app.settings.open {
		t.Fatal("点击开始对话后设置弹窗应关闭")
	}
	if app.nav != "chat" {
		t.Fatalf("nav = %q, want chat", app.nav)
	}
}

// 还有未保存修改时点击「开始对话」不静默丢弃草稿：设置保持打开并给出提示。
func TestSettingsStartChatBlockedWhenDirty(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg.Models = []backend.ModelEntry{{Name: "m1", BaseURL: "https://x", APIKey: "k"}}
	fake.cfg.ActiveModel = "m1"
	app.openSettings()
	_ = renderChatView(app, 1000, 760)
	app.settings.draft.models[0].name = "changed"

	tt := ui.NewTester(app.view, 1000, 760)
	if err := tt.Click("开始对话"); err != nil {
		t.Fatalf("开始对话按钮缺失: %v", err)
	}
	if !app.settings.open || app.nav != "settings" {
		t.Fatalf("有未保存修改时不应离开设置: open=%v nav=%q", app.settings.open, app.nav)
	}
	if app.notice.notice == "" {
		t.Fatal("应提示先保存再开始对话")
	}
}

// 没有模型时模型面板给出分步配置引导，有 Provider 后提示添加模型。
func TestModelsPanelShowsSetupStepsWhenEmptyModels(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg = backend.ConfigInfo{}
	app.openSettings()
	tt := ui.NewTester(app.view, 1000, 760)
	expectLabel(t, tt, "尚未添加 Provider：在上方选择服务商后点击「+ 添加 Provider」。", true)

	app.addProvider("openai")
	// 造出「有 Provider 无模型」的中间状态：保留 Provider、清空模型行后重新渲染。
	app.settings.draft.models = nil
	_ = renderChatView(app, 1000, 760)
	tt = ui.NewTester(app.view, 1000, 760)
	expectLabel(t, tt, "配置步骤：① 点「+ 添加模型」 ② 填模型 ID ③ 点「测试连接」确认连通 ④ 点「保存」后「开始对话」", true)
}
