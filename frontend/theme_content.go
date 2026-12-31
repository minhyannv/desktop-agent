package frontend

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/theme"
)

// 设计令牌集中字号、间距与圆角，页面统一从这里取值。
const (
	// 间距刻度：按 2px 步进覆盖实际使用中的全部档位（1/2/4/6/8/10/…/28）。
	space1  float32 = 1
	space2  float32 = 2
	space4  float32 = 4
	space6  float32 = 6
	space8  float32 = 8
	space10 float32 = 10
	space12 float32 = 12
	space14 float32 = 14
	space16 float32 = 16
	space18 float32 = 18
	space20 float32 = 20
	space22 float32 = 22
	space24 float32 = 24
	space28 float32 = 28

	fontCaption float32 = 12 // 次要说明、状态行
	fontSmall   float32 = 13 // 密集正文、卡片内标题
	fontBody    float32 = 14 // 正文字号（主题基准）
	fontDialog  float32 = 18 // 模态弹窗标题
	fontPage    float32 = 20 // 页面标题

	// 圆角刻度：圆点 / 嵌套小容器 / 内层卡片（与 t.Radius 一致）/ 卡片 / 浮层大面板。
	radiusDot  float32 = 3
	radiusSM   float32 = 8
	radiusMD   float32 = 10
	cardRadius float32 = 12
	radiusLG   float32 = 14

	cardPadY   = space14 // 卡片纵向内边距（能力卡 / 任务卡 / 设置卡统一）
	cardPadX   = space18 // 卡片横向内边距
	controlGap = space8  // 控件与操作行统一间距
	sectionGap = space12 // 弹窗内分组间距
	// scrollViewGutter 为悬浮滚动条预留的右侧内边距：主题滚动条宽 8，再留 6 间隙，
	// 保证全宽输入框/卡片/按钮的右边缘不被覆盖式滚动条压住。
	scrollViewGutter = space14
)

// contentTheme 返回内容优先版主题。配色、语义色完全沿用 Onevra；
// 只调整间距基准、正文字号、圆角与滚动条，使长文与列表更易读。
// 高对比模式保留系统强调的滚动条颜色，不在此压淡。
func contentTheme(c *ui.Context) *ui.Theme {
	t := theme.Onevra(c)
	t.Spacing = 5
	if t.FontSize < fontBody {
		t.FontSize = fontBody
	}
	t.Radius = 10
	// 浅色主题下次要文字刚过 AA 下限，随正文方向略加深提升可读性。
	t.TextMuted = t.TextMuted.Mix(t.Text, .12)
	t.ScrollbarWidth = 8
	if !c.Preferences().HighContrast {
		t.Scrollbar = t.Text.Alpha(.16)
	}
	t.FocusRingWidth = 2
	t.FocusRingOffset = 2
	// 悬浮提示缩短到 250ms：默认 600ms 太久，图标按钮容易被误认为没有提示。
	t.TooltipDelay = 250 * time.Millisecond
	return t
}
