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
		ui.Column(c).MaxWidth(pageWidth).Fill().Padding(space28, 0, space24, 0).Gap(space24).Children(body)
	})
}

// pageHeader 渲染页头：标题 + 可选副标题，右侧放页面级操作。
func pageHeader(c *ui.Context, title, subtitle string, actions func()) {
	t := c.Theme()
	ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(space16).Children(func() {
		ui.Column(c).Grow(1).MinWidth(180).Gap(space4).Children(func() {
			components.Text(c, title).FontSize(fontPage).Bold()
			if subtitle != "" {
				components.Text(c, subtitle).FontSize(fontCaption).TextColor(t.TextMuted)
			}
		})
		if actions != nil {
			ui.Row(c).Shrink(0).Wrap().AlignItems(ui.Center).Gap(controlGap).Children(actions)
		}
	})
}

// searchBoxWidth 是列表页搜索框的统一宽度。
const searchBoxWidth = 280

// listSearch 渲染列表页统一的搜索框：位于页头下方，宽度一致。
func listSearch(c *ui.Context, value *string, placeholder string) {
	listSearchOnChange(c, value, placeholder, nil)
}

// listSearchOnChange 同 listSearch，并在输入变化后触发 onChange（用于异步搜索）。
func listSearchOnChange(c *ui.Context, value *string, placeholder string, onChange func()) {
	box := components.TextBox(c, value, components.TextBoxOptions{}).
		Placeholder(placeholder).Width(searchBoxWidth)
	if onChange != nil {
		box = box.OnChange(onChange)
	}
}
