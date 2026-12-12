// view_tools.go：工具面板 —— 内置工具与 MCP 服务器的展示、开关与新增。
package frontend

import (
	"desktop-agent/backend"
	"desktop-agent/backend/safego"
	"fmt"
	"strings"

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

		// 回合进行中：开关立即写入配置，但当前回合的工具池不会重组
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

// mcpServersPanel 渲染 MCP 服务器列表容器：空态提示与 List 装配，
// 单个服务器卡在 mcpServerCard，单卡密度可控。
func (a *chatApp) mcpServersPanel(c *ui.Context) {
	components.Text(c, "MCP 服务器").FontSize(fontBody).Bold()
	if len(a.snapshots.mcps) == 0 {
		emptyState(c, lucide.Boxes(), "暂无 MCP 服务器", "", nil)
		return
	}
	// 服务器数量与逐工具开关会增长，必须走 List 获得滚动与虚拟化；
	// Grow(1) 占满剩余高度（取代按 96px/条估算的固定高度：
	// 估算少了装不下逐工具开关，多了白占空间，且撑破 Column 时无法滚动）。
	a.lists.mcpList.Key = func(i int) any { return a.snapshots.mcps[i].Name }
	components.List(c, &a.lists.mcpList, len(a.snapshots.mcps), func(i int) {
		a.mcpServerCard(c, a.snapshots.mcps[i])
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

// mcpServerCard 渲染单个 MCP 服务器卡：图标、传输类型、端点与连接状态徽标，
// 连接/断开、删除与服务器级开关，连接提示行与逐工具开关。
func (a *chatApp) mcpServerCard(c *ui.Context, s backend.MCPServerStatus) {
	t := c.Theme()
	ui.Box(c).Padding(14, 18).Radius(cardRadius).Background(t.Surface).Border(1, t.Border).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			components.Icon(c, lucide.Plug()).Size(14, 14).TextColor(t.TextMuted)
			components.Text(c, s.Name).Bold()
			if s.Transport != "" && s.Transport != "stdio" {
				components.Badge(c, s.Transport, components.BadgeOptions{Tone: components.BadgeAccent})
			}
			if s.Endpoint != "" {
				components.Text(c, s.Endpoint).FontSize(fontCaption).TextColor(t.TextMuted).Grow(1)
			}
			a.mcpConnBadge(c, s)
			// 连接/断开（异步执行，完成后回主线程经快照通道刷新）
			if s.Connected {
				if btn := components.Button(c, "断开", components.ButtonGhost); btn.Clicked() {
					name := s.Name
					safego.Go("ui.mcpDisconnect", func() {
						a.backend.DisconnectMCPServer(name)
						a.win.Update(func() { a.pollSnapshotsAsync() })
					})
				}
			} else if s.Enabled && !a.toolPanel.connecting[s.Name] {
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
					safego.Go("ui.mcpConnect", func() {
						// 连接是网络/进程 IO（最长 30 秒）：放后台，
						// 完成后回主线程收敛状态
						result := a.backend.ConnectMCPServer(name)
						a.win.Update(func() {
							delete(a.toolPanel.connecting, name)
							if result != "" {
								// 连接结果文本以前被丢弃：失败原因现在落到全局提示
								a.showNotice("MCP 连接失败："+clipText(result, 160), false)
							}
							a.pollSnapshotsAsync()
						})
					})
				}
			}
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
		// 连接中提示 / 连接失败原因
		if a.toolPanel.connecting[s.Name] {
			components.Text(c, "正在连接（最长 30 秒）…").FontSize(fontCaption).TextColor(t.TextMuted)
		} else if !s.Connected && s.LastError != "" {
			components.Text(c, "连接失败："+s.LastError).
				FontSize(fontCaption).Selectable().TextColor(t.TextMuted)
		}
		// 逐工具开关：仅已连接且发现过工具的服务器展示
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
				// 下一次工具调用才会报错 —— 必须提前告诉用户，而不是静默
				a.showNotice("已断开 "+s.Name+"；当前回合仍持有旧工具池，下一次调用可能失败", false)
			}
			a.pollSnapshotsAsync() // 连接状态徽标即时跟上
		})
	})
}

