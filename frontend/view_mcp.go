package frontend

import (
	"desktop-agent/backend"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"
)

// mcpServersPanel 渲染 MCP 服务器列表容器：页头（搜索与折叠的新增入口）、
// 空态提示、按需展开的新增表单与 List 装配；单个服务器卡在 mcpServerCard。
func (a *chatApp) mcpServersPanel(c *ui.Context) {
	mcpSearch := a.lists.mcpSearch
	mcps := filterByKey(a.snapshots.mcps, mcpSearch, func(s backend.MCPServerStatus) string {
		return s.Name + " " + s.Transport + " " + s.Endpoint + " " + strings.Join(s.ToolNames, " ")
	})
	ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(controlGap).Children(func() {
		components.Text(c, "MCP 服务器").FontSize(fontBody).Bold().Grow(1)
		label, variant := "新增服务器", components.ButtonOutline
		if a.toolPanel.addOpen {
			label, variant = "收起表单", components.ButtonGhost
		}
		if btn := components.Button(c, label, variant); btn.Clicked() {
			a.toolPanel.addOpen = !a.toolPanel.addOpen
		}
	})
	if len(a.snapshots.mcps) > 0 {
		components.TextBox(c, &a.lists.mcpSearch, components.TextBoxOptions{}).
			Placeholder("搜索 MCP 服务器（名称 / 地址 / 工具）").Width(280)
	}
	if a.toolPanel.addOpen {
		a.mcpAddForm(c)
	}
	if len(a.snapshots.mcps) == 0 {
		if !a.toolPanel.addOpen {
			emptyState(c, lucide.Boxes(), "暂无 MCP 服务器", "添加服务器后即可把外部工具接入对话。",
				"添加服务器", func() { a.toolPanel.addOpen = true })
		}
		return
	}
	if len(mcps) == 0 {
		emptyState(c, lucide.Boxes(), "没有匹配的 MCP 服务器", "换个关键词试试。",
			"清空搜索", func() { a.lists.mcpSearch = "" })
		return
	}
	// 服务器与逐工具开关数量可增长，用 List 获得滚动与虚拟化；Grow(1) 占满剩余高度。
	a.lists.mcpList.Key = func(i int) any { return mcps[i].Name }
	components.List(c, &a.lists.mcpList, len(mcps), func(i int) {
		a.mcpServerCard(c, mcps[i])
	}).Grow(1).Gap(8)
}

// mcpConnBadge 渲染服务器连接状态徽标（四分支）：
// 连接中 / 已连接（带工具数）/ 启用未连接 / 已禁用。
func (a *chatApp) mcpConnBadge(c *ui.Context, s backend.MCPServerStatus) {
	if a.toolPanel.connecting[s.Name] {
		components.Badge(c, "连接中…", components.BadgeOptions{Tone: components.BadgeAccent})
	} else if s.Connected {
		components.Badge(c, fmt.Sprintf("已连接 · %d 个工具", s.ToolCount),
			components.BadgeOptions{Tone: components.BadgeSuccess})
	} else if s.Enabled {
		components.Badge(c, "未连接", components.BadgeOptions{Tone: components.BadgeNeutral})
	} else {
		components.Badge(c, "已禁用", components.BadgeOptions{Tone: components.BadgeWarning})
	}
}

