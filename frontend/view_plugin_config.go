package frontend

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"

	"desktop-agent/backend"
)

// openPluginConfig 打开插件配置对话框：后台读取字段声明与当前值。
func (a *chatApp) openPluginConfig(name string) {
	if a.rejectOtherOrdinaryDialog(dialogPluginConfig) {
		return
	}
	oldGen := a.pluginConfig.gen
	gen := oldGen.next()
	a.pluginConfig = pluginConfigState{open: true, plugin: name, loading: true, gen: oldGen}
	var info backend.PluginConfigInfo
	var err error
	runAsync(a, "ui.pluginConfigLoad", func() {
		info, err = a.backend.GetPluginConfig(name)
	}, func() {
		if !a.pluginConfig.gen.current(gen) || a.pluginConfig.plugin != name {
			return
		}
		a.pluginConfig.loading = false
		if err != nil {
			a.pluginConfig.loadFailed = true
			a.pluginConfig.err = trText("读取配置失败：") + err.Error()
			return
		}
		a.pluginConfig.fields = info.Fields
		a.pluginConfig.values = map[string]*string{}
		a.pluginConfig.bools = map[string]*bool{}
		a.pluginConfig.multi = map[string]map[string]*bool{}
		for _, f := range info.Fields {
			field := f
			if field.Multiple {
				if len(field.Options) > 0 {
					chosen := map[string]bool{}
					// 敏感多选不回显已保存值，也不把默认值预勾选成用户输入，
					// 否则直接保存会用默认值覆盖已有敏感配置。
					if !field.Sensitive {
						var raw any
						if v, ok := info.Values[field.Key]; ok {
							raw = v
						} else if field.Default != nil {
							raw = field.Default
						}
						for _, item := range configListItems(raw) {
							chosen[formatConfigValue(item)] = true
						}
					}
					opts := make(map[string]*bool, len(field.Options))
					for _, opt := range field.Options {
						b := chosen[opt]
						val := b
						opts[opt] = &val
					}
					a.pluginConfig.multi[field.Key] = opts
					continue
				}
				s := ""
				if !field.Sensitive {
					if v, ok := info.Values[field.Key]; ok {
						s = formatConfigList(v)
					} else if field.Default != nil {
						s = formatConfigList(field.Default)
					}
				}
				val := s
				a.pluginConfig.values[field.Key] = &val
				continue
			}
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

// configListItems 把 multiple 配置值归一为列表项。
func configListItems(v any) []any {
	switch x := v.(type) {
	case nil:
		return nil
	case []any:
		return x
	case []string:
		out := make([]any, len(x))
		for i, s := range x {
			out[i] = s
		}
		return out
	default:
		return []any{v}
	}
}

// formatConfigList 把 multiple 配置值渲染为每行一个值的文本。
func formatConfigList(v any) string {
	items := configListItems(v)
	parts := make([]string, 0, len(items))
	for _, item := range items {
		parts = append(parts, formatConfigValue(item))
	}
	return strings.Join(parts, "\n")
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
	case []string:
		return strings.Join(x, ", ")
	default:
		return fmt.Sprintf("%v", v)
	}
}

// parsePluginConfigScalar 把表单文本转换为字段类型对应的配置标量。
func parsePluginConfigScalar(typ, raw string) (any, error) {
	switch typ {
	case "number":
		n, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if err != nil {
			return nil, fmt.Errorf("%s", trText("需要数字"))
		}
		return n, nil
	case "boolean":
		b, err := strconv.ParseBool(strings.TrimSpace(raw))
		if err != nil {
			return nil, fmt.Errorf("%s", trText("需要布尔值"))
		}
		return b, nil
	default:
		return raw, nil
	}
}

// savePluginConfig 收集表单值并按字段类型转换为后端配置值。
func (a *chatApp) savePluginConfig() {
	st := &a.pluginConfig
	if st.saving || st.loading || st.loadFailed {
		return
	}
	if a.pluginBusy {
		st.err = trText("插件操作进行中，请稍后再保存")
		return
	}
	values := map[string]any{}
	for _, f := range st.fields {
		field := f
		if field.Multiple {
			if len(field.Options) > 0 {
				opts := st.multi[field.Key]
				arr := make([]any, 0, len(field.Options))
				for _, opt := range field.Options {
					p := opts[opt]
					if p == nil || !*p {
						continue
					}
					val, err := parsePluginConfigScalar(field.Type, opt)
					if err != nil {
						st.err = trText("配置项「") + field.Title + trText("」") + err.Error()
						return
					}
					arr = append(arr, val)
				}
				if field.Sensitive && len(arr) == 0 {
					continue // 敏感多选全空：保持已保存值不变
				}
				values[field.Key] = arr
				continue
			}
			p := st.values[field.Key]
			if p == nil {
				continue
			}
			raw := *p
			if field.Sensitive && strings.TrimSpace(raw) == "" {
				continue // 敏感值留空：保持已保存值不变
			}
			arr := make([]any, 0)
			for _, line := range strings.Split(raw, "\n") {
				item := strings.TrimSpace(line)
				if item == "" {
					continue
				}
				val, err := parsePluginConfigScalar(field.Type, item)
				if err != nil {
					st.err = trText("配置项「") + field.Title + "」" + err.Error()
					return
				}
				arr = append(arr, val)
			}
			values[field.Key] = arr
			continue
		}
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
				st.err = trText("配置项「") + field.Title + trText("」需要数字")
				return
			}
			values[field.Key] = n
			continue
		}
		values[field.Key] = raw
	}
	name := st.plugin
	gen := st.gen.value()
	saveSeq := st.saveSeq.next()
	st.saving = true
	st.err = ""
	a.beginPluginBusy() // 与插件启停/移除互斥，避免并发写配置与重载
	var err error
	runAsync(a, "ui.pluginConfigSave", func() {
		err = a.backend.SetPluginConfig(name, values)
	}, func() {
		a.endPluginBusy()
		baseMatch := a.pluginConfig.gen.current(gen) && a.pluginConfig.plugin == name && a.pluginConfig.saveSeq.current(saveSeq)
		if baseMatch {
			a.pluginConfig.saving = false
		}
		if err != nil {
			if baseMatch && a.pluginConfig.open {
				a.pluginConfig.err = trText("保存失败：") + err.Error()
			} else {
				a.showNotice(trText("插件配置保存失败：")+err.Error(), false)
			}
			return
		}
		if baseMatch && a.pluginConfig.open {
			a.pluginConfig.open = false
			a.pluginConfig.err = ""
		}
		a.showNotice(trText("已保存插件配置：")+name, true)
		a.pollSnapshotsAsync()
	})
}

// pluginConfigDialog 渲染插件配置对话框（userConfig 字段）：
// 标题栏 + 可滚动卡片式表单；开关项单独成行，多选项用胶囊按钮，
// 字段间用细分隔线区分，底部操作区固定不随内容滚动。
func (a *chatApp) pluginConfigDialog(c *ui.Context) {
	st := &a.pluginConfig
	if !st.open {
		return
	}
	t := c.Theme()
	frameDialog(c, &st.open, dialogXL, func() {
		ui.Column(c).FillWidth().Gap(sectionGap).Children(func() {
			var close func()
			if !st.saving {
				close = func() { st.open = false }
			}
			dialogHeaderIcon(c, trText("插件配置 · ")+st.plugin, lucide.Plug(), t.TextMuted, close)
			if st.loading {
				ui.Box(c).FillWidth().Padding(space24, space16).Radius(cardRadius).
					Background(t.Surface).Border(1, t.Border).Children(func() {
					components.Text(c, trText("正在读取配置…")).FontSize(fontSmall).TextColor(t.TextMuted)
				})
			} else if len(st.fields) == 0 && st.err == "" {
				ui.Box(c).FillWidth().Padding(space24, space16).Radius(cardRadius).
					Background(t.Surface).Border(1, t.Border).Children(func() {
					components.Text(c, trText("该插件没有可配置项。")).FontSize(fontSmall).TextColor(t.TextMuted)
				})
			} else if len(st.fields) > 0 {
				scrollView(c, components.ScrollViewOptions{}).FillWidth().
					MaxHeight(settingsScrollHeight(c)).Gap(space12).Children(func() {
					formDialogCard(c, trText("配置项"), trText("修改后点击保存生效；留空的敏感项会保持原值。"), func() {
						for i, f := range st.fields {
							if i > 0 {
								formDialogDivider(c)
							}
							a.pluginConfigField(c, f)
						}
					})
				})
			}
			if st.err != "" {
				components.Text(c, st.err).FontSize(fontCaption).TextColor(t.Danger).Selectable()
			}
			saveLabel := trText("保存")
			if st.saving {
				saveLabel = trText("保存中…")
			}
			dialogActions(c,
				dialogAction{label: trText("取消"), variant: components.ButtonOutline, disabled: st.saving, onClick: func() { st.open = false }},
				dialogAction{label: saveLabel, variant: components.ButtonPrimary, disabled: st.saving || a.pluginBusy || st.loadFailed,
					onClick: a.savePluginConfig},
			)
		})
	})
}

// pluginConfigField 渲染单个插件配置项：标题行（标题、必填/敏感徽标、原始 key）、
// 说明文案与对应控件。boolean 使用左侧标题说明 + 右侧开关的整行布局。
func (a *chatApp) pluginConfigField(c *ui.Context, field backend.PluginConfigField) {
	st := &a.pluginConfig
	t := c.Theme()
	if field.Type == "boolean" && !field.Multiple {
		if st.bools[field.Key] == nil {
			b := false
			st.bools[field.Key] = &b
		}
		ui.Row(c).FillWidth().Wrap().Gap(space12).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(180).Gap(space2).Children(func() {
				pluginConfigFieldTitle(c, field)
				if field.Description != "" {
					components.Text(c, field.Description).FontSize(fontCaption).TextColor(t.TextMuted).Selectable()
				}
			})
			components.Switch(c, st.bools[field.Key], field.Title,
				components.SwitchOptions{HideLabel: true, Compact: true})
		})
		return
	}
	ui.Column(c).FillWidth().Gap(space6).Children(func() {
		pluginConfigFieldTitle(c, field)
		if field.Description != "" {
			components.Text(c, field.Description).FontSize(fontCaption).TextColor(t.TextMuted).Selectable()
		}
		if field.Multiple && len(field.Options) > 0 {
			opts := st.multi[field.Key]
			if opts == nil {
				opts = map[string]*bool{}
				st.multi[field.Key] = opts
			}
			ui.Row(c).FillWidth().Wrap().Gap(space6).AlignItems(ui.Center).Children(func() {
				for _, opt := range field.Options {
					p := opts[opt]
					if p == nil {
						b := false
						p = &b
						opts[opt] = p
					}
					components.ToggleButton(c, p, opt)
				}
			})
			if field.Sensitive {
				components.Text(c, trText("不勾选任何项将保持已保存值不变")).
					FontSize(fontCaption).TextColor(t.TextMuted)
			}
			return
		}
		if st.values[field.Key] == nil {
			s := ""
			st.values[field.Key] = &s
		}
		if field.Multiple {
			placeholder := trText("每行一个值")
			if field.Sensitive {
				placeholder = trText("留空保持不变，每行一个值")
			}
			box := components.TextBox(c, st.values[field.Key], components.TextBoxOptions{Multiline: true}).
				Placeholder(placeholder).FillWidth().Height(84)
			if field.Sensitive {
				box = box.Password()
			}
			return
		}
		placeholder := ""
		switch field.Type {
		case "directory":
			placeholder = trText("目录路径")
		case "file":
			placeholder = trText("文件路径")
		default:
			if field.Sensitive {
				placeholder = trText("留空保持不变")
			} else if len(field.Options) > 0 {
				placeholder = trText("可选：") + strings.Join(field.Options, " / ")
			}
		}
		box := components.TextBox(c, st.values[field.Key], components.TextBoxOptions{}).
			Placeholder(placeholder).FillWidth()
		if field.Sensitive {
			box = box.Password()
		}
	})
}

// pluginConfigFieldTitle 渲染配置项标题行：字段名加粗，必填/敏感用徽标，
// key 与标题不同时以弱化小字补充，方便对照插件文档。
func pluginConfigFieldTitle(c *ui.Context, field backend.PluginConfigField) {
	t := c.Theme()
	ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(space6).Children(func() {
		components.Text(c, field.Title).FontSize(fontSmall).Bold().TextColor(t.Text)
		if field.Required {
			components.Badge(c, trText("必填"), components.BadgeOptions{Tone: components.BadgeWarning})
		}
		if field.Sensitive {
			components.Badge(c, trText("敏感"), components.BadgeOptions{Tone: components.BadgeNeutral})
		}
		if field.Key != field.Title {
			components.Text(c, field.Key).FontSize(fontCaption).TextColor(t.TextMuted)
		}
	})
}
