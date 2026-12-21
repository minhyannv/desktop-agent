package frontend

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"

	"desktop-agent/backend"
)

// pluginsView 渲染插件面板：已安装插件列表（名称/版本/组件摘要/告警/加载错误）
// 与启用开关；顶部提供本地目录安装与 zip 导入，卡片菜单提供移除。
// 插件安装后默认停用，启用由用户显式切换（hooks/MCP 会执行外部进程）。
func (a *chatApp) pluginsView(c *ui.Context) {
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
			strings.Join(p.ConfigFields, " "),
		}, " ")
	})

	pageLayout(c, func() {
		pageHeader(c, "插件", fmt.Sprintf("%d 个插件", len(a.snapshots.plugins)), func() {
			if btn := components.Button(c, "安装目录", components.ButtonOutline).Disabled(a.pluginBusy); btn.Clicked() {
				a.installPluginDirAsync()
			}
			if btn := components.Button(c, "导入压缩包", components.ButtonOutline).Disabled(a.pluginBusy); btn.Clicked() {
				a.importPluginZipAsync()
			}
		})

		components.Text(c, "插件是本地目录包（兼容 Claude Code / Codex 布局），安装后默认停用；启用后其技能、MCP 服务器、hooks、斜杠命令与具名子代理接入当前会话。").
			FontSize(fontCaption).TextColor(t.TextMuted)

		a.marketplacesSection(c)

		if len(a.snapshots.plugins) == 0 {
			emptyState(c, lucide.Plug(), "暂无插件", "安装本地插件目录，或导入插件 zip 压缩包。",
				"安装目录", func() { a.installPluginDirAsync() })
			return
		}

		listSearch(c, &a.lists.pluginSearch, "搜索名称 / 描述 / 组件")

		if len(plugins) == 0 {
			emptyState(c, lucide.Plug(), "没有匹配的插件", "换个关键词试试。",
				"清空搜索", func() { a.lists.pluginSearch = "" })
			return
		}

		a.lists.pluginList.Key = func(i int) any { return plugins[i].Name }
		components.List(c, &a.lists.pluginList, len(plugins), func(i int) {
			a.pluginCard(c, plugins[i])
		}).Grow(1).Gap(space8)
	})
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
				components.Badge(c, "加载失败", components.BadgeOptions{Tone: components.BadgeWarning})
			}
			ui.Box(c).Grow(1)
			if p.Error == "" {
				components.Switch(c, a.toggles.pluginOn.ptr(p.Name, p.Enabled), "启用 "+p.Name,
					components.SwitchOptions{HideLabel: true, Compact: true})
				cardMenuButton(c, func(m *ui.Menu) {
					if len(p.ConfigFields) > 0 {
						if m.Item("配置").Chosen() {
							a.openPluginConfig(p.Name)
						}
					}
					if it := m.Item("移除").Danger(); it.Chosen() {
						name := p.Name
						a.askConfirm("移除插件",
							"将移除「"+name+"」的安装副本与持久数据（plugins/data/"+name+"），其技能、MCP 与 hooks 随之下线，此操作不可撤销。",
							"移除", func() { a.removePluginAsync(name) })
					}
				})
			}
		})
		a.toggles.pluginOn.commit(p.Name, func(on bool) {
			a.setPluginEnabledAsync(p.Name, on)
		})
		if p.Description != "" {
			components.Text(c, p.Description).FontSize(fontCaption).TextColor(t.TextMuted).Selectable()
		}
		if p.Error != "" {
			components.Text(c, "加载失败："+p.Error).FontSize(fontCaption).TextColor(t.Danger).Selectable()
		} else {
			if len(p.Skills) > 0 {
				pluginDetailLine(c, "技能", strings.Join(p.Skills, "、"))
			}
			if len(p.MCPServerCommands) > 0 {
				pluginDetailLine(c, "MCP", strings.Join(p.MCPServerCommands, "；"))
			} else if len(p.MCPServers) > 0 {
				pluginDetailLine(c, "MCP", strings.Join(p.MCPServers, "、"))
			}
			if len(p.HookCommands) > 0 {
				pluginDetailLine(c, "Hooks", strings.Join(p.HookCommands, "；"))
			}
			if len(p.Commands) > 0 {
				names := make([]string, len(p.Commands))
				for i, cmd := range p.Commands {
					names[i] = "/" + p.Name + ":" + cmd
				}
				pluginDetailLine(c, "命令", strings.Join(names, "、"))
			}
			if len(p.Agents) > 0 {
				agents := make([]string, len(p.Agents))
				for i, ag := range p.Agents {
					agents[i] = p.Name + ":" + ag
				}
				pluginDetailLine(c, "子代理", strings.Join(agents, "、"))
			}
			if len(p.ConfigFields) > 0 {
				pluginDetailLine(c, "配置项", strings.Join(p.ConfigFields, "、"))
			}
		}
		for _, w := range p.Warnings {
			components.Text(c, "注意："+w).FontSize(fontCaption).TextColor(t.Warning).Selectable()
		}
		if p.Dir != "" {
			components.Text(c, p.Dir).FontSize(fontCaption).TextColor(t.TextMuted).
				SingleLine().Ellipsis("…").Tooltip(p.Dir)
		}
	})
}

