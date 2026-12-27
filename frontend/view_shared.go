package frontend

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
)

// capabilityCard 渲染能力条目卡片：名称 + 禁用徽标 + 描述 + 尾部控件。
// 内置工具/技能/记忆三处共用，卡片样式与布局收敛到一处。
func capabilityCard(c *ui.Context, name, desc string, disabled bool, trailing func(*ui.Context)) {
	capabilityCardLines(c, name, desc, disabled, 0, trailing)
}

// capabilityCardLines 同 capabilityCard，但限制描述行数（maxLines > 0 时生效），
// 用于记忆正文等长文本的摘要展示，避免单条撑高整个列表。
func capabilityCardLines(c *ui.Context, name, desc string, disabled bool, maxLines int, trailing func(*ui.Context)) {
	t := c.Theme()
	ui.Box(c).Padding(cardPadY, cardPadX).Radius(cardRadius).Background(t.Surface).Border(1, t.Border).Gap(space4).Children(func() {
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, name).FontSize(fontSmall).Bold().Grow(1).MinWidth(0)
			if disabled {
				components.Badge(c, trText("已禁用"), components.BadgeOptions{Tone: components.BadgeWarning})
			}
			if trailing != nil {
				trailing(c)
			}
		})
		if desc != "" {
			if maxLines > 0 {
				components.Text(c, desc).FontSize(fontCaption).TextColor(t.TextMuted).
					Selectable().MaxLines(maxLines).Ellipsis("…")
			} else {
				components.Text(c, desc).FontSize(fontCaption).TextColor(t.TextMuted).Selectable()
			}
		}
	})
}

// cardMenuButton 渲染卡片右端统一的「⋯」溢出菜单：编辑、删除等低频操作收进菜单，
// 删除项由调用方标 Danger；高频开关与主操作直接展示在卡片上。
func cardMenuButton(c *ui.Context, items func(m *ui.Menu)) {
	ui.PopoverMenuButton(c, "⋯", items, ui.PopoverMenuButtonOptions{})
}

// filterByKey 按搜索词过滤列表（技能/记忆搜索共用）：
// key 提取每项的匹配文本（调用方拼接名称/描述等字段），
// 大小写不敏感子串匹配；空搜索词原样返回。
func filterByKey[T any](items []T, q string, key func(T) string) []T {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return items
	}
	filtered := make([]T, 0, len(items))
	for _, it := range items {
		if strings.Contains(strings.ToLower(key(it)), q) {
			filtered = append(filtered, it)
		}
	}
	return filtered
}
