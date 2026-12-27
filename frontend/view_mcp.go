package frontend

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"

	"desktop-agent/backend"
)

// mcpServersPanel 渲染 MCP 服务器列表容器：搜索与新增同行、空态提示与 List 装配；
// 单个服务器卡在 mcpServerCard。
// 新增/编辑服务器统一走弹窗（mcpAddDialog / mcpEditDialog），不在页面内展开表单。
func (a *chatApp) mcpServersPanel(c *ui.Context) {
	mcpSearch := a.lists.mcpSearch
	mcps := filterByKey(a.snapshots.mcps, mcpSearch, func(s backend.MCPServerStatus) string {
		return s.Name + " " + s.Transport + " " + s.Endpoint + " " + s.Plugin + " " + strings.Join(s.ToolNames, " ")
	})
	if len(a.snapshots.mcps) > 0 {
		ui.Row(c).FillWidth().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			listSearch(c, &a.lists.mcpSearch, trText("搜索名称 / 地址 / 工具"))
			ui.Box(c).Grow(1)
			if btn := components.Button(c, trText("新增"), components.ButtonOutline); btn.Clicked() {
				a.openMCPAdd()
			}
		})
	}
	if len(a.snapshots.mcps) == 0 {
		emptyState(c, lucide.Boxes(), trText("暂无 MCP 服务器"), trText("添加服务器后即可把外部工具接入对话。"),
			trText("添加服务器"), a.openMCPAdd)
		return
	}
	if len(mcps) == 0 {
		emptyState(c, lucide.Boxes(), trText("没有匹配的 MCP 服务器"), trText("换个关键词试试。"),
			trText("清空搜索"), func() { a.lists.mcpSearch = "" })
		return
	}
	// 服务器与逐工具开关数量可增长，用 List 获得滚动与虚拟化；Grow(1) 占满剩余高度。
	a.lists.mcpList.Key = func(i int) any { return mcps[i].Name }
	components.List(c, &a.lists.mcpList, len(mcps), func(i int) {
		a.mcpServerCard(c, mcps[i])
	}).Grow(1).Gap(space8)
}

// mcpTransportLabel 把配置里的传输协议值归一为徽标文案。
func mcpTransportLabel(transport string) string {
	switch transport {
	case "sse":
		return "SSE"
	case "http":
		return "HTTP"
	default:
		return "stdio"
	}
}

// mcpConnBadge 渲染服务器连接状态徽标（四分支）：
// 连接中 / 已连接（带工具数）/ 启用未连接 / 已禁用。
func (a *chatApp) mcpConnBadge(c *ui.Context, s backend.MCPServerStatus) {
	if a.toolPanel.mcpConnecting(s.Name) {
		components.Badge(c, trText("连接中…"), components.BadgeOptions{Tone: components.BadgeAccent})
	} else if s.Connected {
		components.Badge(c, fmt.Sprintf(trText("已连接 · %d 个工具"), s.ToolCount),
			components.BadgeOptions{Tone: components.BadgeSuccess})
	} else if s.Enabled {
		components.Badge(c, trText("未连接"), components.BadgeOptions{Tone: components.BadgeNeutral})
	} else {
		components.Badge(c, trText("已禁用"), components.BadgeOptions{Tone: components.BadgeWarning})
	}
}