// pluginDetailLine 渲染插件组件摘要的一行（标签加粗弱化、内容可选）。
func pluginDetailLine(c *ui.Context, label, value string) {
	t := c.Theme()
	components.Text(c, label+"："+value).FontSize(fontCaption).TextColor(t.TextMuted).Selectable()
}

// installPluginDirAsync 打开系统目录选择框挑选插件目录，交给后端校验并复制到缓存；
// 目录选择与复制都可能阻塞，统一放后台执行，结果经全局提示回执。
func (a *chatApp) installPluginDirAsync() {
	if a.pluginBusy {
		return
	}
	a.pluginBusy = true
	chooseOpenPathAsync(a, "ui.pluginInstall", mygo.OpenDialogOptions{
		Title:     "选择插件目录",
		Directory: true,
	}, func(path string, err error) {
		if err != nil {
			a.pluginBusy = false
			a.showNotice("打开目录选择框失败："+err.Error(), false)
			return
		}
		if path == "" {
			a.pluginBusy = false
			return // 用户取消：不打扰
		}
		var name string
		var installErr error
		runAsync(a, "ui.pluginInstall", func() {
			name, installErr = a.backend.InstallPluginDir(path)
		}, func() {
			a.pluginBusy = false
			if installErr != nil {
				a.showNotice("安装失败："+installErr.Error(), false)
				return
			}
			a.showNotice("已安装插件："+name, true)
			a.pollSnapshotsAsync()
		})
	})
}

// importPluginZipAsync 打开系统文件选择框挑 zip，交给后端解包校验并安装（不自动启用）。
func (a *chatApp) importPluginZipAsync() {
	if a.pluginBusy {
		return
	}
	a.pluginBusy = true
	chooseOpenPathAsync(a, "ui.pluginImport", mygo.OpenDialogOptions{
		Title:   "导入插件压缩包",
		Filters: []mygo.FileFilter{{Name: "Zip 压缩包", Extensions: []string{"zip"}}},
	}, func(path string, err error) {
		if err != nil {
			a.pluginBusy = false
			a.showNotice("打开文件选择框失败："+err.Error(), false)
			return
		}
		if path == "" {
			a.pluginBusy = false
			return // 用户取消：不打扰
		}
		var name string
		var installErr error
		runAsync(a, "ui.pluginImport", func() {
			name, installErr = a.backend.ImportPluginZip(path)
		}, func() {
			a.pluginBusy = false
			if installErr != nil {
				a.showNotice("导入失败："+installErr.Error(), false)
				return
			}
			a.showNotice("已导入插件："+name, true)
			a.pollSnapshotsAsync()
		})
	})
}

// setPluginEnabledAsync 后台启用/停用一个插件：技能、MCP 与 hooks 随状态热挂载/卸载。
func (a *chatApp) setPluginEnabledAsync(name string, enabled bool) {
	if a.pluginBusy {
		return
	}
	a.pluginBusy = true
	var err error
	runAsync(a, "ui.pluginToggle", func() {
		err = a.backend.SetPluginEnabled(name, enabled)
	}, func() {
		a.pluginBusy = false
		if err != nil {
			a.showNotice("插件开关保存失败："+err.Error(), false)
		} else if enabled {
			a.showNotice("已启用插件："+name, true)
		} else {
			a.showNotice("已停用插件："+name, true)
		}
		a.pollSnapshotsAsync()
	})
}

// removePluginAsync 后台移除一个插件（启用中的由后端先停用），成功后刷新快照。
func (a *chatApp) removePluginAsync(name string) {
	if a.pluginBusy {
		return
	}
	a.pluginBusy = true
	var err error
	runAsync(a, "ui.pluginRemove", func() {
		err = a.backend.RemovePlugin(name)
	}, func() {
		a.pluginBusy = false
		if err != nil {
			a.showNotice("移除失败："+err.Error(), false)
			return
		}
		a.showNotice("已移除插件："+name, true)
		a.pollSnapshotsAsync()
	})
}

