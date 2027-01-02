package frontend

import (
	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
)

// pageWidth 是对话页的内容栅格宽度（适合长文本阅读）；管理列表页用 widePageWidth 避免宽屏两侧留白、卡内拥挤。
const (
	pageWidth     = 720
	widePageWidth = 1020
)

// pageLayout 渲染对话流等阅读型页面骨架（限宽 720 居中）。
func pageLayout(c *ui.Context, body func()) {
	pageLayoutWidth(c, pageWidth, body)
}

// widePageLayout 渲染管理列表页骨架（限宽 1020 居中，多字段卡片不易折行）。
func widePageLayout(c *ui.Context, body func()) {
	pageLayoutWidth(c, widePageWidth, body)
}

func pageLayoutWidth(c *ui.Context, width float32, body func()) {
	// 外层常驻左右安全边距（24px），内层再按 MaxWidth 居中：
	// 仅靠 MaxWidth 留白会在内容区宽度 <= width 时归零（如默认 1080 窗口内容区 860 小于管理页 1020），
	// 导致标题/卡片直接贴在侧栏分隔线上；外层固定 gutter 保证任何窗口宽度与侧栏拖拽宽度下都有留白。
	ui.Column(c).Fill().Padding(0, space24, 0, space24).AlignItems(ui.Center).Children(func() {
		ui.Column(c).MaxWidth(width).Fill().Padding(space28, 0, space24, 0).Gap(space24).Children(body)
	})
}

// scrollView 是应用标准的滚动容器：在 MyGo/OneVra ScrollView 之上统一在右侧
// 预留悬浮滚动条的 gutter（主题 ScrollbarWidth=8 + 6 间隙），避免全宽输入框、
// 卡片、勾选列表的右边缘被覆盖式滚动条压住。所有内部滚动区域都应通过它创建，
// 而不是直接调用 components.ScrollView（见 TestScrollViewsUseStandardGutter）。
func scrollView(c *ui.Context) ui.Element {
	return components.ScrollView(c, components.ScrollViewOptions{}).Padding(0, scrollViewGutter, 0, 0)
}

// scrollList 是应用标准的虚拟列表：与 scrollView 保持同一套右侧 gutter，
// 让滚动条滑块和卡片右边缘的相对位置在所有页面一致，不压住卡片内容。
// 业务代码应通过它创建 List，而不是直接调用 components.List。
func scrollList(c *ui.Context, state *components.ListState, count int, row func(int)) ui.Element {
	return components.List(c, state, count, row).Padding(0, scrollViewGutter, 0, 0)
}

// scrollFollowList 是直接使用 MyGo ListState 的标准列表包装（用于需要 FollowEnd/AtEnd 的流式区域）：
// 与 scrollList 共用同一套右侧 gutter，避免滚动条覆盖内容。
func scrollFollowList(c *ui.Context, state *ui.ListState, count int, row func(int)) ui.Element {
	return ui.List(c, state, count, row).Padding(0, scrollViewGutter, 0, 0)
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
		box.OnChange(onChange)
	}
}
