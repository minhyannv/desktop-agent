package frontend

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components/chat"
)

// 会话列表由左侧工作区侧栏承载，对话区页头不再提供历史抽屉或新建任务入口。
func TestSessionBarHasNoHistoryDrawerEntry(t *testing.T) {
	app, _ := newTestApp("chat")
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(contentTheme(c))
		app.sessionBar(c)
	}, 900, 120)
	expectLabel(t, tt, "历史对话", false)
	expectLabel(t, tt, "新建任务", false)
	expectLabel(t, tt, "对话", true)
}

func TestCopyTextEmptyShowsFailureWithoutClipboard(t *testing.T) {
	app, _ := newTestApp("chat")
	app.copyText("   ", "已复制回复")
	if app.notice.noticeOK || app.notice.notice == "" {
		t.Errorf("空内容复制应失败并提示: %q ok=%v", app.notice.notice, app.notice.noticeOK)
	}
}

// 页头回合数只统计真实回合，不把系统提示行（压缩说明等）算作回合。
func TestSessionHeaderCountsOnlyTurns(t *testing.T) {
	app, _ := newTestApp("chat")
	app.chat.entries = append(app.chat.entries, convEntry{system: "系统提示"})
	app.appendTurn("第一回合", chat.Completed)
	app.chat.entries = append(app.chat.entries, convEntry{system: "压缩提示"})
	app.appendTurn("第二回合", chat.Completed)

	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(contentTheme(c))
		app.view(c)
	}, 1000, 700)
	expectLabel(t, tt, "2 个回合", true)
	if tt.HasText("4 个回合") {
		t.Error("系统提示行不应计入回合数")
	}
}