// marketplacesSection 渲染插件市场区域：添加官方/自定义市场，列出市场及其插件条目。
func (a *chatApp) marketplacesSection(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).FillWidth().Gap(space8).Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(controlGap).Children(func() {
			components.Icon(c, lucide.Store()).Size(14, 14).TextColor(t.TextMuted)
			components.Text(c, "插件市场").FontSize(fontSmall).Bold()
			ui.Box(c).Grow(1)
			if btn := components.Button(c, "添加官方市场", components.ButtonOutline).Disabled(a.pluginBusy); btn.Clicked() {
				a.addMarketplaceAsync(backend.OfficialMarketplaceSource)
			}
			if btn := components.Button(c, "添加市场", components.ButtonOutline).Disabled(a.pluginBusy); btn.Clicked() {
				a.openMarketAdd()
			}
		})
		components.Text(c, "支持本地目录、Git 仓库（owner/repo 或 Git 地址）与 npm:包名；添加后可在市场条目中安装插件。").
			FontSize(fontCaption).TextColor(t.TextMuted)
		if len(a.snapshots.marketplaces) == 0 {
			components.Text(c, "尚未添加插件市场。").FontSize(fontCaption).TextColor(t.TextMuted)
			return
		}
		for _, mk := range a.snapshots.marketplaces {
			a.marketplaceCard(c, mk)
		}
	})
}

// marketplaceCard 渲染一个已添加市场：名称/来源/刷新移除操作与插件条目（可安装）。
func (a *chatApp) marketplaceCard(c *ui.Context, mk backend.MarketplaceInfo) {
	t := c.Theme()
	ui.Box(c).FillWidth().Padding(cardPadY, cardPadX).Radius(cardRadius).Background(t.Surface).
		Border(1, t.Border).Gap(space4).Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(controlGap).Children(func() {
			components.Text(c, mk.Name).FontSize(fontSmall).Bold()
			if mk.Error != "" {
				components.Badge(c, "清单异常", components.BadgeOptions{Tone: components.BadgeWarning})
			}
			ui.Box(c).Grow(1)
			if btn := components.Button(c, "刷新", components.ButtonOutline).Disabled(a.pluginBusy); btn.Clicked() {
				a.refreshMarketplaceAsync(mk.Name)
			}
			if btn := components.Button(c, "移除", components.ButtonOutline).Disabled(a.pluginBusy); btn.Clicked() {
				name := mk.Name
				a.askConfirm("移除插件市场",
					"将移除市场「"+name+"」的缓存与记录；已安装的插件不受影响。",
					"移除", func() { a.removeMarketplaceAsync(name) })
			}
		})
		if mk.Source != "" {
			pluginDetailLine(c, "来源", mk.Source)
		}
		if mk.Error != "" {
			components.Text(c, "读取失败："+mk.Error).FontSize(fontCaption).TextColor(t.Danger).Selectable()
		}
		if len(mk.Plugins) == 0 {
			components.Text(c, "该市场暂无插件条目。").FontSize(fontCaption).TextColor(t.TextMuted)
		}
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
						components.Badge(c, "已安装", components.BadgeOptions{Tone: components.BadgeNeutral})
					} else if btn := components.Button(c, "安装", components.ButtonSecondary).Disabled(a.pluginBusy); btn.Clicked() {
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

// openMarketAdd 打开添加市场对话框。
func (a *chatApp) openMarketAdd() {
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
		a.marketAdd.err = "请输入市场来源"
		return
	}
	a.pluginBusy = true
	var name string
	var err error
	runAsync(a, "ui.marketAdd", func() {
		name, err = a.backend.AddMarketplace(source)
	}, func() {
		a.pluginBusy = false
		if err != nil {
			if a.marketAdd.open {
				a.marketAdd.err = "添加失败：" + err.Error()
			} else {
				a.showNotice("添加插件市场失败："+err.Error(), false)
			}
			return
		}
		a.marketAdd.open = false
		a.marketAdd.source = ""
		a.marketAdd.err = ""
		a.showNotice("已添加插件市场："+name, true)
		a.pollSnapshotsAsync()
	})
}

