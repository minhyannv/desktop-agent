// view_page.go：全页面共用的内容优先骨架与排版组件。
// 统一 720 栅格，与 onevra 对话流 ContentWidth 对齐，避免逐页宽度漂移。
package frontend

import (
	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
)

// pageWidth 是所有页面的内容栅格宽度：与对话流、输入区同宽。
const pageWidth = 720

// pageLayout 渲染统一页面骨架：全宽背景上叠一列限宽居中的内容，
// 由页面自己提供页头与区块。内容超出高度时由页面内部列表滚动。
func pageLayout(c *ui.Context, body func()) {
	ui.Column(c).Fill().AlignItems(ui.Center).Children(func() {
		ui.Column(c).MaxWidth(pageWidth).Fill().Padding(28, 0, 24, 0).Gap(24).Children(body)
	})
}

// pageHeader 渲染页头：标题 + 可选副标题，右侧放页面级操作。
func pageHeader(c *ui.Context, title, subtitle string, actions func()) {
	t := c.Theme()
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(16).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
			components.Text(c, title).FontSize(fontPage).Bold()
			if subtitle != "" {
				components.Text(c, subtitle).FontSize(fontCaption).TextColor(t.TextMuted)
			}
		})
		if actions != nil {
			ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(8).Children(actions)
		}
	})
}
