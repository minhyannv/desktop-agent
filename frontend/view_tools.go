package frontend

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"

	"desktop-agent/backend"
)

// toolTabs 渲染工具页子标签（内置工具 / MCP 服务器），点击切换 a.toolPanel.tab。
func (a *chatApp) toolTabs(c *ui.Context) {
	tabs := []struct {
		id    string
		label string
	}{
		{"builtin", fmt.Sprintf(trText("内置工具 %d"), len(a.snapshots.tools))},
		{"mcp", fmt.Sprintf(trText("MCP 服务器 %d"), len(a.snapshots.mcps))},
	}
	active := a.toolPanel.tab
	if active == "" {
		active = "builtin"
	}
	ui.Row(c).Gap(controlGap).Children(func() {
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

	widePageLayout(c, func() {
		pageHeader(c, trText("工具"), fmt.Sprintf(trText("%d 个内置 · %d 个 MCP 服务器"), len(a.snapshots.tools), len(a.snapshots.mcps)), nil)

		// 回合进行中：开关立即写入配置，但当前回合的工具池不会重组。
		if a.runningNow() {
			components.Text(c, trText("回合进行中：改动即时保存，下一回合生效。")).
				FontSize(fontCaption).TextColor(t.Warning)
		}

		a.toolTabs(c)

		if a.toolPanel.tab == "mcp" {
			a.mcpServersPanel(c)
		} else {
			a.builtinToolsPanel(c)
		}
	})
}

// builtinToolGroupOrder 是内置工具分组的展示顺序。
var builtinToolGroupOrder = []string{"文件与执行", "产物", "网络", "定时任务", "技能与记忆", "协作与上下文", "其他"}

// builtinToolGroup 把内置工具映射到面向用户的分组；未知工具归「其他」，
// 后端新增工具时无需改前端也不会丢失。
func builtinToolGroup(name string) string {
	switch name {
	case "bash", "read_file", "write_file", "edit_file", "glob", "grep":
		return "文件与执行"
	case "save_artifact", "load_artifact", "list_artifacts", "list_artifact_versions", "delete_artifact":
		return "产物"
	case "web_fetch", "web_search", "send_email":
		return "网络"
	case "create_schedule_task", "list_schedule_tasks", "delete_schedule_task":
		return "定时任务"
	case "list_skills", "load_skill", "load_skill_resource", "memory_read", "memory_write":
		return "技能与记忆"
	case "ask_user", "todo_write", "spawn_subagent", "compact", "get_current_time":
		return "协作与上下文"
	default:
		return "其他"
	}
}

// builtinToolRow 是分组后列表的一行：group 非空表示分组标题行，否则是工具卡。
type builtinToolRow struct {
	key   string
	group string
	tool  backend.ToolInfo
}

// buildBuiltinToolRows 把过滤后的工具按分组展开为扁平行列表（供 List 渲染）。
func buildBuiltinToolRows(tools []backend.ToolInfo) []builtinToolRow {
	byGroup := make(map[string][]backend.ToolInfo, len(builtinToolGroupOrder))
	for _, tool := range tools {
		g := builtinToolGroup(tool.Name)
		byGroup[g] = append(byGroup[g], tool)
	}
	rows := make([]builtinToolRow, 0, len(tools)+len(builtinToolGroupOrder))
	for _, group := range builtinToolGroupOrder {
		items := byGroup[group]
		if len(items) == 0 {
			continue
		}
		rows = append(rows, builtinToolRow{key: "group:" + group, group: group})
		for _, tool := range items {
			rows = append(rows, builtinToolRow{key: "tool:" + tool.Name, tool: tool})
		}
	}
	return rows
}

// builtinToolsPanel 渲染内置工具列表：搜索过滤 + 分组标题 + 工具卡（名称 / 描述 / 启用开关）。
func (a *chatApp) builtinToolsPanel(c *ui.Context) {
	t := c.Theme()
	if len(a.snapshots.tools) == 0 {
		emptyState(c, lucide.Wrench(), trText("没有可用的内置工具"), trText("请检查后端工具注册或重启应用。"), "", nil)
		return
	}
	listSearch(c, &a.lists.toolSearch, trText("搜索名称 / 描述"))
	filtered := filterByKey(a.snapshots.tools, a.lists.toolSearch, func(tool backend.ToolInfo) string {
		return tool.Name + " " + tool.Description
	})
	if len(filtered) == 0 {
		emptyState(c, lucide.Wrench(), trText("没有匹配的工具"), trText("换个关键词，或清空搜索。"),
			trText("清空搜索"), func() { a.lists.toolSearch = "" })
		return
	}
	rows := buildBuiltinToolRows(filtered)
	a.lists.toolList.Key = func(i int) any { return rows[i].key }
	scrollList(c, &a.lists.toolList, len(rows), func(i int) {
		row := rows[i]
		if row.group != "" {
			components.Text(c, trText(row.group)).FontSize(fontCaption).Bold().TextColor(t.TextMuted).
				Padding(space8, space2, 0, space2)
			return
		}
		tool := row.tool
		capabilityCard(c, tool.Name, tool.Description, !tool.Enabled, func(c *ui.Context) {
			if toolHasConfig(tool.Name) {
				if btn := components.IconButton(c, lucide.Settings(), trText("配置")+" "+tool.Name, components.IconButtonCompact); btn.Clicked() {
					a.openToolConfig(tool.Name)
				}
			}
			appSwitch(c, a.toggles.toolOn.ptr(tool.Name, tool.Enabled), trText("启用 ")+tool.Name, a.toggles.toolOn.isPending(tool.Name), func(on bool) {
				a.saveBoolToggle(&a.toggles.toolOn, tool.Name, on, &a.domains.tools, func() error {
					return a.backend.SetToolEnabled(tool.Name, on)
				}, trText("工具开关保存失败"))
			})
		})
	}).Grow(1).Gap(space8)
}