// mcpServerCard 渲染单个 MCP 服务器卡：头部拆为标题/状态操作行与端点/连接行，
// 窄窗口自动换行；包含连接状态徽标、服务器级开关、删除按钮、连接提示行与逐工具开关。
func (a *chatApp) mcpServerCard(c *ui.Context, s backend.MCPServerStatus) {
	t := c.Theme()
	connecting := a.toolPanel.connecting[s.Name]
	ui.Box(c).Padding(cardPadY, cardPadX).Radius(cardRadius).Background(t.Surface).Border(1, t.Border).Gap(4).Children(func() {
		// 第一行：名称、传输徽标与状态徽标；尾部是启用开关和删除。
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			components.Icon(c, lucide.Plug()).Size(14, 14).TextColor(t.TextMuted)
			components.Text(c, s.Name).Bold()
			if s.Transport != "" && s.Transport != "stdio" {
				components.Badge(c, s.Transport, components.BadgeOptions{Tone: components.BadgeAccent})
			}
			ui.Box(c).Grow(1)
			a.mcpConnBadge(c, s)
			components.Switch(c, a.toggles.mcpOn.ptr(s.Name, s.Enabled), "启用 "+s.Name,
				components.SwitchOptions{HideLabel: true, Compact: true})
			if btn := components.Button(c, "删除", components.ButtonGhost); btn.Clicked() {
				name := s.Name
				a.askConfirm("删除 MCP 服务器",
					"将移除「"+name+"」及其连接配置，已发现的 MCP 工具会一并失效。此操作不可撤销。",
					"删除", func() {
						if err := a.backend.RemoveMCPServer(name); err != nil {
							a.showNotice("删除失败："+err.Error(), false)
						}
						a.pollSnapshotsAsync()
					})
			}
		})
		// 第二行：端点与连接/断开操作；窄窗口自动换行。
		canConnect := s.Connected || (s.Enabled && !connecting)
		if s.Endpoint != "" || canConnect {
			ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
				if s.Endpoint != "" {
					components.Text(c, s.Endpoint).FontSize(fontCaption).TextColor(t.TextMuted).
						Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(s.Endpoint)
				} else {
					ui.Box(c).Grow(1)
				}
				// 连接/断开（异步执行，完成后回主线程经快照通道刷新）。
				if s.Connected {
					if btn := components.Button(c, "断开", components.ButtonGhost); btn.Clicked() {
						name := s.Name
						runAsync(a, "ui.mcpDisconnect", func() {
							a.backend.DisconnectMCPServer(name)
						}, func() {
							a.pollSnapshotsAsync()
						})
					}
				} else if s.Enabled && !connecting {
					label := "连接"
					if s.LastError != "" {
						label = "重试"
					}
					if btn := components.Button(c, label, components.ButtonGhost); btn.Clicked() {
						name := s.Name
						a.toolPanel.connecting[name] = true // 立即进入「连接中」态并重绘
						if a.win != nil {
							a.win.Update(func() {})
						}
						var result string
						// 连接是网络/进程 IO（最长 30 秒）：放后台，
						// 完成后回主线程收敛状态。
						runAsync(a, "ui.mcpConnect", func() {
							result = a.backend.ConnectMCPServer(name)
						}, func() {
							delete(a.toolPanel.connecting, name)
							if result != "" {
								// 连接失败原因落到全局提示。
								a.showNotice("MCP 连接失败："+clipText(result, 160), false)
							}
							a.pollSnapshotsAsync()
						})
					}
				}
			})
		}
		// 连接中提示 / 连接失败原因。
		if a.toolPanel.connecting[s.Name] {
			components.Text(c, "正在连接（最长 30 秒）…").FontSize(fontCaption).TextColor(t.TextMuted)
		} else if !s.Connected && s.LastError != "" {
			components.Text(c, "连接失败："+s.LastError).
				FontSize(fontCaption).Selectable().TextColor(t.TextMuted)
		}
		// 逐工具开关：仅已连接且发现过工具的服务器展示。
		for _, tool := range s.ToolNames {
			key := s.Name + "|" + tool
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				components.Text(c, tool).FontSize(fontCaption).Grow(1)
				components.Switch(c, a.toggles.mcpToolOn.ptr(key, !s.ToolDis[tool]), "启用 "+tool,
					components.SwitchOptions{HideLabel: true, Compact: true})
			})
			a.toggles.mcpToolOn.commit(key, func(on bool) {
				if err := a.backend.SetMCPToolEnabled(s.Name, tool, on); err != nil {
					a.showNotice("MCP 工具开关保存失败："+err.Error(), false)
				}
			})
		}
		a.toggles.mcpOn.commit(s.Name, func(on bool) {
			if err := a.backend.SetMCPServerEnabled(s.Name, on); err != nil {
				a.showNotice("MCP 开关保存失败："+err.Error(), false)
				return
			}
			if a.runningNow() && !on {
				// 断开立即生效，但当前回合已组装的 mcpHandlers 仍持有旧连接，
				// 下一次工具调用才会报错 —— 必须提前告诉用户，而不是静默。
				a.showNotice("已断开 "+s.Name+"；当前回合仍持有旧工具池，下一次调用可能失败", false)
			}
			a.pollSnapshotsAsync() // 连接状态徽标即时跟上
		})
	})
}

