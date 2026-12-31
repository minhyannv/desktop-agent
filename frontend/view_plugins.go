package frontend

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"

	"desktop-agent/backend"
)

// pluginsView 渲染插件面板：顶部子标签在「已安装」与「插件市场」两屏间切换，
// 每屏只承担一件事——已安装管理本地安装/启停/配置/移除，市场负责添加来源与安装/更新。
func (a *chatApp) pluginsView(c *ui.Context) {
	widePageLayout(c, func() {
		pageHeader(c, trText("插件"),
			fmt.Sprintf(trText("%d 个已安装 · %d 个市场"), len(a.snapshots.plugins), len(a.snapshots.marketplaces)), nil)
		a.pluginTabs(c)
		if a.pluginTabID() == "market" {
			a.marketplacesPanel(c)
			return
		}
		a.installedPluginsPanel(c)
	})
}

// pluginTabID 返回当前生效的插件页子标签：未选择时，已安装插件为空默认进市场，否则进已安装。
func (a *chatApp) pluginTabID() string {
	switch a.lists.pluginTab {
	case "installed", "market":
		return a.lists.pluginTab
	}
	if len(a.snapshots.plugins) == 0 {
		return "market"
	}
	return "installed"
}

// pluginTabs 渲染插件页子标签（已安装 / 插件市场），点击切换 a.lists.pluginTab。
func (a *chatApp) pluginTabs(c *ui.Context) {
	tabs := []struct {
		id    string
		label string
	}{
		{"installed", fmt.Sprintf(trText("已安装 %d"), len(a.snapshots.plugins))},
		{"market", fmt.Sprintf(trText("插件市场 %d"), len(a.snapshots.marketplaces))},
	}
	active := a.pluginTabID()
	ui.Row(c).Gap(controlGap).Children(func() {
		for _, tb := range tabs {
			label := tb.label
			var btn ui.Element
			if active == tb.id {
				btn = components.Button(c, label, components.ButtonSecondary)
			} else {
				btn = components.Button(c, label, components.ButtonGhost)
			}
			if btn.Clicked() {
				a.lists.pluginTab = tb.id
			}
		}
	})
}

// installedPluginsPanel 渲染已安装插件屏：本地安装入口、搜索与插件卡片列表。
func (a *chatApp) installedPluginsPanel(c *ui.Context) {
	t := c.Theme()
	plugins := filterByKey(a.snapshots.plugins, a.lists.pluginSearch, func(p backend.PluginInfo) string {
		return strings.Join([]string{
			p.Name, p.Version, p.Description,
			strings.Join(p.Skills, " "),
			strings.Join(p.MCPServers, " "),
			strings.Join(p.MCPServerCommands, " "),
			strings.Join(p.HookCommands, " "),
			strings.Join(p.Commands, " "),
			strings.Join(p.Agents, " "),
			strings.Join(agentDescriptions(p), " "),
			strings.Join(p.ConfigFields, " "),
		}, " ")
	})

	ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(controlGap).Children(func() {
		ui.Box(c).Grow(1)
		if btn := components.Button(c, trText("从文件夹安装"), components.ButtonOutline).Disabled(a.pluginBusy); btn.Clicked() {
			a.installPluginDirAsync()
		}
		if btn := components.Button(c, trText("导入 zip"), components.ButtonOutline).Disabled(a.pluginBusy); btn.Clicked() {
			a.importPluginZipAsync()
		}
	})
	components.Text(c, trText("本地已有插件文件夹或 zip 包时可直接安装，效果与从市场安装相同；安装后默认停用。")).
		FontSize(fontCaption).TextColor(t.TextMuted)

	if len(a.snapshots.plugins) == 0 {
		emptyState(c, lucide.Plug(), trText("暂无已安装插件"), trText("到「插件市场」发现插件，或从本地文件夹 / zip 导入已有插件。"),
			trText("从文件夹安装"), func() { a.installPluginDirAsync() })
		return
	}

	listSearch(c, &a.lists.pluginSearch, trText("搜索名称 / 描述 / 组件"))

	if len(plugins) == 0 {
		emptyState(c, lucide.Plug(), trText("没有匹配的插件"), trText("换个关键词试试。"),
			trText("清空搜索"), func() { a.lists.pluginSearch = "" })
		return
	}

	a.lists.pluginList.Key = func(i int) any { return plugins[i].Name }
	components.List(c, &a.lists.pluginList, len(plugins), func(i int) {
		a.pluginCard(c, plugins[i])
	}).Grow(1).Gap(space8)
}