// mcpServerCard 渲染单个 MCP 服务器卡：头部拆为标题/状态操作行与端点/连接行，
// 窄窗口自动换行；包含连接状态徽标、服务器级开关、删除按钮、连接提示行与逐工具开关。
// 由插件提供的服务器（Plugin 非空）在卡片上只读展示配置，启停与配置修改引导到插件页。
func (a *chatApp) mcpServerCard(c *ui.Context, s backend.MCPServerStatus) {
	t := c.Theme()
	connecting := a.toolPanel.mcpConnecting(s.Name)
	togglePending := a.toolPanel.mcpTogglePending(s.Name)
	pluginProvided := s.Plugin != ""
	// 传输协议始终展示（stdio 也要显示，避免只看到名称不知道类型）。
	transport := s.Transport
	if transport == "" {
		transport = "stdio"
	}
	ui.Box(c).Padding(cardPadY, cardPadX).Radius(cardRadius).Background(t.Surface).Border(1, t.Border).Gap(space4).Children(func() {
		// 第一行：名称、传输/来源徽标与状态徽标；尾部是启用开关和删除（插件服务器隐藏）。
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			components.Icon(c, lucide.Plug()).Size(14, 14).TextColor(t.TextMuted)
			components.Text(c, s.Name).Bold()
			tone := components.BadgeNeutral
			if transport != "stdio" {
				tone = components.BadgeAccent
			}
			components.Badge(c, mcpTransportLabel(transport), components.BadgeOptions{Tone: tone})
			if pluginProvided {
				components.Badge(c, trText("插件 · ")+s.Plugin, components.BadgeOptions{Tone: components.BadgeNeutral})
			}
			ui.Box(c).Grow(1)
			a.mcpConnBadge(c, s)
			if !pluginProvided {
				appSwitch(c, a.toggles.mcpOn.ptr(s.Name, s.Enabled), trText("启用 ")+s.Name, togglePending, func(on bool) {
					a.toggleMCPServerAsync(s.Name, on)
				})
				cardMenuButton(c, func(m *ui.Menu) {
					if m.Item(trText("编辑")).Chosen() {
						if a.toolPanel.mcpTogglePending(s.Name) {
							a.showNotice(trText("MCP 服务器操作进行中，请稍候"), false)
							return
						}
						cfg, ok := a.backend.GetMCPServerConfig(s.Name)
						if !ok {
							a.showNotice(trText("读取 MCP 配置失败：服务器不存在"), false)
							return
						}
						a.openMCPEdit(s.Name, cfg)
					}
					if it := m.Item(trText("删除")).Danger(); it.Chosen() {
						a.askConfirm(trText("删除 MCP 服务器"),
							trText("移除「")+s.Name+trText("」及其连接配置？相关 MCP 工具将失效，且不可撤销。"),
							trText("删除"), func() { a.deleteMCPServerAsync(s.Name) })
					}
				})
			}
		})
		// 第二行：端点与连接/断开操作；窄窗口自动换行。
		canConnect := s.Connected || (s.Enabled && !connecting)
		if s.Endpoint != "" || canConnect {
			ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
				if s.Endpoint != "" {
					// 标明端点含义：stdio 是命令，远程是地址；避免命令恰好与名称相同时看起来重复。
					endpointLabel := trText("地址")
					if transport == "stdio" {
						endpointLabel = trText("命令")
					}
					components.Text(c, endpointLabel).FontSize(fontCaption).TextColor(t.TextMuted)
					components.Text(c, s.Endpoint).FontSize(fontCaption).TextColor(t.TextMuted).
						Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(s.Endpoint)
				} else {
					ui.Box(c).Grow(1)
				}
				// 连接/断开（异步执行，完成后回主线程经快照通道刷新）。
				if s.Connected {
					if btn := components.Button(c, trText("断开"), components.ButtonGhost).Disabled(togglePending); btn.Clicked() {
						name := s.Name
						a.invalidateMCPConnect(name)
						runAsync(a, "ui.mcpDisconnect", func() {
							a.backend.DisconnectMCPServer(name)
						}, func() {
							a.pollSnapshotsAsync()
						})
					}
				} else if s.Enabled && !connecting {
					label := trText("连接")
					if s.AuthType == backend.MCPAuthOAuth {
						label = trText("授权并连接")
					} else if s.LastError != "" {
						label = trText("重试")
					}
					if btn := components.Button(c, label, components.ButtonGhost).Disabled(togglePending); btn.Clicked() {
						a.connectMCPServerAsync(s.Name, false, "")
					}
				}
			})
		}
		// 连接中提示 / 连接失败原因。
		if a.toolPanel.mcpConnecting(s.Name) {
			hint := trText("正在连接（最长 30 秒）…")
			if s.AuthType == backend.MCPAuthOAuth {
				hint = trText("正在连接（OAuth 授权需在浏览器完成，最长 5 分钟）…")
			}
			components.Text(c, hint).FontSize(fontCaption).TextColor(t.TextMuted)
		} else if !s.Connected && s.LastError != "" {
			components.Text(c, trText("连接失败：")+s.LastError).
				FontSize(fontCaption).Selectable().TextColor(t.TextMuted)
		}
		if pluginProvided {
			components.Text(c, trText("由插件提供：启用/停用与配置修改请在「插件」页操作。")).
				FontSize(fontCaption).TextColor(t.TextMuted)
		}
		// 逐工具开关：仅已连接且发现过工具的服务器展示；插件服务器只读展示工具名。
		if pluginProvided {
			if len(s.ToolNames) > 0 {
				components.Text(c, trText("工具：")+strings.Join(s.ToolNames, trText("、"))).
					FontSize(fontCaption).TextColor(t.TextMuted).Selectable()
			}
		} else {
			for _, tool := range s.ToolNames {
				key := s.Name + "|" + tool
				ui.Row(c).Gap(space8).AlignItems(ui.Center).Children(func() {
					components.Text(c, tool).FontSize(fontCaption).Grow(1)
					appSwitch(c, a.toggles.mcpToolOn.ptr(key, !s.ToolDis[tool]), trText("启用 ")+tool, a.toggles.mcpToolOn.isPending(key), func(on bool) {
						a.saveBoolToggle(&a.toggles.mcpToolOn, key, on, &a.domains.mcp, func() error {
							return a.backend.SetMCPToolEnabled(s.Name, tool, on)
						}, trText("MCP 工具开关保存失败"))
					})
				})
			}
		}
	})
}

