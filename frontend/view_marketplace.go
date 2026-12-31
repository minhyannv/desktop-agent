package frontend

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"

	"desktop-agent/backend"
)

// filterMarketplaces 按搜索词过滤市场：市场名或来源命中时保留其全部条目，
// 否则只保留名称/描述/版本命中搜索词的插件条目。
func filterMarketplaces(items []backend.MarketplaceInfo, query string) []backend.MarketplaceInfo {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return items
	}
	out := make([]backend.MarketplaceInfo, 0, len(items))
	for _, mk := range items {
		if strings.Contains(strings.ToLower(mk.Name+" "+mk.Source), q) {
			out = append(out, mk)
			continue
		}
		plugins := filterByKey(mk.Plugins, q, func(p backend.MarketplacePluginInfo) string {
			return p.Name + " " + p.Description + " " + p.Version + " " + p.SourceKind
		})
		if len(plugins) == 0 {
			continue
		}
		mk.Plugins = plugins
		out = append(out, mk)
	}
	return out
}

// marketplacesPanel 渲染插件市场屏：添加入口、搜索、说明、空状态与已添加市场卡片列表。
func (a *chatApp) marketplacesPanel(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(controlGap).Children(func() {
		if a.pluginBusy {
			components.Text(c, trText("处理中…")).FontSize(fontCaption).TextColor(t.TextMuted)
		}
		ui.Box(c).Grow(1)
		if btn := components.Button(c, trText("添加官方市场"), components.ButtonOutline).Disabled(a.pluginBusy); btn.Clicked() {
			a.addMarketplaceAsync(backend.OfficialMarketplaceSource)
		}
		if btn := components.Button(c, trText("添加自定义市场"), components.ButtonOutline).Disabled(a.pluginBusy); btn.Clicked() {
			a.openMarketAdd()
		}
	})
	components.Text(c, trText("插件市场只是目录：添加后不会自动安装插件，插件只包含技能，安装后技能立即生效。")).
		FontSize(fontCaption).TextColor(t.TextMuted)
	if len(a.snapshots.marketplaces) == 0 {
		emptyState(c, lucide.Store(), trText("还没有插件市场"),
			trText("添加官方市场获取官方技能插件目录，或添加自定义市场（本地目录 / Git 仓库）。"), "", nil)
		return
	}
	listSearch(c, &a.lists.marketSearch, trText("搜索市场 / 插件名称 / 描述"))
	markets := filterMarketplaces(a.snapshots.marketplaces, a.lists.marketSearch)
	if len(markets) == 0 {
		emptyState(c, lucide.Store(), trText("没有匹配的插件市场"), trText("换个关键词试试。"),
			trText("清空搜索"), func() { a.lists.marketSearch = "" })
		return
	}
	for _, mk := range markets {
		a.marketplaceCard(c, mk)
	}
}

// marketplaceCard 渲染一个已添加市场：名称/来源/刷新移除操作与插件条目（可安装）。
func (a *chatApp) marketplaceCard(c *ui.Context, mk backend.MarketplaceInfo) {
	t := c.Theme()
	ui.Box(c).FillWidth().Padding(cardPadY, cardPadX).Radius(cardRadius).Background(t.Surface).
		Border(1, t.Border).Gap(space4).Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(controlGap).Children(func() {
			components.Text(c, mk.Name).FontSize(fontSmall).Bold()
			if mk.Error != "" {
				components.Badge(c, trText("清单异常"), components.BadgeOptions{Tone: components.BadgeWarning})
			}
			ui.Box(c).Grow(1)
			if btn := components.Button(c, trText("刷新"), components.ButtonOutline).Disabled(a.pluginBusy); btn.Clicked() {
				a.refreshMarketplaceAsync(mk.Name)
			}
			if btn := components.Button(c, trText("移除"), components.ButtonOutline).Disabled(a.pluginBusy); btn.Clicked() {
				name := mk.Name
				a.askConfirm(trText("移除插件市场"),
					trText("将移除市场「")+name+trText("」的缓存与记录；已安装的插件不受影响。"),
					trText("移除"), func() { a.removeMarketplaceAsync(name) })
			}
		})
		if mk.Source != "" {
			pluginDetailLine(c, trText("来源"), mk.Source)
		}
		if mk.Error != "" {
			components.Text(c, trText("读取失败：")+mk.Error).FontSize(fontCaption).TextColor(t.Danger).Selectable()
		}
		if msg := a.pluginErrors[marketErrKey(mk.Name)]; msg != "" {
			components.Text(c, msg).FontSize(fontCaption).TextColor(t.Danger).Selectable()
		}
		if mk.Error == "" && len(mk.Plugins) == 0 {
			components.Text(c, trText("该市场暂无插件条目。")).FontSize(fontCaption).TextColor(t.TextMuted)
		} else {
			ui.Box(c).FillWidth().Height(1).Background(t.Border)
			ui.Column(c).FillWidth().Gap(space8).Children(func() {
				for _, p := range mk.Plugins {
					plugin := p
					market := mk.Name
					ui.Column(c).FillWidth().Gap(2).Children(func() {
						ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(space8).Children(func() {
							components.Text(c, plugin.Name).FontSize(fontSmall).Bold()
							if plugin.Version != "" {
								components.Badge(c, "v"+strings.TrimPrefix(plugin.Version, "v"),
									components.BadgeOptions{Tone: components.BadgeNeutral})
							}
							if plugin.SourceKind != "" {
								components.Badge(c, plugin.SourceKind, components.BadgeOptions{Tone: components.BadgeNeutral})
							}
							ui.Box(c).Grow(1)
							if plugin.Installed {
								components.Badge(c, trText("已安装"), components.BadgeOptions{Tone: components.BadgeNeutral})
								if plugin.HasUpdate {
									if btn := components.Button(c, trText("更新"), components.ButtonOutline).Disabled(a.pluginBusy); btn.Clicked() {
										a.updateMarketplacePluginAsync(market, plugin.Name)
									}
								}
							} else if btn := components.Button(c, trText("安装"), components.ButtonSecondary).Disabled(a.pluginBusy); btn.Clicked() {
								a.installMarketplacePluginAsync(market, plugin.Name)
							}
						})
						if plugin.Description != "" {
							components.Text(c, plugin.Description).FontSize(fontCaption).TextColor(t.TextMuted).Selectable()
						}
						if msg := a.pluginErrors[marketPluginErrKey(market, plugin.Name)]; msg != "" {
							components.Text(c, msg).FontSize(fontCaption).TextColor(t.Danger).Selectable()
						}
					})
				}
			})
		}
	})
}

