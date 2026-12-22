package frontend

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"

	"desktop-agent/backend"
)

// assistantPanel 渲染「助手」分组：时区设置与脚本 hooks。
func (a *chatApp) assistantPanel(c *ui.Context, cfg backend.ConfigInfo) {
	t := c.Theme()

	settingsCard(c, func() {
		components.Text(c, "时区").FontSize(fontBody).Bold()
		components.Text(c, "get_current_time 使用的时区，保存后立即生效。").
			FontSize(fontCaption).TextColor(t.TextMuted)
		ui.Row(c).FillWidth().Wrap().Gap(sectionGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, "时区").FontSize(fontSmall).TextColor(t.TextMuted).Width(110)
			components.NativeSelect(c, &a.settings.timezoneDraft, a.timezoneSelectOptions(cfg)).
				Trigger.Label("时区")
		})
		settingsActionRow(c, a.settings.tzStatus, a.settings.tzStatusOK, func() {
			if btn := components.Button(c, "保存", components.ButtonPrimary); btn.Clicked() {
				a.saveTimezone()
			}
		})
	})
	a.uiPreferencesPanel(c, cfg)
	a.hooksPanel(c)
}

// timezoneSelectOptions 构造时区下拉选项：首项为跟随系统，其余来自后端常用列表；
// 当前配置若不在常用列表（手工写入的合法 IANA 名称）也保留在选项中。
func (a *chatApp) timezoneSelectOptions(cfg backend.ConfigInfo) []components.NativeSelectOption[string] {
	opts := []components.NativeSelectOption[string]{
		{Value: "", Label: "跟随系统本地时区"},
	}
	seen := map[string]bool{"": true}
	for _, tz := range cfg.TimezoneOptions {
		if seen[tz] {
			continue
		}
		seen[tz] = true
		opts = append(opts, components.NativeSelectOption[string]{Value: tz, Label: tz})
	}
	if cur := a.settings.timezoneDraft; !seen[cur] {
		opts = append(opts, components.NativeSelectOption[string]{Value: cur, Label: cur})
	}
	return opts
}

// saveTimezone 校验并保存时区配置，回读比对给出成功/失败回执。
func (a *chatApp) saveTimezone() {
	a.settings.cfg = nil // 保存必然改配置：快照缓存失效
	tz := strings.TrimSpace(a.settings.timezoneDraft)
	if err := a.backend.SetTimezone(tz); err != nil {
		setStatus(&a.settings.tzStatus, &a.settings.tzStatusOK, "保存失败："+err.Error(), false)
		return
	}
	if after := a.backend.Config().Timezone; after != tz {
		setStatus(&a.settings.tzStatus, &a.settings.tzStatusOK, "保存未生效：请检查配置文件是否可写", false)
		return
	}
	setStatus(&a.settings.tzStatus, &a.settings.tzStatusOK, "已保存时区（下一次时间查询生效）", true)
	a.refreshCfgPanel("timezone")
}