// removeMarketplaceAsync 后台移除一个插件市场并刷新快照。
func (a *chatApp) removeMarketplaceAsync(name string) {
	if a.pluginBusy {
		return
	}
	a.pluginBusy = true
	var err error
	runAsync(a, "ui.marketRemove", func() {
		err = a.backend.RemoveMarketplace(name)
	}, func() {
		a.pluginBusy = false
		if err != nil {
			a.showNotice("移除插件市场失败："+err.Error(), false)
			return
		}
		a.showNotice("已移除插件市场："+name, true)
		a.pollSnapshotsAsync()
	})
}

// refreshMarketplaceAsync 后台按记录来源刷新市场缓存。
func (a *chatApp) refreshMarketplaceAsync(name string) {
	if a.pluginBusy {
		return
	}
	a.pluginBusy = true
	var err error
	runAsync(a, "ui.marketRefresh", func() {
		err = a.backend.RefreshMarketplace(name)
	}, func() {
		a.pluginBusy = false
		if err != nil {
			a.showNotice("刷新插件市场失败："+err.Error(), false)
			return
		}
		a.showNotice("已刷新插件市场："+name, true)
		a.pollSnapshotsAsync()
	})
}

// installMarketplacePluginAsync 后台从市场安装指定插件（不自动启用）。
func (a *chatApp) installMarketplacePluginAsync(market, pluginName string) {
	if a.pluginBusy {
		return
	}
	a.pluginBusy = true
	var name string
	var err error
	runAsync(a, "ui.marketInstall", func() {
		name, err = a.backend.InstallMarketplacePlugin(market, pluginName)
	}, func() {
		a.pluginBusy = false
		if err != nil {
			a.showNotice("从市场安装失败："+err.Error(), false)
			return
		}
		a.showNotice("已安装插件："+name+"（默认停用，启用前请确认其权限）", true)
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
			dialogHeader(c, "添加插件市场", func() { st.open = false })
			components.Text(c, "输入本地目录路径、Git 仓库（owner/repo 或 Git 地址）或 npm:包名。官方市场为 anthropics/claude-plugins-official。").
				FontSize(fontCaption).TextColor(t.TextMuted)
			components.TextBox(c, &st.source, components.TextBoxOptions{}).
				Placeholder("例如 ./my-marketplace、owner/repo 或 npm:pkg").FillWidth()
			if st.err != "" {
				components.Text(c, st.err).FontSize(fontCaption).TextColor(t.Danger).Selectable()
			}
			dialogActions(c,
				dialogAction{label: "取消", variant: components.ButtonOutline, onClick: func() { st.open = false }},
				dialogAction{label: "添加", variant: components.ButtonPrimary, disabled: a.pluginBusy,
					onClick: func() { a.addMarketplaceAsync(st.source) }},
			)
		})
	})
}

// openPluginConfig 打开插件配置对话框：后台读取字段声明与当前值。
func (a *chatApp) openPluginConfig(name string) {
	a.pluginConfig = pluginConfigState{open: true, plugin: name, loading: true}
	var info backend.PluginConfigInfo
	var err error
	runAsync(a, "ui.pluginConfigLoad", func() {
		info, err = a.backend.GetPluginConfig(name)
	}, func() {
		if a.pluginConfig.plugin != name {
			return
		}
		a.pluginConfig.loading = false
		if err != nil {
			a.pluginConfig.err = "读取配置失败：" + err.Error()
			return
		}
		a.pluginConfig.fields = info.Fields
		a.pluginConfig.values = map[string]*string{}
		a.pluginConfig.bools = map[string]*bool{}
		for _, f := range info.Fields {
			field := f
			if field.Type == "boolean" {
				b := false
				if v, ok := info.Values[field.Key].(bool); ok {
					b = v
				} else if d, ok := field.Default.(bool); ok {
					b = d
				}
				val := b
				a.pluginConfig.bools[field.Key] = &val
				continue
			}
			s := ""
			if !field.Sensitive {
				if v, ok := info.Values[field.Key]; ok {
					s = formatConfigValue(v)
				} else if field.Default != nil {
					s = formatConfigValue(field.Default)
				}
			}
			val := s
			a.pluginConfig.values[field.Key] = &val
		}
	})
}

// formatConfigValue 把配置值渲染到输入框文本。
func formatConfigValue(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		if x {
			return "true"
		}
		return "false"
	case []any:
		parts := make([]string, 0, len(x))
		for _, item := range x {
			parts = append(parts, formatConfigValue(item))
		}
		return strings.Join(parts, ", ")
	default:
		return fmt.Sprintf("%v", v)
	}
}