// mcpDraftFields 渲染新增/编辑共用的 MCP 服务器字段：传输类型与名称、
// stdio 的命令/参数/环境变量，或 sse/http 的 URL/HTTP 头。
func (a *chatApp) mcpDraftFields(c *ui.Context, draft *mcpServerDraft, showName bool) {
	t := c.Theme()
	transport := draft.transport
	if transport == "" {
		transport = "stdio"
	}
	remote := transport != "stdio"
	if !remote {
		draft.authType = backend.MCPAuthNone
	}
	ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
		components.Text(c, trText("传输")).FontSize(fontCaption).TextColor(t.TextMuted)
		sel := components.NativeSelect(c, &draft.transport,
			[]components.NativeSelectOption[string]{
				{Value: "stdio", Label: trText("stdio（本地）")},
				{Value: "sse", Label: "SSE"},
				{Value: "http", Label: "HTTP"},
			})
		sel.Trigger.Label(trText("传输"))
		if showName {
			components.TextBox(c, &draft.name, components.TextBoxOptions{}).
				Placeholder(trText("名称")).Grow(1).MinWidth(160)
		}
	})
	if remote {
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).Children(func() {
			components.TextBox(c, &draft.url, components.TextBoxOptions{}).
				Placeholder(trText("服务器 URL（如 http://localhost:3000/mcp）")).Grow(1).MinWidth(200)
		})
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, trText("认证")).FontSize(fontCaption).TextColor(t.TextMuted)
			if draft.authType == "" {
				draft.authType = backend.MCPAuthNone
			}
			sel := components.NativeSelect(c, &draft.authType,
				[]components.NativeSelectOption[string]{
					{Value: backend.MCPAuthNone, Label: trText("无认证 / 自定义请求头")},
					{Value: backend.MCPAuthOAuth, Label: trText("OAuth 2.0（浏览器授权）")},
				})
			sel.Trigger.Label(trText("认证"))
		})
		if draft.authType == backend.MCPAuthOAuth {
			components.Text(c, trText("OAuth 服务器保存后，点击卡片上的「授权并连接」在浏览器完成登录；令牌保存在本机密钥存储中。")).
				FontSize(fontCaption).TextColor(t.TextMuted)
		}
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).Children(func() {
			components.TextBox(c, &draft.headers, components.TextBoxOptions{Multiline: true}).
				Placeholder(trText("HTTP 头（可选，每行 Key: Value）")).
				Grow(1).MinWidth(200).Height(56)
		})
	} else {
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).Children(func() {
			components.TextBox(c, &draft.cmd, components.TextBoxOptions{}).
				Placeholder(trText("命令（如 npx）")).Width(160)
			components.TextBox(c, &draft.args, components.TextBoxOptions{}).
				Placeholder(trText("参数（空格分隔，含空格用引号）")).
				Grow(1).MinWidth(200)
		})
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).Children(func() {
			components.TextBox(c, &draft.env, components.TextBoxOptions{Multiline: true}).
				Placeholder(trText("环境变量（可选，每行 KEY=VALUE）")).
				Grow(1).MinWidth(200).Height(56)
		})
	}
}