// splitArgs 把参数串按 shell 风格切分：空白分隔，双引号/单引号可包裹
// 含空格的参数（如 `-y "@scope/name with spaces"`）。
func splitArgs(s string) []string {
	var args []string
	var cur strings.Builder
	hasToken := false
	inSingle, inDouble := false, false
	flush := func() {
		if hasToken {
			args = append(args, cur.String())
			cur.Reset()
			hasToken = false
		}
	}
	for _, r := range s {
		switch {
		case inSingle:
			if r == '\'' {
				inSingle = false
			} else {
				cur.WriteRune(r)
			}
		case inDouble:
			if r == '"' {
				inDouble = false
			} else {
				cur.WriteRune(r)
			}
		case r == '\'':
			inSingle = true
			hasToken = true // 引号本身即空参数（"" -> 空串）
		case r == '"':
			inDouble = true
			hasToken = true
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			flush()
		default:
			cur.WriteRune(r)
			hasToken = true
		}
	}
	flush()
	return args
}

// parseMCPHeaders 解析 HTTP 头草稿（多行文本，每行一条 "Key: Value"）：
// 空行跳过；无冒号或 Key 为空的行返回错误（就地反馈给用户）。
func parseMCPHeaders(s string) (map[string]string, error) {
	headers := map[string]string{}
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		k, v, found := strings.Cut(line, ":")
		if !found || strings.TrimSpace(k) == "" {
			return nil, fmt.Errorf("HTTP 头格式应为 Key: Value，当前为 %q", line)
		}
		headers[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return headers, nil
}

// parseMCPEnv 解析环境变量草稿（多行文本，每行一条 "KEY=VALUE"）：
// 空行跳过；无等号或 KEY 为空的行返回错误（就地反馈给用户）。
// 只切第一个等号：VALUE 里允许再出现 "="（如 base64 / URL 查询串）。
func parseMCPEnv(s string) ([]string, error) {
	var env []string
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		k, v, found := strings.Cut(line, "=")
		if !found || strings.TrimSpace(k) == "" {
			return nil, fmt.Errorf("环境变量格式应为 KEY=VALUE，当前为 %q", line)
		}
		env = append(env, strings.TrimSpace(k)+"="+strings.TrimSpace(v))
	}
	return env, nil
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
	ui.Box(c).Padding(14, 18).Radius(cardRadius).Background(t.Surface).Border(1, t.Border).Gap(8).Children(func() {
		components.Text(c, "新增 MCP 服务器").FontSize(fontBody).Bold()
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			components.Text(c, "传输机制").FontSize(fontCaption).TextColor(t.TextMuted)
			sel := components.NativeSelect(c, &a.toolPanel.draftTransport,
				[]components.NativeSelectOption[string]{
					{Value: "stdio", Label: "stdio（本地命令）"},
					{Value: "sse", Label: "sse（远程）"},
					{Value: "http", Label: "http（Streamable HTTP）"},
				})
			sel.Trigger.Label("传输机制")
			components.TextBox(c, &a.toolPanel.draftName, components.TextBoxOptions{}).Placeholder("名称").Grow(1)
		})
		if remote {
			ui.Row(c).Gap(8).Children(func() {
				components.TextBox(c, &a.toolPanel.draftURL, components.TextBoxOptions{}).
					Placeholder("服务器 URL（如 http://localhost:3000/mcp）").Grow(1)
			})
			ui.Row(c).Gap(8).Children(func() {
				components.TextBox(c, &a.toolPanel.draftHeaders, components.TextBoxOptions{Multiline: true}).
					Placeholder("附加 HTTP 头（可选，每行一条 Key: Value，如 Authorization: Bearer xxx）").
					Grow(1).Height(56)
			})
		} else {
			ui.Row(c).Gap(8).Children(func() {
				components.TextBox(c, &a.toolPanel.draftCmd, components.TextBoxOptions{}).
					Placeholder("命令（如 npx）").Width(160)
				components.TextBox(c, &a.toolPanel.draftArgs, components.TextBoxOptions{}).
					Placeholder("参数（引号可包裹含空格的参数，如 -y @modelcontextprotocol/server-filesystem /tmp）").Grow(1)
			})
			ui.Row(c).Gap(8).Children(func() {
				components.TextBox(c, &a.toolPanel.draftEnv, components.TextBoxOptions{Multiline: true}).
					Placeholder("环境变量（可选，每行一条 KEY=VALUE，如 GITHUB_TOKEN=ghp_xxx）").
					Grow(1).Height(56)
			})
		}
		ui.Row(c).Gap(8).Children(func() {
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