// mcpAddForm 渲染新增 MCP 服务器表单（stdio：本地命令 + 环境变量；sse / http：远程 URL + 附加 HTTP 头）。
// 布局：传输与名称一行；命令与参数一行、环境变量一行（stdio）；URL 与 HTTP 头（sse/http，头为多行输入）。
func (a *chatApp) mcpAddForm(c *ui.Context) {
	t := c.Theme()
	// 草稿零值为空串，首次打开时归一为 stdio，避免误判为远程模式。
	if a.toolPanel.draftTransport == "" {
		a.toolPanel.draftTransport = "stdio"
	}
	remote := a.toolPanel.draftTransport != "stdio"
	ui.Box(c).Padding(cardPadY, cardPadX).Radius(cardRadius).Background(t.Surface).Border(1, t.Border).Gap(controlGap).Children(func() {
		components.Text(c, "新增 MCP 服务器").FontSize(fontBody).Bold()
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, "传输机制").FontSize(fontCaption).TextColor(t.TextMuted)
			sel := components.NativeSelect(c, &a.toolPanel.draftTransport,
				[]components.NativeSelectOption[string]{
					{Value: "stdio", Label: "stdio（本地命令）"},
					{Value: "sse", Label: "sse（远程）"},
					{Value: "http", Label: "http（Streamable HTTP）"},
				})
			sel.Trigger.Label("传输机制")
			components.TextBox(c, &a.toolPanel.draftName, components.TextBoxOptions{}).
				Placeholder("名称").Grow(1).MinWidth(160)
		})
		if remote {
			ui.Row(c).FillWidth().Wrap().Gap(controlGap).Children(func() {
				components.TextBox(c, &a.toolPanel.draftURL, components.TextBoxOptions{}).
					Placeholder("服务器 URL（如 http://localhost:3000/mcp）").Grow(1).MinWidth(200)
			})
			ui.Row(c).FillWidth().Wrap().Gap(controlGap).Children(func() {
				components.TextBox(c, &a.toolPanel.draftHeaders, components.TextBoxOptions{Multiline: true}).
					Placeholder("附加 HTTP 头（可选，每行一条 Key: Value，如 Authorization: Bearer xxx）").
					Grow(1).MinWidth(200).Height(56)
			})
		} else {
			ui.Row(c).FillWidth().Wrap().Gap(controlGap).Children(func() {
				components.TextBox(c, &a.toolPanel.draftCmd, components.TextBoxOptions{}).
					Placeholder("命令（如 npx）").Width(160)
				components.TextBox(c, &a.toolPanel.draftArgs, components.TextBoxOptions{}).
					Placeholder("参数（引号可包裹含空格的参数，如 -y @modelcontextprotocol/server-filesystem /tmp）").
					Grow(1).MinWidth(200)
			})
			ui.Row(c).FillWidth().Wrap().Gap(controlGap).Children(func() {
				components.TextBox(c, &a.toolPanel.draftEnv, components.TextBoxOptions{Multiline: true}).
					Placeholder("环境变量（可选，每行一条 KEY=VALUE，如 GITHUB_TOKEN=ghp_xxx）").
					Grow(1).MinWidth(200).Height(56)
			})
		}
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).Children(func() {
			if btn := components.Button(c, "添加", components.ButtonPrimary); btn.Clicked() {
				name := strings.TrimSpace(a.toolPanel.draftName)
				headers, hErr := parseMCPHeaders(a.toolPanel.draftHeaders)
				env, eErr := parseMCPEnv(a.toolPanel.draftEnv)
				switch {
				case name == "":
					a.toolPanel.draftErr = "名称不能为空"
				case hErr != nil:
					a.toolPanel.draftErr = hErr.Error()
				case eErr != nil:
					a.toolPanel.draftErr = eErr.Error()
				case !remote && strings.TrimSpace(a.toolPanel.draftCmd) == "":
					a.toolPanel.draftErr = "stdio 模式需要填写命令"
				case remote && strings.TrimSpace(a.toolPanel.draftURL) == "":
					a.toolPanel.draftErr = "远程模式需要填写服务器 URL"
				default:
					if err := a.backend.AddMCPServer(name, a.toolPanel.draftTransport,
						a.toolPanel.draftURL, a.toolPanel.draftCmd, splitArgs(a.toolPanel.draftArgs), env, headers); err != nil {
						a.toolPanel.draftErr = err.Error()
					} else {
						a.toolPanel.draftName, a.toolPanel.draftCmd, a.toolPanel.draftArgs = "", "", ""
						a.toolPanel.draftEnv = ""
						a.toolPanel.draftURL, a.toolPanel.draftHeaders = "", ""
						a.toolPanel.draftErr = ""
						a.pollSnapshotsAsync()
					}
				}
			}
		})
		if a.toolPanel.draftErr != "" {
			components.Text(c, "添加失败："+a.toolPanel.draftErr).
				FontSize(fontCaption).TextColor(t.Danger).Selectable()
		}
	})
}