// openMCPAdd 打开新增 MCP 服务器弹窗；草稿保留，上次未填完的内容可直接续填。
func (a *chatApp) openMCPAdd() {
	if a.rejectOtherOrdinaryDialog(dialogMCPAdd) {
		return
	}
	if a.toolPanel.draft.transport == "" {
		a.toolPanel.draft.transport = "stdio"
	}
	a.toolPanel.draftErr = ""
	a.toolPanel.addOpen = true
}

// openMCPEdit 用指定服务器的持久化配置回填并打开编辑弹窗；名称固定（改名等价新建）。
func (a *chatApp) openMCPEdit(name string, cfg backend.MCPServerConfig) {
	if a.rejectOtherOrdinaryDialog(dialogMCPEdit) {
		return
	}
	a.toolPanel.editing = name
	a.toolPanel.editDraft = newMCPDraftFromConfig(cfg)
	a.toolPanel.editErr = ""
	a.toolPanel.editOpen = true
}

// mcpAddDialog 渲染新增 MCP 服务器弹窗：字段见 mcpDraftFields，底部固定取消/添加。
func (a *chatApp) mcpAddDialog(c *ui.Context) {
	if !a.toolPanel.addOpen {
		return
	}
	t := c.Theme()
	closeDialog := func() { a.toolPanel.addOpen = false }
	frameDialog(c, &a.toolPanel.addOpen, dialogLG, func() {
		ui.Column(c).FillWidth().Gap(sectionGap).Children(func() {
			dialogHeader(c, trText("新增 MCP 服务器"), closeDialog)
			components.ScrollView(c, components.ScrollViewOptions{}).
				MaxHeight(dialogBodyMaxHeight(c)).Gap(space12).Children(func() {
				a.mcpDraftFields(c, &a.toolPanel.draft, true)
				if a.toolPanel.draftErr != "" {
					components.Text(c, trText("添加失败：")+a.toolPanel.draftErr).
						FontSize(fontCaption).TextColor(t.Danger).Selectable()
				}
			})
			dialogActions(c,
				dialogAction{label: trText("取消"), variant: components.ButtonOutline, onClick: closeDialog},
				dialogAction{label: trText("添加"), variant: components.ButtonPrimary, onClick: a.submitMCPAdd},
			)
		})
	})
}

// mcpEditDialog 渲染编辑 MCP 服务器弹窗：名称固定，其余传输与连接字段可改；
// 保存后自动按新配置重连，失败可点卡片上的「重试」。Esc/遮罩关闭同样丢弃草稿。
func (a *chatApp) mcpEditDialog(c *ui.Context) {
	name := a.toolPanel.editing
	if !a.toolPanel.editOpen || name == "" {
		return
	}
	t := c.Theme()
	dlg := frameDialog(c, &a.toolPanel.editOpen, dialogLG, func() {
		ui.Column(c).FillWidth().Gap(sectionGap).Children(func() {
			dialogHeader(c, trText("编辑 MCP 服务器 · ")+name, a.cancelMCPEdit)
			components.ScrollView(c, components.ScrollViewOptions{}).
				MaxHeight(dialogBodyMaxHeight(c)).Gap(space12).Children(func() {
				a.mcpDraftFields(c, &a.toolPanel.editDraft, false)
				if a.toolPanel.editErr != "" {
					components.Text(c, trText("保存失败：")+a.toolPanel.editErr).
						FontSize(fontCaption).TextColor(t.Danger).Selectable()
				}
			})
			dialogActions(c,
				dialogAction{label: trText("取消"), variant: components.ButtonOutline, onClick: a.cancelMCPEdit},
				dialogAction{label: trText("保存"), variant: components.ButtonPrimary, onClick: a.submitMCPEdit},
			)
		})
	})
	// Esc / 点遮罩只把 editOpen 置 false；这里补清理 editing 与草稿，避免残留编辑态。
	if dlg.Dismissed() {
		a.cancelMCPEdit()
	}
}