// pluginCard 渲染单个插件卡片：头部为名称、版本/加载失败徽标与启用开关菜单，
// 正文展示描述、组件摘要（技能/MCP/hooks）、告警与安装目录。
// 加载失败的插件不可启用，仅可移除。
func (a *chatApp) pluginCard(c *ui.Context, p backend.PluginInfo) {
	t := c.Theme()
	ui.Box(c).Padding(cardPadY, cardPadX).Radius(cardRadius).Background(t.Surface).Border(1, t.Border).Gap(space4).Children(func() {
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			components.Icon(c, lucide.Plug()).Size(14, 14).TextColor(t.TextMuted)
			components.Text(c, p.Name).FontSize(fontSmall).Bold().MinWidth(0)
			if p.Version != "" {
				components.Badge(c, "v"+strings.TrimPrefix(p.Version, "v"),
					components.BadgeOptions{Tone: components.BadgeNeutral})
			}
			if p.Error != "" {
				components.Badge(c, trText("加载失败"), components.BadgeOptions{Tone: components.BadgeWarning})
			}
			ui.Box(c).Grow(1)
			if p.Error == "" {
				ui.Box(c).Disabled(a.pluginBusy).Children(func() {
					appSwitch(c, a.toggles.pluginOn.ptr(p.Name, p.Enabled), trText("启用 ")+p.Name, a.pluginBusy, func(on bool) {
						a.handlePluginSwitch(p, on)
					})
				})
				cardMenuButton(c, func(m *ui.Menu) {
					if len(p.ConfigFields) > 0 {
						if m.Item(trText("配置")).Disabled(a.pluginBusy).Chosen() {
							a.openPluginConfig(p.Name)
						}
					}
					if it := m.Item(trText("移除")).Disabled(a.pluginBusy).Danger(); it.Chosen() {
						name := p.Name
						a.askConfirm(trText("移除插件"),
							trText("将移除「")+name+trText("」的安装副本与持久数据（plugins/data/")+name+trText("），其技能、MCP 与 hooks 随之下线，此操作不可撤销。"),
							trText("移除"), func() { a.removePluginAsync(name) })
					}
				})
			}
		})
		if p.Description != "" {
			components.Text(c, p.Description).FontSize(fontCaption).TextColor(t.TextMuted).Selectable()
		}
		if p.Error != "" {
			components.Text(c, trText("加载失败：")+p.Error).FontSize(fontCaption).TextColor(t.Danger).Selectable()
		} else {
			if len(p.Skills) > 0 {
				pluginDetailLine(c, trText("技能"), strings.Join(p.Skills, trText("、")))
			}
			if len(p.MCPServerCommands) > 0 || len(p.MCPServers) > 0 {
				ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
					summary := strings.Join(p.MCPServers, trText("、"))
					if len(p.MCPServerCommands) > 0 {
						summary = strings.Join(p.MCPServerCommands, trText("；"))
					}
					components.Text(c, "MCP："+summary).FontSize(fontCaption).TextColor(t.TextMuted).Grow(1).MinWidth(120)
					if btn := components.Button(c, trText("查看连接状态"), components.ButtonGhost); btn.Clicked() {
						// 跳到工具页 MCP tab 并按插件名过滤出该插件的服务器卡片。
						a.lists.mcpSearch = p.Name
						a.toolPanel.tab = "mcp"
						a.setNav("tools")
					}
				})
			}
			if len(p.HookCommands) > 0 {
				pluginDetailLine(c, "Hooks", strings.Join(p.HookCommands, trText("；")))
			}
			if len(p.Commands) > 0 {
				names := make([]string, len(p.Commands))
				for i, cmd := range p.Commands {
					names[i] = "/" + p.Name + ":" + cmd
				}
				pluginDetailLine(c, trText("指令"), strings.Join(names, trText("、")))
			}
			if len(p.Agents) > 0 {
				agents := make([]string, len(p.Agents))
				for i, ag := range p.Agents {
					label := p.Name + ":" + ag
					if desc := strings.TrimSpace(p.AgentDescriptions[ag]); desc != "" {
						label += " · " + clipText(desc, 120)
					}
					agents[i] = label
				}
				pluginDetailLine(c, trText("子代理"), strings.Join(agents, trText("、")))
			}
			if len(p.ConfigFields) > 0 {
				pluginDetailLine(c, trText("配置项"), strings.Join(p.ConfigFields, trText("、")))
			}
		}
		for _, w := range p.Warnings {
			components.Text(c, trText("注意：")+w).FontSize(fontCaption).TextColor(t.Warning).Selectable()
		}
		if p.Dir != "" {
			components.Text(c, p.Dir).FontSize(fontCaption).TextColor(t.TextMuted).
				SingleLine().Ellipsis("…").Tooltip(p.Dir)
		}
	})
}

