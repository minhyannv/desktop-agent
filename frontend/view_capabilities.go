// view_capabilities.go：能力面板 —— 工具（含 MCP 服务器管理）、技能、记忆的展示与开关。
package frontend

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"

	"desktop-agent/backend/mcp"
	"desktop-agent/backend/memory"
	"desktop-agent/backend/skill"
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

// togglePtr 返回开关的稳定指针（缺失时按默认值创建）。
func togglePtr(m map[string]*bool, key string, def bool) *bool {
	if p, ok := m[key]; ok && p != nil {
		return p
	}
	v := def
	m[key] = &v
	return &v
}

// commitToggle 检测开关本帧变化并提交到后端。
// on 是 Switch 绑定的指针，sent 是已提交值；两者差异即一次用户操作。
func commitToggle(on map[string]*bool, sent map[string]bool, name string, set func(bool)) {
	if p, ok := on[name]; ok && p != nil && *p != sent[name] {
		sent[name] = *p
		set(*p)
	}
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
				btn = components.Button(c, label, components.ButtonPrimary)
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

	ui.Column(c).Fill().Padding(24, 16).Gap(14).Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Baseline).Children(func() {
			components.Text(c, "工具").FontSize(20).Bold()
			components.Text(c, fmt.Sprintf("%d 个内置 · %d 个 MCP 服务器", len(a.snapshots.tools), len(a.snapshots.mcps))).
				FontSize(12).TextColor(t.TextMuted)
		})

		// 回合进行中：开关立即写入配置，但当前回合的工具池不会重组
		if a.runningNow() {
			components.Text(c, "回合进行中：开关立即保存，当前回合继续使用已组装的工具池，下一回合生效。").
				FontSize(12).TextColor(t.Warning)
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
	t := c.Theme()
	if len(a.snapshots.mcps) == 0 {
		components.Text(c, "MCP 服务器").FontSize(13).Bold().TextColor(t.TextMuted)
		components.Text(c, "暂无 MCP 服务器").
			FontSize(12).TextColor(t.TextMuted)
		return
	}
	components.Text(c, "MCP 服务器").FontSize(13).Bold().TextColor(t.TextMuted)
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
func (a *chatApp) mcpConnBadge(c *ui.Context, s mcp.MCPServerStatus) {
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
func (a *chatApp) mcpServerCard(c *ui.Context, s mcp.MCPServerStatus) {
	t := c.Theme()
	ui.Box(c).Padding(10, 12).Radius(10).Background(t.Surface).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			components.Icon(c, lucide.Plug()).Size(14, 14).TextColor(t.TextMuted)
			components.Text(c, s.Name).Bold()
			if s.Transport != "" && s.Transport != "stdio" {
				components.Badge(c, s.Transport, components.BadgeOptions{Tone: components.BadgeAccent})
			}
			if s.Endpoint != "" {
				components.Text(c, s.Endpoint).FontSize(12).TextColor(t.TextMuted).Grow(1)
			}
			a.mcpConnBadge(c, s)
			// 连接/断开（异步执行，完成后回主线程经快照通道刷新）
			if s.Connected {
				if btn := components.Button(c, "断开", components.ButtonGhost); btn.Clicked() {
					name := s.Name
					go func() {
						a.backend.DisconnectMCPServer(name)
						a.win.Update(func() { a.pollSnapshotsAsync() })
					}()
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
					go func() {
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
					}()
				}
			}
			components.Switch(c, togglePtr(a.toggles.mcpOn, s.Name, s.Enabled), "启用 "+s.Name,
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
			components.Text(c, "正在连接（最长 30 秒）…").FontSize(12).TextColor(t.TextMuted)
		} else if !s.Connected && s.LastError != "" {
			components.Text(c, "连接失败："+s.LastError).
				FontSize(12).Selectable().TextColor(t.TextMuted)
		}
		// 逐工具开关：仅已连接且发现过工具的服务器展示
		for _, tool := range s.ToolNames {
			key := s.Name + "|" + tool
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				components.Text(c, tool).FontSize(12).Grow(1)
				components.Switch(c, togglePtr(a.toggles.mcpToolOn, key, !s.ToolDis[tool]), "启用 "+tool,
					components.SwitchOptions{HideLabel: true, Compact: true})
			})
			commitToggle(a.toggles.mcpToolOn, a.toggles.mcpToolOnSent, key, func(on bool) {
				if err := a.backend.SetMCPToolEnabled(s.Name, tool, on); err != nil {
					a.showNotice("MCP 工具开关保存失败："+err.Error(), false)
				}
			})
		}
		commitToggle(a.toggles.mcpOn, a.toggles.mcpOnSent, s.Name, func(on bool) {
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

// mcpAddForm 渲染新增 MCP 服务器表单（stdio：本地命令；sse / http：远程 URL + 附加 HTTP 头）。
// 布局：传输与名称一行；命令与参数一行（stdio）；URL 与 HTTP 头（sse/http，头为多行输入）。
func (a *chatApp) mcpAddForm(c *ui.Context) {
	t := c.Theme()
	remote := a.toolPanel.draftTransport != "stdio"
	ui.Box(c).Padding(10, 12).Radius(10).Background(t.Surface).Gap(8).Children(func() {
		components.Text(c, "新增 MCP 服务器").FontSize(13).Bold()
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			components.Text(c, "传输机制").FontSize(12).TextColor(t.TextMuted)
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
		}
		ui.Row(c).Gap(8).Children(func() {
			if btn := components.Button(c, "添加", components.ButtonPrimary); btn.Clicked() {
				name := strings.TrimSpace(a.toolPanel.draftName)
				headers, hErr := parseMCPHeaders(a.toolPanel.draftHeaders)
				switch {
				case name == "":
					a.toolPanel.draftErr = "名称不能为空"
				case hErr != nil:
					a.toolPanel.draftErr = hErr.Error()
				case !remote && strings.TrimSpace(a.toolPanel.draftCmd) == "":
					a.toolPanel.draftErr = "stdio 模式需要填写命令"
				case remote && strings.TrimSpace(a.toolPanel.draftURL) == "":
					a.toolPanel.draftErr = "远程模式需要填写服务器 URL"
				default:
					if err := a.backend.AddMCPServer(name, a.toolPanel.draftTransport,
						a.toolPanel.draftURL, a.toolPanel.draftCmd, splitArgs(a.toolPanel.draftArgs), nil, headers); err != nil {
						a.toolPanel.draftErr = err.Error()
					} else {
						a.toolPanel.draftName, a.toolPanel.draftCmd, a.toolPanel.draftArgs = "", "", ""
						a.toolPanel.draftURL, a.toolPanel.draftHeaders = "", ""
						a.toolPanel.draftErr = ""
						a.pollSnapshotsAsync()
					}
				}
			}
		})
		if a.toolPanel.draftErr != "" {
			components.Text(c, "添加失败："+a.toolPanel.draftErr).
				FontSize(12).TextColor(t.Danger).Selectable()
		}
	})
}

// builtinToolsPanel 渲染内置工具列表：名称 + 描述 + 启用开关。
func (a *chatApp) builtinToolsPanel(c *ui.Context) {
	if len(a.snapshots.tools) == 0 {
		emptyState(c, lucide.Wrench(), "没有可用的内置工具。", "", nil)
		return
	}
	components.Text(c, "内置工具").FontSize(13).Bold().TextColor(c.Theme().TextMuted)
	components.List(c, &a.lists.toolList, len(a.snapshots.tools), func(i int) {
		tool := a.snapshots.tools[i]
		capabilityCard(c, tool.Name, tool.Description, !tool.Enabled, func(c *ui.Context) {
			components.Switch(c, togglePtr(a.toggles.toolOn, tool.Name, tool.Enabled), "启用 "+tool.Name,
				components.SwitchOptions{HideLabel: true, Compact: true})
		})
		commitToggle(a.toggles.toolOn, a.toggles.toolOnSent, tool.Name, func(on bool) {
			if err := a.backend.SetToolEnabled(tool.Name, on); err != nil {
				a.showNotice("工具开关保存失败："+err.Error(), false)
			}
		})
	}).Grow(1).Gap(8)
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

// skillsView 渲染技能面板：skills/ 目录下全部技能的名称、描述与启用开关，
// 并支持新建 / 编辑 / 删除（经 skillDialog）；顶部搜索框按名称/描述过滤。
func (a *chatApp) skillsView(c *ui.Context) {
	t := c.Theme()

	// 搜索过滤：列表长时快速定位（名称 + 描述，大小写不敏感）
	skills := filterByKey(a.snapshots.skills, a.lists.skillSearch, func(s skill.SkillEntry) string {
		return s.Name + " " + s.Description
	})
	// Key 必须绑定 List 实际渲染的切片（即过滤结果）：
	// 旧实现绑定全量 a.skills，输入搜索词后行数与 Key 序列错位，
	// 行身份与滚动状态张冠李戴。
	a.lists.skillList.Key = func(i int) any { return skills[i].Name }

	ui.Column(c).Fill().Padding(24, 16).Gap(14).Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Baseline).Children(func() {
			components.Text(c, "技能").FontSize(20).Bold()
			components.Text(c, fmt.Sprintf("%d 个技能", len(a.snapshots.skills))).
				FontSize(12).TextColor(t.TextMuted)
			ui.Box(c).Grow(1)
			if btn := components.Button(c, "导入压缩包", components.ButtonOutline).Disabled(a.importing); btn.Clicked() {
				a.importSkill()
			}
			if btn := components.Button(c, "新建技能", components.ButtonPrimary); btn.Clicked() {
				a.openSkillEdit(true, "")
			}
		})

		components.TextBox(c, &a.lists.skillSearch, components.TextBoxOptions{}).
			Placeholder("搜索技能（名称 / 描述）").Width(280)

		if len(a.snapshots.skills) == 0 {
			emptyState(c, lucide.BookOpen(), "暂无技能", "", nil)
			return
		}
		if len(skills) == 0 {
			emptyState(c, lucide.BookOpen(), "没有匹配的技能", "", nil)
			return
		}

		components.List(c, &a.lists.skillList, len(skills), func(i int) {
			s := skills[i]
			capabilityCard(c, s.Name, s.Description, !s.Enabled, func(c *ui.Context) {
				if btn := components.Button(c, "编辑", components.ButtonGhost); btn.Clicked() {
					a.openSkillEdit(false, s.Name)
				}
				if btn := components.Button(c, "删除", components.ButtonGhost); btn.Clicked() {
					a.askConfirm("删除技能", "将永久删除「"+s.Name+"」及其 SKILL.md，此操作不可撤销。", "删除", func() {
						if err := a.backend.DeleteSkill(s.Name); err != nil {
							a.showNotice("删除失败："+err.Error(), false)
							return
						}
						a.pollSnapshotsAsync()
					})
				}
				components.Switch(c, togglePtr(a.toggles.skillOn, s.Name, s.Enabled), "启用 "+s.Name,
					components.SwitchOptions{HideLabel: true, Compact: true})
			})
			commitToggle(a.toggles.skillOn, a.toggles.skillOnSent, s.Name, func(on bool) {
				if err := a.backend.SetSkillEnabled(s.Name, on); err != nil {
					a.showNotice("技能开关保存失败："+err.Error(), false)
				}
			})
		}).Grow(1).Gap(8)
	})
}

