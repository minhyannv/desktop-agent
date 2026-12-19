package frontend

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/theme"
)

// 设计令牌集中字号、间距与圆角，页面统一从这里取值。
const (
	spaceXS float32 = 4
	spaceSM float32 = 8
	spaceMD float32 = 12
	spaceLG float32 = 16
	spaceXL float32 = 24

	fontCaption float32 = 12 // 次要说明、状态行
	fontSmall   float32 = 13 // 密集正文、卡片内标题
	fontBody    float32 = 14 // 正文字号（主题基准）
	fontTitle   float32 = 15 // 分组标题
	fontDialog  float32 = 18 // 模态弹窗标题
	fontPage    float32 = 20 // 页面标题

	cardRadius float32 = 12 // 卡片圆角；控件圆角走 t.Radius(=10)
	cardPadY   float32 = 14 // 卡片纵向内边距（能力卡 / 任务卡 / 设置卡统一）
	cardPadX   float32 = 18 // 卡片横向内边距
	controlGap float32 = 8  // 控件与操作行统一间距
	sectionGap float32 = 12 // 弹窗内分组间距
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