// agentDescriptions 返回插件子代理的描述列表（搜索匹配用）。
func agentDescriptions(p backend.PluginInfo) []string {
	if len(p.AgentDescriptions) == 0 {
		return nil
	}
	out := make([]string, 0, len(p.AgentDescriptions))
	for _, name := range p.Agents {
		if desc := strings.TrimSpace(p.AgentDescriptions[name]); desc != "" {
			out = append(out, desc)
		}
	}
	return out
}

// pluginDetailLine 渲染插件组件摘要的一行（标签加粗弱化、内容可选）。
func pluginDetailLine(c *ui.Context, label, value string) {
	t := c.Theme()
	components.Text(c, label+trText("：")+value).FontSize(fontCaption).TextColor(t.TextMuted).Selectable()
}

// beginPluginBusy / endPluginBusy 统一维护插件/市场域的忙碌标志与服务端版本水印：
// 操作进行中快照不覆盖本地乐观列表；结束后只有版本 >= 提交后版本的快照才允许覆盖。
func (a *chatApp) beginPluginBusy() {
	a.pluginBusy = true
	a.domains.plugins.beginPending()
}

func (a *chatApp) endPluginBusy() {
	a.pluginBusy = false
	a.domains.plugins.settle(a.backend.StateVersion())
}

// installPluginDirAsync 打开系统目录选择框挑选插件目录，交给后端校验并复制到缓存；
// 目录选择与复制都可能阻塞，统一放后台执行，结果经全局提示回执。
func (a *chatApp) installPluginDirAsync() {
	if a.pluginBusy {
		return
	}
	a.beginPluginBusy()
	chooseOpenPathAsync(a, "ui.pluginInstall", mygo.OpenDialogOptions{
		Title:     trText("选择插件目录"),
		Directory: true,
	}, func(path string, err error) {
		if err != nil {
			a.endPluginBusy()
			a.showNotice(trText("打开目录选择框失败：")+err.Error(), false)
			return
		}
		if path == "" {
			a.endPluginBusy()
			return // 用户取消：不打扰
		}
		var name string
		var installErr error
		runAsync(a, "ui.pluginInstall", func() {
			name, installErr = a.backend.InstallPluginDir(path)
		}, func() {
			a.endPluginBusy()
			if installErr != nil {
				a.showNotice(trText("安装失败：")+installErr.Error(), false)
				return
			}
			a.showNotice(trText("已安装插件：")+name, true)
			a.pollSnapshotsAsync()
		})
	})
}

// importPluginZipAsync 打开系统文件选择框挑 zip，交给后端解包校验并安装（不自动启用）。
func (a *chatApp) importPluginZipAsync() {
	if a.pluginBusy {
		return
	}
	a.beginPluginBusy()
	chooseOpenPathAsync(a, "ui.pluginImport", mygo.OpenDialogOptions{
		Title:   trText("导入插件压缩包"),
		Filters: []mygo.FileFilter{{Name: trText("Zip 压缩包"), Extensions: []string{"zip"}}},
	}, func(path string, err error) {
		if err != nil {
			a.endPluginBusy()
			a.showNotice(trText("打开文件选择框失败：")+err.Error(), false)
			return
		}
		if path == "" {
			a.endPluginBusy()
			return // 用户取消：不打扰
		}
		var name string
		var installErr error
		runAsync(a, "ui.pluginImport", func() {
			name, installErr = a.backend.ImportPluginZip(path)
		}, func() {
			a.endPluginBusy()
			if installErr != nil {
				a.showNotice(trText("导入失败：")+installErr.Error(), false)
				return
			}
			a.showNotice(trText("已导入插件：")+name, true)
			a.pollSnapshotsAsync()
		})
	})
}

// requestPluginEnable 启用前弹出确认，明确展示将立即执行的 hooks/MCP 外部进程与接入能力；
// 取消时回滚开关指针；确认后调用后端，失败由 setPluginEnabledAsync 回滚/提示。
func (a *chatApp) requestPluginEnable(p backend.PluginInfo) error {
	if a.pluginBusy {
		return fmt.Errorf("%s", trText("插件操作进行中"))
	}
	name := p.Name
	a.beginPluginBusy()
	a.askConfirmWithCancel(trText("启用插件 ")+name, pluginEnableConfirmBody(p), trText("启用"), func() {
		a.endPluginBusy()
		// 开关已由 commit 置为 true；显式传回滚基准 false，避免确认延迟期间 sent 已被 commit 更新。
		_ = a.setPluginEnabledAsyncWithPrev(name, true, false)
	}, func() {
		a.endPluginBusy()
		a.toggles.pluginOn.rollback(name, false)
	})
	return nil
}

