package frontend

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
)

// capabilityCard 渲染能力条目卡片：名称 + 禁用徽标 + 描述 + 尾部控件。
// 内置工具/技能/记忆三处共用，卡片样式与布局收敛到一处。
func capabilityCard(c *ui.Context, name, desc string, disabled bool, trailing func(*ui.Context)) {
	t := c.Theme()
	ui.Box(c).Padding(14, 18).Radius(cardRadius).Background(t.Surface).Border(1, t.Border).Gap(4).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			components.Text(c, name).FontSize(fontSmall).Bold().Grow(1)
			if disabled {
				components.Badge(c, "已禁用", components.BadgeOptions{Tone: components.BadgeWarning})
			}
			if trailing != nil {
				trailing(c)
			}
		})
		if desc != "" {
			components.Text(c, desc).FontSize(fontCaption).TextColor(t.TextMuted).Selectable()
		}
	})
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
