package frontend

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"

	"desktop-agent/backend"
)

// pluginsView 渲染插件面板：顶部子标签在「已安装」与「插件市场」两屏间切换。
// 插件只包含技能：从市场安装后技能立即生效，页面不提供启用开关与插件配置。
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

// pluginTabID 返回当前生效的插件页子标签：未选择时默认「已安装」，与其他管理页保持一致。
func (a *chatApp) pluginTabID() string {
	if a.lists.pluginTab == "market" {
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

// installedPluginsPanel 渲染已安装插件屏：搜索与插件卡片列表。
func (a *chatApp) installedPluginsPanel(c *ui.Context) {
	plugins := filterByKey(a.snapshots.plugins, a.lists.pluginSearch, func(p backend.PluginInfo) string {
		return strings.Join([]string{
			p.Name, p.Marketplace, p.Version, p.Description,
			strings.Join(p.Skills, " "),
		}, " ")
	})

	if len(a.snapshots.plugins) == 0 {
		emptyState(c, lucide.Plug(), trText("暂无已安装插件"), trText("到「插件市场」安装只包含技能的插件。"),
			trText("去插件市场"), func() { a.lists.pluginTab = "market" })
		return
	}

	listSearch(c, &a.lists.pluginSearch, trText("搜索名称 / 描述 / 技能"))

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

// pluginCard 渲染单个插件卡片：展示名称、版本、来源市场、描述、技能列表、告警、目录与移除菜单。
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
			if p.Marketplace != "" {
				components.Badge(c, p.Marketplace, components.BadgeOptions{Tone: components.BadgeNeutral})
			}
			if p.Error != "" {
				components.Badge(c, trText("加载失败"), components.BadgeOptions{Tone: components.BadgeWarning})
			}
			ui.Box(c).Grow(1)
			cardMenuButton(c, func(m *ui.Menu) {
				if it := m.Item(trText("移除")).Disabled(a.pluginBusy).Danger(); it.Chosen() {
					name := p.Name
					a.askConfirm(trText("移除插件"),
						trText("将移除「")+name+trText("」的安装文件，其提供的技能随之下线，此操作不可撤销。"),
						trText("移除"), func() { a.removePluginAsync(name) })
				}
			})
		})
		if p.Description != "" {
			components.Text(c, p.Description).FontSize(fontCaption).TextColor(t.TextMuted).Selectable()
		}
		if p.Error != "" {
			components.Text(c, trText("加载失败：")+trBackendText(p.Error)).FontSize(fontCaption).TextColor(t.Danger).Selectable()
		} else if len(p.Skills) > 0 {
			pluginDetailLine(c, trText("技能"), strings.Join(p.Skills, trText("、")))
		}
		for _, w := range p.Warnings {
			components.Text(c, trText("注意：")+trBackendText(w)).FontSize(fontCaption).TextColor(t.Warning).Selectable()
		}
		if p.Dir != "" {
			components.Text(c, p.Dir).FontSize(fontCaption).TextColor(t.TextMuted).
				SingleLine().Ellipsis("…").Tooltip(p.Dir)
		}
		if msg := a.pluginErrors[pluginErrKey(p.Name)]; msg != "" {
			components.Text(c, msg).FontSize(fontCaption).TextColor(t.Danger).Selectable()
		}
	})
}

// pluginDetailLine 渲染插件摘要的一行（标签加粗弱化、内容可选）。
func pluginDetailLine(c *ui.Context, label, value string) {
	t := c.Theme()
	components.Text(c, label+trText("：")+value).FontSize(fontCaption).TextColor(t.TextMuted).Selectable()
}

// 插件页卡片内的操作失败按条目就地展示，key 区分插件、市场与市场里的插件条目。
func pluginErrKey(name string) string               { return "plugin:" + name }
func marketErrKey(name string) string               { return "market:" + name }
func marketPluginErrKey(market, name string) string { return "market:" + market + "/" + name }

// setPluginError 记录某个条目的操作失败信息（map 延迟初始化，测试可能直接构造 chatApp）。
func (a *chatApp) setPluginError(key, message string) {
	if a.pluginErrors == nil {
		a.pluginErrors = map[string]string{}
	}
	a.pluginErrors[key] = message
}

// beginPluginBusy / endPluginBusy 维护插件/市场操作的忙碌状态与服务端版本水印：
// 操作期间忽略其他插件操作，结束后只有版本不低于操作完成时的快照才覆盖本地状态。
func (a *chatApp) beginPluginBusy() {
	a.pluginBusy = true
	a.domains.plugins.beginPending()
}

func (a *chatApp) endPluginBusy() {
	a.pluginBusy = false
	a.domains.plugins.settle(a.backend.StateVersion())
}

// runPluginOp 统一执行一次插件/市场异步操作：禁用重复提交、就地展示失败原因、
// 成功后清理该条目错误并提示结果和刷新快照。
func (a *chatApp) runPluginOp(taskName, failPrefix, successPrefix, errKey string, op func() (string, error)) {
	if a.pluginBusy {
		return
	}
	delete(a.pluginErrors, errKey)
	a.beginPluginBusy()
	var name string
	var err error
	runAsync(a, taskName, func() {
		name, err = op()
	}, func() {
		a.endPluginBusy()
		if err != nil {
			a.setPluginError(errKey, failPrefix+trErr(err))
			return
		}
		delete(a.pluginErrors, errKey)
		a.showNotice(successPrefix+name, true)
		a.pollSnapshotsAsync()
	})
}

// removePluginAsync 后台移除一个插件并刷新快照。
func (a *chatApp) removePluginAsync(name string) {
	a.runPluginOp("ui.pluginRemove", trText("移除失败："), trText("已移除插件："), pluginErrKey(name), func() (string, error) {
		return name, a.backend.RemovePlugin(name)
	})
}
