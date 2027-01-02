package frontend

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"desktop-agent/backend"
)

// 没有模型时模型面板给出简短的空状态占位，避免堆叠配置步骤说明。
func TestModelsPanelShowsSetupStepsWhenEmptyModels(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg = backend.ConfigInfo{}
	app.openSettings()
	tt := ui.NewTester(app.view, 1000, 760)
	expectLabel(t, tt, "尚未添加 Provider", true)

	app.addProvider("openai")
	// 造出「有 Provider 无模型」的中间状态：保留 Provider、清空模型行后重新渲染。
	app.settings.draft.models = nil
	_ = renderChatView(app, 1000, 760)
	tt = ui.NewTester(app.view, 1000, 760)
	expectLabel(t, tt, "尚未添加模型", true)
}
