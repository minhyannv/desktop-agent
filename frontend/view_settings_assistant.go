package frontend

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"

	"desktop-agent/backend"
)

// timezonePanel 渲染时区设置（「工具与服务」分组，供 get_current_time 使用）：
// 选择即后台落盘即时生效，失败回滚上次值。
func (a *chatApp) timezonePanel(c *ui.Context, cfg backend.ConfigInfo) {
	t := c.Theme()
	settingsCard(c, func() {
		components.Text(c, trText("时区")).FontSize(fontBody).Bold()
		components.Text(c, trText("get_current_time 使用的时区，选择后立即保存生效。")).
			FontSize(fontCaption).TextColor(t.TextMuted)
		ui.Row(c).FillWidth().Wrap().Gap(sectionGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, trText("时区")).FontSize(fontSmall).TextColor(t.TextMuted).Width(110)
			sel := components.NativeSelect(c, &a.settings.timezoneDraft, a.timezoneSelectOptions(cfg))
			sel.Trigger.Label(trText("时区")).Disabled(a.settings.instantSaving["timezone"])
			if sel.Changed() {
				a.saveTimezone()
			}
		})
		statusLine(c, a.settings.tzStatus, a.settings.tzStatusOK, false)
	})
}

// timezoneSelectOptions 构造时区下拉选项：首项为跟随系统，其余来自后端常用列表；
// 当前配置若不在常用列表（手工写入的合法 IANA 名称）也保留在选项中。
func (a *chatApp) timezoneSelectOptions(cfg backend.ConfigInfo) []components.NativeSelectOption[string] {
	opts := []components.NativeSelectOption[string]{
		{Value: "", Label: trText("跟随系统本地时区")},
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

// saveTimezone 后台保存时区配置：成功更新基线与缓存，失败把下拉回拨到上次已保存值。
func (a *chatApp) saveTimezone() {
	tz := strings.TrimSpace(a.settings.timezoneDraft)
	prev := a.settings.baseline.timezone
	a.saveInstantPref("timezone", func() error { return a.backend.SetTimezone(tz) }, func() {
		a.settings.timezoneDraft = prev
	}, &a.settings.tzStatus, &a.settings.tzStatusOK, trText("已保存时区（下一次时间查询生效）"), func() {
		a.settings.baseline.timezone = tz
		if a.settings.cfg != nil {
			a.settings.cfg.Timezone = tz
		}
	})
}
