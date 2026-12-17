package frontend

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"
)

// toolTabs 渲染工具页子标签（内置工具 / MCP 服务器），点击切换 a.toolPanel.tab。
func (a *chatApp) toolTabs(c *ui.Context) {
	tabs := []struct {
		id    string
		label string
	}{
		{"builtin", fmt.Sprintf("内置工具 %d", len(a.snapshots.tools))},
		{"mcp", fmt.Sprintf("MCP 服务器 %d", len(a.snapshots.mcps))},
	}
	active := a.toolPanel.tab
	if active == "" {
		active = "builtin"
	}
	ui.Row(c).Gap(8).Children(func() {
		for _, tb := range tabs {
			label := tb.label
			var btn ui.Element
			if active == tb.id {
				// 标签选中态用次级按钮：主按钮样式留给真正的「提交」动作。
				btn = components.Button(c, label, components.ButtonSecondary)
			} else {
				btn = components.Button(c, label, components.ButtonGhost)
			}
			if btn.Clicked() {
				a.toolPanel.tab = tb.id
			}
		}
	})
}

// toolsView 渲染工具面板：页头 + 子标签，在「内置工具」与「MCP 服务器」
// 两屏间切换；两屏各自独立成函数，单页密度可控。
func (a *chatApp) toolsView(c *ui.Context) {
	t := c.Theme()
	a.lists.toolList.Key = func(i int) any { return a.snapshots.tools[i].Name }

	pageLayout(c, func() {
		pageHeader(c, "工具", fmt.Sprintf("%d 个内置 · %d 个 MCP 服务器", len(a.snapshots.tools), len(a.snapshots.mcps)), nil)

		// 回合进行中：开关立即写入配置，但当前回合的工具池不会重组。
		if a.runningNow() {
			components.Text(c, "回合进行中：开关立即保存，当前回合继续使用已组装的工具池，下一回合生效。").
				FontSize(fontCaption).TextColor(t.Warning)
		}

		a.toolTabs(c)

		if a.toolPanel.tab == "mcp" {
			a.mcpServersPanel(c)
			a.mcpAddForm(c)
		} else {
			a.builtinToolsPanel(c)
		}
	})
}

// builtinToolsPanel 渲染内置工具列表：名称 + 描述 + 启用开关。
func (a *chatApp) builtinToolsPanel(c *ui.Context) {
	if len(a.snapshots.tools) == 0 {
		emptyState(c, lucide.Wrench(), "没有可用的内置工具。", "", nil)
		return
	}
	components.Text(c, "内置工具").FontSize(fontBody).Bold()
	components.List(c, &a.lists.toolList, len(a.snapshots.tools), func(i int) {
		tool := a.snapshots.tools[i]
		capabilityCard(c, tool.Name, tool.Description, !tool.Enabled, func(c *ui.Context) {
			components.Switch(c, a.toggles.toolOn.ptr(tool.Name, tool.Enabled), "启用 "+tool.Name,
				components.SwitchOptions{HideLabel: true, Compact: true})
		})
		a.toggles.toolOn.commit(tool.Name, func(on bool) {
			if err := a.backend.SetToolEnabled(tool.Name, on); err != nil {
				a.showNotice("工具开关保存失败："+err.Error(), false)
			}
		})
	}).Grow(1).Gap(8)
}