// pluginEnableConfirmBody 组装启用确认正文：逐项列出 hooks、MCP 服务器命令与其他接入能力。
func pluginEnableConfirmBody(p backend.PluginInfo) string {
	var sections []string
	if len(p.HookCommands) > 0 {
		sections = append(sections, trText("Hooks（将执行外部命令）：\n- ")+strings.Join(clipLines(p.HookCommands, 160), "\n- "))
	}
	if len(p.MCPServerCommands) > 0 {
		sections = append(sections, trText("MCP 服务器（将启动/连接外部进程）：\n- ")+strings.Join(clipLines(p.MCPServerCommands, 160), "\n- "))
	}
	if len(p.Commands) > 0 {
		sections = append(sections, trText("指令：")+strings.Join(p.Commands, trText("、")))
	}
	if len(p.Agents) > 0 {
		sections = append(sections, trText("具名子代理：")+strings.Join(p.Agents, trText("、")))
	}
	if len(p.Skills) > 0 {
		sections = append(sections, trText("技能：")+strings.Join(p.Skills, trText("、")))
	}
	if len(sections) == 0 {
		return trText("该插件未声明 hooks 或 MCP 服务器；启用后其技能、指令与子代理将接入当前会话。")
	}
	body := trText("启用「") + p.Name + trText("」后将立即生效以下外部进程/能力：\n\n") + strings.Join(sections, "\n\n")
	return clipText(body, 1600)
}

// clipLines 对每行做截断，避免单条超长命令撑爆确认弹窗。
func clipLines(items []string, n int) []string {
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = clipText(item, n)
	}
	return out
}

// setPluginEnabledAsync 后台启用/停用一个插件：技能、MCP 与 hooks 随状态热挂载/卸载。
// 失败时回滚开关指针与已提交值，避免界面停留在未生效的状态；
// 窗口未就绪（测试路径）同步执行并返回真实错误。
func (a *chatApp) setPluginEnabledAsync(name string, enabled bool) error {
	prev := !enabled
	if sent, ok := a.toggles.pluginOn.sent[name]; ok {
		prev = sent
	}
	return a.setPluginEnabledAsyncWithPrev(name, enabled, prev)
}

// setPluginEnabledAsyncWithPrev 同 setPluginEnabledAsync，并显式指定失败回滚时的已提交值
// （确认弹窗延迟提交时 sent 已被 commit 更新，不能直接沿用）。
// handlePluginSwitch 处理插件开关的用户 Changed 事件：关闭直接提交；开启先弹权限确认。
func (a *chatApp) handlePluginSwitch(p backend.PluginInfo, on bool) {
	if !on {
		_ = a.setPluginEnabledAsync(p.Name, false)
		return
	}
	_ = a.requestPluginEnable(p)
}

func (a *chatApp) setPluginEnabledAsyncWithPrev(name string, enabled, prev bool) error {
	return a.setPluginEnabledCallback(name, enabled, prev, nil)
}

// setPluginEnabledCallback 同 setPluginEnabledAsyncWithPrev，并允许在完成回调末尾（busy 已释放后）串接下一个任务。
func (a *chatApp) setPluginEnabledCallback(name string, enabled, prev bool, onDone func()) error {
	if a.pluginBusy {
		return fmt.Errorf("%s", trText("插件操作进行中"))
	}
	// 事件驱动乐观更新：先把开关指针置为目标值，后台提交失败在 done 回滚。
	if ptr := a.toggles.pluginOn.ptr(name, prev); ptr != nil {
		*ptr = enabled
	}
	a.beginPluginBusy()
	var err error
	runAsync(a, "ui.pluginToggle", func() {
		err = a.backend.SetPluginEnabled(name, enabled)
	}, func() {
		a.endPluginBusy()
		if err != nil {
			a.toggles.pluginOn.rollback(name, prev)
			a.showNotice(trText("插件开关保存失败：")+err.Error(), false)
		} else {
			a.toggles.pluginOn.markSent(name, enabled)
		}
		if err == nil {
			if enabled {
				a.showNotice(trText("已启用插件：")+name, true)
			} else {
				a.showNotice(trText("已停用插件：")+name, true)
			}
		}
		a.pollSnapshotsAsync()
		if onDone != nil {
			onDone()
		}
	})
	return err
}

// removePluginAsync 后台移除一个插件（启用中的由后端先停用），成功后刷新快照。
func (a *chatApp) removePluginAsync(name string) {
	if a.pluginBusy {
		return
	}
	a.beginPluginBusy()
	var err error
	runAsync(a, "ui.pluginRemove", func() {
		err = a.backend.RemovePlugin(name)
	}, func() {
		a.endPluginBusy()
		if err != nil {
			a.showNotice(trText("移除失败：")+err.Error(), false)
			return
		}
		a.showNotice(trText("已移除插件：")+name, true)
		a.pollSnapshotsAsync()
	})
}