// newMCPDraftFromConfig 把持久化配置回填为编辑表单草稿。
func newMCPDraftFromConfig(cfg backend.MCPServerConfig) mcpServerDraft {
	authType := cfg.AuthType
	if authType == "" {
		authType = backend.MCPAuthNone
	}
	return mcpServerDraft{
		transport: cfg.Transport,
		cmd:       cfg.Command,
		args:      formatArgs(cfg.Args),
		env:       formatMCPEnv(cfg.Env),
		url:       cfg.URL,
		headers:   formatMCPHeaders(cfg.Headers),
		authType:  authType,
	}
}

// saveMCPServer 校验表单草稿并写入后端（按名称 upsert）。
// 名称/传输/命令与 URL 的必填规则需与 backend/config/mcp_servers.go
// SetMCPServer 保持一致；env/headers 的文本解析只在前端完成，交给后端的是已解析值。
func (a *chatApp) saveMCPServer(name string, draft mcpServerDraft) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("%s", trText("名称不能为空"))
	}
	headers, err := parseMCPHeaders(draft.headers)
	if err != nil {
		return err
	}
	env, err := parseMCPEnv(draft.env)
	if err != nil {
		return err
	}
	authType := draft.authType
	if draft.transport == "stdio" || authType == "" {
		authType = backend.MCPAuthNone
	}
	if err := backend.ValidateMCPServerConfig(backend.MCPServerConfig{
		Transport: draft.transport, URL: strings.TrimSpace(draft.url), Command: strings.TrimSpace(draft.cmd),
		Headers: headers, AuthType: authType,
	}); err != nil {
		return err
	}
	return a.backend.AddMCPServer(name, draft.transport, strings.TrimSpace(draft.url), strings.TrimSpace(draft.cmd),
		splitArgs(draft.args), env, headers, authType)
}

// submitMCPAdd 提交新增弹窗：失败就地报错保留草稿与弹窗，成功后关闭并清空草稿。
func (a *chatApp) submitMCPAdd() {
	if err := a.saveMCPServer(a.toolPanel.draft.name, a.toolPanel.draft); err != nil {
		a.toolPanel.draftErr = err.Error()
		return
	}
	a.toolPanel.addOpen = false
	a.toolPanel.draft = mcpServerDraft{transport: "stdio", authType: backend.MCPAuthNone}
	a.toolPanel.draftErr = ""
	a.pollSnapshotsAsync()
}

// invalidateMCPConnect 使指定服务器的在途连接请求代际失效并清理「连接中」态：
// 断开/停用/删除/重连后旧请求回调不得再写回执或保留连接中状态。
func (a *chatApp) invalidateMCPConnect(name string) {
	rt := a.toolPanel.runtime(name)
	rt.connectSeq.invalidate()
	rt.connecting = false
}

// deleteMCPServerAsync 后台删除一个 MCP 服务器。
// 删除会同步断开连接（stdio 子进程退出可能数秒），放后台避免阻塞 UI 线程。
func (a *chatApp) deleteMCPServerAsync(name string) {
	var removeErr error
	runAsync(a, "ui.mcpDelete", func() {
		removeErr = a.backend.RemoveMCPServer(name)
	}, func() {
		if removeErr != nil {
			a.showNotice(trText("删除失败：")+removeErr.Error(), false)
			return
		}
		a.invalidateMCPConnect(name)
		if a.toolPanel.editing == name {
			a.cancelMCPEdit()
		}
		a.pollSnapshotsAsync()
	})
}

