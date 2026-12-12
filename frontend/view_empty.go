// view_empty.go：共享空状态组件（各面板「还没有内容」时的占位渲染）。
package frontend

import (
	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
)

// emptyState 渲染空状态：居中图标 + 一句话 + 填充动作。
func emptyState(c *ui.Context, icon *ui.SVG, text, actionLabel string, onAction func()) {
	t := c.Theme()
	ui.Column(c).FillWidth().Grow(1).AlignItems(ui.Center).Justify(ui.Center).Gap(12).
		Padding(24).Children(func() {
		components.Icon(c, icon).Size(32, 32).TextColor(t.TextMuted)
		components.Text(c, text).FontSize(fontBody).TextColor(t.TextMuted)
		if actionLabel != "" {
			if components.Button(c, actionLabel, components.ButtonSecondary).Clicked() {
				onAction()
			}
		}
	})
}
