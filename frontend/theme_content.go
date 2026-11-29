// theme_content.go：内容优先主题 —— 保留 Onevra 配色，只放宽密度与阅读度量。
package frontend

import (
	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/theme"
)

// contentTheme 返回内容优先版主题。配色、语义色完全沿用 Onevra；
// 只调整间距基准、正文字号、圆角与滚动条，使长文与列表更易读。
// 高对比模式保留系统强调的滚动条颜色，不在此压淡。
func contentTheme(c *ui.Context) *ui.Theme {
	t := theme.Onevra(c)
	t.Spacing = 5
	if t.FontSize < 14 {
		t.FontSize = 14
	}
	t.Radius = 10
	t.ScrollbarWidth = 8
	if !c.Preferences().HighContrast {
		t.Scrollbar = t.Text.Alpha(.16)
	}
	t.FocusRingWidth = 2
	t.FocusRingOffset = 2
	return t
}