// memoryView 渲染记忆面板：.memory/ 目录下全部跨会话记忆的元数据，
// 并支持查看 / 编辑 / 删除（经 memDialog）；顶部搜索框按名称/描述过滤。
func (a *chatApp) memoryView(c *ui.Context) {
	t := c.Theme()

	// 搜索过滤：记忆条目多时快速定位
	memories := filterByKey(a.snapshots.memories, a.lists.memSearch, func(m memory.MemoryFile) string {
		return m.Name + " " + m.Description
	})
	// Key 与 skillsView 同理：必须绑定过滤后的切片，
	// 旧实现绑定全量 a.memories，输入搜索词后行数与 Key 序列错位。
	a.lists.memList.Key = func(i int) any { return memories[i].Filename }

	ui.Column(c).Fill().Padding(24, 16).Gap(14).Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Baseline).Children(func() {
			components.Text(c, "记忆").FontSize(20).Bold()
			components.Text(c, fmt.Sprintf("%d 条记忆", len(a.snapshots.memories))).
				FontSize(12).TextColor(t.TextMuted)
			ui.Box(c).Grow(1)
			if btn := components.Button(c, "新建记忆", components.ButtonPrimary); btn.Clicked() {
				a.openMemEdit(true, "")
			}
		})

		components.TextBox(c, &a.lists.memSearch, components.TextBoxOptions{}).
			Placeholder("搜索记忆（名称 / 描述）").Width(280)

		if len(a.snapshots.memories) == 0 {
			emptyState(c, lucide.Brain(), "暂无记忆", "", nil)
			return
		}
		if len(memories) == 0 {
			emptyState(c, lucide.Brain(), "没有匹配的记忆", "", nil)
			return
		}

		components.List(c, &a.lists.memList, len(memories), func(i int) {
			m := memories[i]
			capabilityCard(c, m.Name, m.Description, false, func(c *ui.Context) {
				if btn := components.Button(c, "编辑", components.ButtonGhost); btn.Clicked() {
					a.openMemEdit(false, m.Filename)
				}
				if btn := components.Button(c, "删除", components.ButtonGhost); btn.Clicked() {
					a.askConfirm("删除记忆", "将永久删除「"+m.Name+"」这条记忆，此操作不可撤销。", "删除", func() {
						if err := a.backend.DeleteMemory(m.Filename); err != nil {
							a.showNotice("删除失败："+err.Error(), false)
							return
						}
						a.pollSnapshotsAsync()
					})
				}
			})
		}).Grow(1).Gap(8)
	})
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