// toggleMCPServerAsync 后台保存 MCP 服务器启用状态。
// 禁用会同步断开连接（stdio 子进程退出可能数秒），不能阻塞 UI 线程；
// 请求带代际序号：旧请求晚到时不回滚/提示，避免覆盖更新的开关操作。
func (a *chatApp) toggleMCPServerAsync(name string, on bool) {
	rt := a.toolPanel.runtime(name)
	if rt.togglePending {
		return
	}
	rt.togglePending = true
	rt.watermark.beginPending()
	if a.win != nil {
		a.win.Update(func() {}) // 立即重绘以禁用该服务器的重复切换
	}
	seq := rt.toggleSeq.next()
	var toggleErr error
	runAsync(a, "ui.mcpToggle", func() {
		toggleErr = a.backend.SetMCPServerEnabled(name, on)
	}, func() {
		if !rt.toggleSeq.current(seq) {
			return
		}
		rt.togglePending = false
		// 记录本次开关提交后的服务端版本：版本早于它的旧快照不得把开关写回旧值。
		rt.watermark.settle(a.backend.StateVersion())
		if toggleErr != nil {
			a.toggles.mcpOn.rollback(name, !on)
			a.showNotice(trText("MCP 开关保存失败：")+toggleErr.Error(), false)
			return
		}
		a.toggles.mcpOn.markSent(name, on)
		if !on {
			a.invalidateMCPConnect(name)
			if a.runningNow() {
				// 断开立即生效，但当前回合已组装的 mcpHandlers 仍持有旧连接，
				// 下一次工具调用才会报错 —— 必须提前告诉用户，而不是静默。
				a.showNotice(trText("已断开 ")+name+trText("；当前回合仍持有旧工具池，下一次调用可能失败"), false)
			}
		}
		a.pollSnapshotsAsync() // 连接状态徽标即时跟上
	})
}

// connectMCPServerAsync 后台连接一个 MCP 服务器：立即进入「连接中」态并重绘，
// 连接（最长 30 秒）放后台；失败落全局提示并刷新快照（后端 LastError 让卡片
// 显示「重试」入口）。disconnectFirst 为 true 时先断开旧连接（编辑保存后应用新配置）。
func (a *chatApp) connectMCPServerAsync(name string, disconnectFirst bool, successNotice string) {
	rt := a.toolPanel.runtime(name)
	seq := rt.connectSeq.next()
	rt.connecting = true // 立即进入「连接中」态并重绘
	if a.win != nil {
		a.win.Update(func() {})
	}
	var result string
	runAsync(a, "ui.mcpConnect", func() {
		if disconnectFirst {
			a.backend.DisconnectMCPServer(name)
		}
		result = a.backend.ConnectMCPServer(name)
	}, func() {
		// 同一服务器可能因编辑保存重连而启动新请求：只清理/回执最新一次请求，
		// 避免旧请求的完成回调提前把新请求的「连接中」态抹掉。
		if rt.connectSeq.current(seq) {
			rt.connecting = false
			if result != "" {
				a.showNotice(trText("MCP 连接失败：")+clipText(result, 160), false)
			} else if successNotice != "" {
				a.showNotice(successNotice, true)
			}
		}
		a.pollSnapshotsAsync()
	})
}

// submitMCPEdit 提交编辑弹窗：失败就地报错；成功后关闭弹窗，
// 原已启用/连接（或正在连接）的服务器自动断开并重连以应用新配置，
// 失败时保留卡片上的「重试」入口。
func (a *chatApp) submitMCPEdit() {
	name := a.toolPanel.editing
	if name == "" {
		return
	}
	if err := a.saveMCPServer(name, a.toolPanel.editDraft); err != nil {
		a.toolPanel.editErr = err.Error()
		return
	}
	reconnect := a.toolPanel.mcpConnecting(name)
	for _, s := range a.snapshots.mcps {
		if s.Name == name && (s.Connected || s.Enabled) {
			reconnect = true
			break
		}
	}
	a.toolPanel.editing = ""
	a.toolPanel.editOpen = false
	a.toolPanel.editDraft = mcpServerDraft{}
	a.toolPanel.editErr = ""
	if reconnect {
		a.connectMCPServerAsync(name, true, trText("MCP 服务器已保存并重新连接"))
		return
	}
	a.showNotice(trText("MCP 服务器已保存"), true)
	a.pollSnapshotsAsync()
}

// cancelMCPEdit 关闭编辑弹窗并丢弃草稿与错误。
func (a *chatApp) cancelMCPEdit() {
	a.toolPanel.editing = ""
	a.toolPanel.editOpen = false
	a.toolPanel.editDraft = mcpServerDraft{}
	a.toolPanel.editErr = ""
}
