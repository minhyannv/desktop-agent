package frontend

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// 侧栏与右侧内容之间必须始终保留水平安全留白：即使内容区很窄或宽版管理页 maxWidth 超出内容区宽度，
// 页面标题/正文起点也不能贴在侧栏分隔线（内容区 x=0）上。模拟 Shell 的 Left(220) + Content(w)。
func TestSidebarContentKeepsHorizontalGutter(t *testing.T) {
	for _, w := range []float32{600, 860, 1200} {
		app, _ := newTestApp("tools")
		app.toolPanel.tab = "builtin"
		contentLeft := float32(220)
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Row(c).Size(w+220, 740).Children(func() {
				ui.Column(c).Width(220).FillHeight()
				ui.Column(c).Width(w).FillHeight().Children(func() { app.view(c) })
			})
		}, int(w+220), 740)
		r, ok := tt.Find("0 个内置 · 0 个 MCP 服务器")
		if !ok {
			t.Fatalf("contentW=%.0f 未找到管理页副标题文本", w)
		}
		leftGap := r.X - contentLeft
		if leftGap < space24-0.5 {
			t.Errorf("contentW=%.0f 左侧间距 = %.1f，小于安全边距 %.0f（贴侧栏）", w, leftGap, space24)
		}
		// 对称检查右侧留白：文本框右缘距内容区右缘也应留出安全边距。
		rightGap := (contentLeft + w) - (r.X + r.W)
		if rightGap < space24-0.5 {
			t.Errorf("contentW=%.0f 右侧间距 = %.1f，小于安全边距 %.0f", w, rightGap, space24)
		}
	}
}