// openSkillEdit 打开技能编辑器：新建时填入 SKILL.md 模板；编辑时从后端
// 拉取既有完整内容（含 frontmatter）。
// Esc/取消收起不清草稿：重开同一目标且仍有草稿时直接恢复，避免误按丢内容。
func (a *chatApp) openSkillEdit(isNew bool, name string) {
	if keep := a.skillEdit.body != "" && a.skillEdit.body != skillTemplate; keep &&
		a.skillEdit.isNew == isNew && a.skillEdit.name == name {
		a.skillEdit.open = true
		return
	}
	a.skillEdit.isNew = isNew
	a.skillEdit.name = name
	a.skillEdit.body = ""
	a.skillEdit.err = ""
	if isNew {
		a.skillEdit.body = skillTemplate
	} else if s, ok := a.backend.GetSkill(name); ok {
		a.skillEdit.body = s.Content
	}
	a.skillEdit.open = true
}

// skillTemplate 是新建技能时的编辑器初始内容：frontmatter 骨架。
const skillTemplate = "---\nname: my-skill\ndescription: 一句话说明这个技能做什么\n---\n\n# 指令\n\n在这里写技能的详细指令（markdown）。"

// saveSkill 提交技能编辑：直接把完整内容交给后端校验落盘，
// 撞名/校验错误就地展示；改名（内容里的 name 与原技能名不同）由
// 后端先写新目录再删旧目录完成。
func (a *chatApp) saveSkill() {
	srcName := ""
	if !a.skillEdit.isNew {
		srcName = a.skillEdit.name
	}
	if err := a.backend.WriteSkill(srcName, a.skillEdit.body); err != nil {
		a.skillEdit.err = err.Error()
		return
	}
	a.skillEdit.open = false
	a.skillEdit.err = ""
	// 任务完成：清空草稿，重开（含新建）时走正常加载而不是恢复旧内容
	a.skillEdit.body = ""
	a.pollSnapshotsAsync()
}