// savePluginConfig 收集表单值并按字段类型转换为后端配置值。
func (a *chatApp) savePluginConfig() {
	st := &a.pluginConfig
	if st.saving || st.loading {
		return
	}
	values := map[string]any{}
	for _, f := range st.fields {
		field := f
		if field.Type == "boolean" {
			b := false
			if p := st.bools[field.Key]; p != nil {
				b = *p
			}
			values[field.Key] = b
			continue
		}
		p := st.values[field.Key]
		if p == nil {
			continue
		}
		raw := *p
		trimmed := strings.TrimSpace(raw)
		if field.Sensitive && trimmed == "" {
			continue // 敏感值留空：保持已保存值不变
		}
		if field.Type == "number" {
			if trimmed == "" {
				continue
			}
			n, err := strconv.ParseFloat(trimmed, 64)
			if err != nil {
				st.err = "配置项「" + field.Title + "」需要数字"
				return
			}
			values[field.Key] = n
			continue
		}
		values[field.Key] = raw
	}
	name := st.plugin
	st.saving = true
	st.err = ""
	var err error
	runAsync(a, "ui.pluginConfigSave", func() {
		err = a.backend.SetPluginConfig(name, values)
	}, func() {
		st.saving = false
		if err != nil {
			st.err = "保存失败：" + err.Error()
			return
		}
		st.open = false
		st.err = ""
		a.showNotice("已保存插件配置："+name, true)
		a.pollSnapshotsAsync()
	})
}

// pluginConfigDialog 渲染插件配置表单对话框（userConfig 字段）。
func (a *chatApp) pluginConfigDialog(c *ui.Context) {
	st := &a.pluginConfig
	if !st.open {
		return
	}
	t := c.Theme()
	frameDialog(c, &st.open, dialogLG, func() {
		ui.Column(c).FillWidth().Gap(sectionGap).Children(func() {
			dialogHeader(c, "插件配置 · "+st.plugin, func() { st.open = false })
			if st.loading {
				components.Text(c, "正在读取配置…").FontSize(fontSmall).TextColor(t.TextMuted)
				return
			}
			if len(st.fields) == 0 && st.err == "" {
				components.Text(c, "该插件没有可配置项。").FontSize(fontSmall).TextColor(t.TextMuted)
			}
			for _, f := range st.fields {
				field := f
				ui.Column(c).FillWidth().Gap(2).Children(func() {
					ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(space8).Children(func() {
						components.Text(c, field.Title).FontSize(fontSmall).Bold()
						if field.Required {
							components.Badge(c, "必填", components.BadgeOptions{Tone: components.BadgeWarning})
						}
						if field.Sensitive {
							components.Badge(c, "敏感", components.BadgeOptions{Tone: components.BadgeNeutral})
						}
						if field.Key != field.Title {
							components.Text(c, field.Key).FontSize(fontCaption).TextColor(t.TextMuted)
						}
					})
					if field.Description != "" {
						components.Text(c, field.Description).FontSize(fontCaption).TextColor(t.TextMuted).Selectable()
					}
					if field.Type == "boolean" {
						if st.bools[field.Key] == nil {
							b := false
							st.bools[field.Key] = &b
						}
						components.Switch(c, st.bools[field.Key], field.Title,
							components.SwitchOptions{HideLabel: true, Compact: true})
					} else {
						if st.values[field.Key] == nil {
							s := ""
							st.values[field.Key] = &s
						}
						placeholder := ""
						switch field.Type {
						case "directory":
							placeholder = "目录路径"
						case "file":
							placeholder = "文件路径"
						default:
							if field.Sensitive {
								placeholder = "留空保持不变"
							} else if len(field.Options) > 0 {
								placeholder = "可选：" + strings.Join(field.Options, " / ")
							}
						}
						box := components.TextBox(c, st.values[field.Key], components.TextBoxOptions{}).
							Placeholder(placeholder).FillWidth()
						if field.Sensitive {
							box = box.Password()
						}
					}
				})
			}
			if st.err != "" {
				components.Text(c, st.err).FontSize(fontCaption).TextColor(t.Danger).Selectable()
			}
			dialogActions(c,
				dialogAction{label: "取消", variant: components.ButtonOutline, onClick: func() { st.open = false }},
				dialogAction{label: "保存", variant: components.ButtonPrimary, disabled: st.saving,
					onClick: a.savePluginConfig},
			)
		})
	})
}
