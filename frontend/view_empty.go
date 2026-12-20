package frontend

import (
	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
)

// emptyState 渲染空状态：居中图标 + 标题 + 说明 + 可选操作按钮。
// 说明用于给出下一步引导，避免只有一句冷冰冰的空提示。
func emptyState(c *ui.Context, icon *ui.SVG, title, hint, actionLabel string, onAction func()) {
	t := c.Theme()
	ui.Column(c).FillWidth().Grow(1).AlignItems(ui.Center).Justify(ui.Center).Gap(space10).
		Padding(24).Children(func() {
		components.Icon(c, icon).Size(32, 32).TextColor(t.TextMuted)
		components.Text(c, title).FontSize(fontBody).Bold().TextColor(t.Text).TextAlign(ui.Center)
		if hint != "" {
			components.Text(c, hint).FontSize(fontCaption).TextColor(t.TextMuted).
				TextAlign(ui.Center).MaxWidth(420)
		}
		if actionLabel != "" && onAction != nil {
			if components.Button(c, actionLabel, components.ButtonSecondary).Clicked() {
				onAction()
			}
		}
	})
}