// importSkill 打开系统文件选择框挑 zip，交给后端校验导入；
// 文件对话框与解包都可能阻塞，放后台执行，结果经全局提示回执。
func (a *chatApp) importSkill() {
	if a.importing {
		return
	}
	a.importing = true
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Title:   "导入技能压缩包",
			Filters: []mygo.FileFilter{{Name: "Zip 压缩包", Extensions: []string{"zip"}}},
		})
		var notice string
		var ok bool
		switch {
		case err != nil:
			notice = "打开文件选择框失败：" + err.Error()
		case len(paths) == 0:
			// 用户取消：不打扰
		default:
			name, err := a.backend.ImportSkillZip(paths[0])
			if err != nil {
				notice = "导入失败：" + err.Error()
			} else {
				notice = "已导入技能：" + name
				ok = true
			}
		}
		a.win.Update(func() {
			a.importing = false
			if notice != "" {
				a.showNotice(notice, ok)
			}
			if ok {
				a.pollSnapshotsAsync()
			}
		})
	}()
}

// skillDialog 渲染技能新建/编辑浮层（共用 formDialog）：
// 单编辑框填完整 SKILL.md，校验交给后端。
func (a *chatApp) skillDialog(c *ui.Context) {
	if !a.skillEdit.open {
		return
	}
	title := "新建技能"
	if !a.skillEdit.isNew {
		title = "编辑技能"
	}
	a.formDialog(c, formDialogOptions{
		open:            &a.skillEdit.open,
		title:           title,
		renderFields:    func(c *ui.Context) {},
		body:            &a.skillEdit.body,
		bodyLabel:       "SKILL.md",
		bodyPlaceholder: "---\nname: my-skill\ndescription: ...\n---\n\n正文（markdown）",
		errMsg:          a.skillEdit.err,
		onSave:          a.saveSkill,
	})
}