// openMarketAdd 打开添加市场对话框。
func (a *chatApp) openMarketAdd() {
	if a.rejectOtherOrdinaryDialog(dialogMarketAdd) {
		return
	}
	a.marketAdd.open = true
	a.marketAdd.err = ""
}

// addMarketplaceAsync 后台拉取并添加一个插件市场；失败保留对话框并展示原因。
func (a *chatApp) addMarketplaceAsync(source string) {
	if a.pluginBusy {
		return
	}
	source = strings.TrimSpace(source)
	if source == "" {
		a.marketAdd.err = trText("请输入市场来源")
		return
	}
	a.beginPluginBusy()
	var name string
	var err error
	runAsync(a, "ui.marketAdd", func() {
		name, err = a.backend.AddMarketplace(source)
	}, func() {
		a.endPluginBusy()
		if err != nil {
			if a.marketAdd.open {
				a.marketAdd.err = trText("添加失败：") + trErr(err)
			} else {
				a.showNotice(trText("添加插件市场失败：")+trErr(err), false)
			}
			return
		}
		a.marketAdd.open = false
		a.marketAdd.source = ""
		a.marketAdd.err = ""
		a.showNotice(trText("已添加插件市场：")+name, true)
		a.pollSnapshotsAsync()
	})
}

// removeMarketplaceAsync 后台移除一个插件市场并刷新快照。
func (a *chatApp) removeMarketplaceAsync(name string) {
	a.runPluginOp("ui.marketRemove", trText("移除插件市场失败："), trText("已移除插件市场："), marketErrKey(name), func() (string, error) {
		return name, a.backend.RemoveMarketplace(name)
	})
}

// refreshMarketplaceAsync 后台按记录来源刷新市场缓存。
func (a *chatApp) refreshMarketplaceAsync(name string) {
	a.runPluginOp("ui.marketRefresh", trText("刷新插件市场失败："), trText("已刷新插件市场："), marketErrKey(name), func() (string, error) {
		return name, a.backend.RefreshMarketplace(name)
	})
}

// installMarketplacePluginAsync 后台从市场安装指定技能插件，成功后技能立即生效。
func (a *chatApp) installMarketplacePluginAsync(market, pluginName string) {
	a.runPluginOp("ui.marketInstall", trText("从市场安装失败："), trText("已安装插件："), marketPluginErrKey(market, pluginName), func() (string, error) {
		return a.backend.InstallMarketplacePlugin(market, pluginName)
	})
}

// updateMarketplacePluginAsync 后台从市场更新已安装插件。
func (a *chatApp) updateMarketplacePluginAsync(market, pluginName string) {
	a.runPluginOp("ui.marketUpdate", trText("更新插件失败："), trText("已更新插件："), marketPluginErrKey(market, pluginName), func() (string, error) {
		return a.backend.UpdateMarketplacePlugin(market, pluginName)
	})
}

// marketAddDialog 渲染添加插件市场对话框。
func (a *chatApp) marketAddDialog(c *ui.Context) {
	st := &a.marketAdd
	if !st.open {
		return
	}
	t := c.Theme()
	frameDialog(c, &st.open, dialogMD, func() {
		ui.Column(c).FillWidth().Gap(sectionGap).Children(func() {
			dialogHeader(c, trText("添加插件市场"), func() { st.open = false })
			components.Text(c, trText("输入本地目录路径或 Git 仓库（owner/repo 或 http(s) Git 地址）。官方市场为 anthropics/claude-plugins-official。")).
				FontSize(fontCaption).TextColor(t.TextMuted)
			components.TextBox(c, &st.source, components.TextBoxOptions{}).
				Placeholder(trText("例如 ./my-marketplace 或 owner/repo")).FillWidth()
			if st.err != "" {
				components.Text(c, st.err).FontSize(fontCaption).TextColor(t.Danger).Selectable()
			}
			dialogActions(c,
				dialogAction{label: trText("取消"), variant: components.ButtonOutline, onClick: func() { st.open = false }},
				dialogAction{label: func() string {
					if a.pluginBusy {
						return trText("添加中…")
					}
					return trText("添加")
				}(), variant: components.ButtonPrimary, disabled: a.pluginBusy,
					onClick: func() { a.addMarketplaceAsync(st.source) }},
			)
		})
	})
}
