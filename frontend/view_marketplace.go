package frontend

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"

	"desktop-agent/backend"
)

// marketplacesPanel 渲染插件市场屏：添加入口、说明、空状态与已添加市场卡片列表。
func (a *chatApp) marketplacesPanel(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(controlGap).Children(func() {
		ui.Box(c).Grow(1)
		if btn := components.Button(c, trText("添加官方市场"), components.ButtonOutline).Disabled(a.pluginBusy); btn.Clicked() {
			a.addMarketplaceAsync(backend.OfficialMarketplaceSource)
		}
		if btn := components.Button(c, trText("添加自定义市场"), components.ButtonOutline).Disabled(a.pluginBusy); btn.Clicked() {
			a.openMarketAdd()
		}
	})
	components.Text(c, trText("插件市场只是目录：添加后不会自动安装插件，可在条目中安装或更新。")).
		FontSize(fontCaption).TextColor(t.TextMuted)
	if len(a.snapshots.marketplaces) == 0 {
		emptyState(c, lucide.Store(), trText("还没有插件市场"),
			trText("添加官方市场获取官方插件目录，或添加自定义市场（Git 仓库 / 本地目录 / npm 包）。"),
			trText("添加官方市场"), func() { a.addMarketplaceAsync(backend.OfficialMarketplaceSource) })
		return
	}
	for _, mk := range a.snapshots.marketplaces {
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
		if len(mk.Plugins) == 0 {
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
								if a.pluginHasUpdate(plugin) {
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
				a.marketAdd.err = trText("添加失败：") + err.Error()
			} else {
				a.showNotice(trText("添加插件市场失败：")+err.Error(), false)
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
	if a.pluginBusy {
		return
	}
	a.beginPluginBusy()
	var err error
	runAsync(a, "ui.marketRemove", func() {
		err = a.backend.RemoveMarketplace(name)
	}, func() {
		a.endPluginBusy()
		if err != nil {
			a.showNotice(trText("移除插件市场失败：")+err.Error(), false)
			return
		}
		a.showNotice(trText("已移除插件市场：")+name, true)
		a.pollSnapshotsAsync()
	})
}

// refreshMarketplaceAsync 后台按记录来源刷新市场缓存。
func (a *chatApp) refreshMarketplaceAsync(name string) {
	if a.pluginBusy {
		return
	}
	a.beginPluginBusy()
	var err error
	runAsync(a, "ui.marketRefresh", func() {
		err = a.backend.RefreshMarketplace(name)
	}, func() {
		a.endPluginBusy()
		if err != nil {
			a.showNotice(trText("刷新插件市场失败：")+err.Error(), false)
			return
		}
		a.showNotice(trText("已刷新插件市场：")+name, true)
		a.pollSnapshotsAsync()
	})
}

// installMarketplacePluginAsync 后台从市场安装指定插件（不自动启用）。
func (a *chatApp) installMarketplacePluginAsync(market, pluginName string) {
	if a.pluginBusy {
		return
	}
	a.beginPluginBusy()
	var name string
	var err error
	runAsync(a, "ui.marketInstall", func() {
		name, err = a.backend.InstallMarketplacePlugin(market, pluginName)
	}, func() {
		a.endPluginBusy()
		if err != nil {
			a.showNotice(trText("从市场安装失败：")+err.Error(), false)
			return
		}
		a.showNotice(trText("已安装插件：")+name+trText("（默认停用，启用前请确认其权限）"), true)
		a.pollSnapshotsAsync()
	})
}

// pluginHasUpdate 判断市场条目版本是否高于/不同于本机已安装版本（本机未安装或版本未知时不提示）。
func (a *chatApp) pluginHasUpdate(plugin backend.MarketplacePluginInfo) bool {
	if plugin.Version == "" {
		return false
	}
	for _, p := range a.snapshots.plugins {
		if p.Name == plugin.Name && p.Error == "" && p.Version != "" && p.Version != plugin.Version {
			return true
		}
	}
	return false
}

// updateMarketplacePluginAsync 后台从市场更新已安装插件（保留数据目录与启用状态）。
func (a *chatApp) updateMarketplacePluginAsync(market, pluginName string) {
	if a.pluginBusy {
		return
	}
	a.beginPluginBusy()
	var name string
	var err error
	runAsync(a, "ui.marketUpdate", func() {
		name, err = a.backend.UpdateMarketplacePlugin(market, pluginName)
	}, func() {
		a.endPluginBusy()
		if err != nil {
			a.showNotice(trText("更新插件失败：")+err.Error(), false)
			return
		}
		a.showNotice(trText("已更新插件：")+name, true)
		a.pollSnapshotsAsync()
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
			components.Text(c, trText("输入本地目录路径、Git 仓库（owner/repo 或 Git 地址）或 npm:包名。官方市场为 anthropics/claude-plugins-official。")).
				FontSize(fontCaption).TextColor(t.TextMuted)
			components.TextBox(c, &st.source, components.TextBoxOptions{}).
				Placeholder(trText("例如 ./my-marketplace、owner/repo 或 npm:pkg")).FillWidth()
			if st.err != "" {
				components.Text(c, st.err).FontSize(fontCaption).TextColor(t.Danger).Selectable()
			}
			dialogActions(c,
				dialogAction{label: trText("取消"), variant: components.ButtonOutline, onClick: func() { st.open = false }},
				dialogAction{label: trText("添加"), variant: components.ButtonPrimary, disabled: a.pluginBusy,
					onClick: func() { a.addMarketplaceAsync(st.source) }},
			)
		})
	})
}