// openMemEdit 打开记忆编辑器：新建时字段清空；编辑时从后端拉取既有内容。
// Esc/取消收起不清草稿：重开同一目标且仍有草稿时直接恢复，避免误按丢内容。
func (a *chatApp) openMemEdit(isNew bool, filename string) {
	if keep := a.memEdit.name != "" || a.memEdit.desc != "" || a.memEdit.body != ""; keep &&
		a.memEdit.isNew == isNew && a.memEdit.file == filename {
		a.memEdit.open = true
		return
	}
	a.memEdit.isNew = isNew
	a.memEdit.file = filename
	a.memEdit.name = ""
	a.memEdit.desc = ""
	a.memEdit.body = ""
	a.memEdit.err = ""
	if !isNew {
		if m, ok := a.backend.GetMemory(filename); ok {
			a.memEdit.name = m.Name
			a.memEdit.desc = m.Description
			a.memEdit.body = m.Body
		}
	}
	a.memEdit.open = true
}

// saveMemory 提交记忆编辑：校验名称，新建/覆盖均经后端写盘并重建索引。
func (a *chatApp) saveMemory() {
	name := strings.TrimSpace(a.memEdit.name)
	if name == "" {
		a.memEdit.err = "名称不能为空"
		return
	}
	if _, err := a.backend.WriteMemory(a.memEdit.file, name, a.memEdit.desc, a.memEdit.body); err != nil {
		a.memEdit.err = "保存失败：" + err.Error()
		return
	}
	a.memEdit.open = false
	a.memEdit.err = ""
	// 任务完成：清空草稿，重开（含新建）时走正常加载而不是恢复旧内容
	a.memEdit.name, a.memEdit.desc, a.memEdit.body = "", "", ""
	a.pollSnapshotsAsync()
}

// memDialog 渲染记忆新建/编辑表单浮层（共用 formDialog）。
func (a *chatApp) memDialog(c *ui.Context) {
	if !a.memEdit.open {
		return
	}
	title := "新建记忆"
	if !a.memEdit.isNew {
		title = "编辑记忆"
	}
	a.formDialog(c, formDialogOptions{
		open:  &a.memEdit.open,
		title: title,
		renderFields: func(c *ui.Context) {
			a.capField(c, "名称", &a.memEdit.name, "短 kebab-case 标识")
			a.capField(c, "描述", &a.memEdit.desc, "一行摘要，用于索引检索")
		},
		body:            &a.memEdit.body,
		bodyLabel:       "正文",
		bodyPlaceholder: "记忆正文（markdown）",
		errMsg:          a.memEdit.err,
		onSave:          a.saveMemory,
	})
}
