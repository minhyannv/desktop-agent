// view_capability_shared.go：能力面板的共享组件 —— 开关图构建、
// 能力卡片、搜索过滤与技能/记忆共用的表单浮层。
package frontend

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"

	"desktop-agent/backend/mcp"
)

// ptrBoolMap 把 *bool 映射解引用为值映射。
func ptrBoolMap(m map[string]*bool) map[string]bool {
	out := make(map[string]bool, len(m))
	for k, v := range m {
		if v != nil {
			out[k] = *v
		}
	}
	return out
}

// buildMCPToggles 从 MCP 服务器快照构建服务器级与逐工具开关图。
// applyStateSnapshots（快照变化重建）是唯一调用方：两份图的构建规则只此一处。
func buildMCPToggles(servers []mcp.MCPServerStatus) (on, toolOn map[string]*bool) {
	on = make(map[string]*bool, len(servers))
	toolOn = make(map[string]*bool)
	for _, s := range servers {
		v := s.Enabled
		on[s.Name] = &v
		for _, tool := range s.ToolNames {
			tv := !s.ToolDis[tool]
			toolOn[s.Name+"|"+tool] = &tv
		}
	}
	return on, toolOn
}

// capabilityCard 渲染能力条目卡片：名称 + 禁用徽标 + 描述 + 尾部控件。
// 内置工具/技能/记忆三处共用，卡片样式与布局收敛到一处。
func capabilityCard(c *ui.Context, name, desc string, disabled bool, trailing func(*ui.Context)) {
	t := c.Theme()
	ui.Box(c).Padding(10, 12).Radius(10).Background(t.Surface).Gap(4).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			components.Text(c, name).FontSize(13).Bold().Grow(1)
			if disabled {
				components.Badge(c, "已禁用", components.BadgeOptions{Tone: components.BadgeWarning})
			}
			if trailing != nil {
				trailing(c)
			}
		})
		if desc != "" {
			components.Text(c, desc).FontSize(12).TextColor(t.TextMuted).Selectable()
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

// formDialogOptions 是技能/记忆「新建/编辑」表单浮层的参数集
// （此前 9 个位置参数收敛为结构体，调用处按名可读）。
type formDialogOptions struct {
	open            *bool             // 浮层开关（Esc / 取消只收起，草稿保留）
	title           string            // 标题
	renderFields    func(*ui.Context) // 自定义字段区（nil = 只渲染正文框）
	body            *string           // 多行正文绑定
	bodyLabel       string            // 正文区标签
	bodyPlaceholder string            // 正文占位文案
	errMsg          string            // 就地错误（空 = 不渲染）
	onSave          func()            // 「保存」回调
}

// formDialog 渲染技能/记忆共用的「新建/编辑」表单浮层：
// 标题 + 自定义字段区 + 多行正文框 + 就地错误 + 取消/保存。
// Esc / 取消只是收起且保留草稿：重开同一目标时恢复未保存内容。
// 面板样式经 frameDialog 收敛（此前两处对话框各自复制粘贴同一套 DialogBase 样式）。
func (a *chatApp) formDialog(c *ui.Context, opts formDialogOptions) {
	frameDialog(c, opts.open, 560, func() {
		t := c.Theme()
		ui.Column(c).FillWidth().Gap(12).Children(func() {
			components.Text(c, opts.title).FontSize(15).Bold()
			if opts.renderFields != nil {
				opts.renderFields(c)
			}
			components.Text(c, opts.bodyLabel).FontSize(13).TextColor(t.TextMuted)
			components.TextBox(c, opts.body, components.TextBoxOptions{Multiline: true}).
				Placeholder(opts.bodyPlaceholder).Height(220).Grow(1)
			if opts.errMsg != "" {
				components.Text(c, opts.errMsg).FontSize(12).TextColor(t.Danger).Selectable()
			}
			ui.Row(c).FillWidth().Justify(ui.End).Gap(8).Children(func() {
				if components.Button(c, "取消", components.ButtonOutline).Clicked() {
					*opts.open = false
				}
				if components.Button(c, "保存", components.ButtonPrimary).Clicked() {
					opts.onSave()
				}
			})
		})
	})
}

// capField 渲染一行「标签 + 单行输入框」（技能/记忆编辑对话框共用）。
func (a *chatApp) capField(c *ui.Context, label string, value *string, placeholder string) {
	t := c.Theme()
	ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
		components.Text(c, label).FontSize(13).TextColor(t.TextMuted).Width(110)
		components.TextBox(c, value, components.TextBoxOptions{}).Placeholder(placeholder).Grow(1)
	})
}
