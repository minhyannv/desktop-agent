package frontend

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"

	"desktop-agent/backend"
)

// assistantPanel 渲染「助手」分组：全局用户指令、时区与当前工作区项目指令状态。
func (a *chatApp) assistantPanel(c *ui.Context, cfg backend.ConfigInfo) {
	t := c.Theme()

	settingsCard(c, func() {
		components.Text(c, "全局指令").FontSize(fontBody).Bold()
		components.Text(c, "保存在 "+cfg.UserInstructionsPath+"，对所有工作区生效；保存后下一回合生效，单个文件上限 8KB（超限明确报错，不会截断）。").
			FontSize(fontCaption).TextColor(t.TextMuted).Selectable()
		components.TextBox(c, &a.settings.userInstructionsDraft, components.TextBoxOptions{Multiline: true}).
			Placeholder("例如：默认用中文回答；改动后先运行测试；不要自动提交。\n支持 Markdown，留空表示不启用全局指令。").
			FillWidth().Height(150)
		countColor := t.TextMuted
		if len(a.settings.userInstructionsDraft) > backend.MaxInstructionBytes {
			countColor = t.Danger
		}
		components.Text(c, fmt.Sprintf("已输入 %d 字符 / %d 字节（上限 %d 字节）",
			utf8.RuneCountInString(a.settings.userInstructionsDraft),
			len(a.settings.userInstructionsDraft), backend.MaxInstructionBytes)).
			FontSize(fontCaption).TextColor(countColor)
		if cfg.UserInstructionsError != "" {
			components.Text(c, "当前文件读取提示："+cfg.UserInstructionsError).
				FontSize(fontCaption).TextColor(t.Danger).Selectable()
		}
		settingsActionRow(c, a.settings.instrStatus, a.settings.instrStatusOK, func() {
			if btn := components.Button(c, "保存全局指令", components.ButtonPrimary); btn.Clicked() {
				a.saveUserInstructions()
			}
		})
	})

	settingsCard(c, func() {
		components.Text(c, "时区").FontSize(fontBody).Bold()
		components.Text(c, "get_current_time 工具使用的时区；默认跟随系统本地时区，保存后下一次时间查询立即生效。").
			FontSize(fontCaption).TextColor(t.TextMuted)
		ui.Row(c).FillWidth().Wrap().Gap(sectionGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, "时区").FontSize(fontSmall).TextColor(t.TextMuted).Width(110)
			components.NativeSelect(c, &a.settings.timezoneDraft, a.timezoneSelectOptions(cfg)).
				Trigger.Label("时区")
		})
		settingsActionRow(c, a.settings.tzStatus, a.settings.tzStatusOK, func() {
			if btn := components.Button(c, "保存时区", components.ButtonPrimary); btn.Clicked() {
				a.saveTimezone()
			}
		})
	})

	settingsCard(c, func() {
		components.Text(c, "项目指令（AGENTS.md）").FontSize(fontBody).Bold()
		components.Text(c, "自动只读读取当前工作区根目录的 AGENTS.md，切换工作区后刷新；外部修改在下一回合按 mtime + size 检查生效。按工作区安全路径解析并拒绝符号链接逃逸，上限 8KB；子代理同样生效。").
			FontSize(fontCaption).TextColor(t.TextMuted)
		workDir := cfg.WorkDir
		if workDir == "" {
			workDir = "未选择工作区"
		}
		settingsRow(c, "当前工作区", workDir)
		projectPath := cfg.ProjectInstructions.Path
		if projectPath == "" {
			projectPath = "未选择工作区"
		}
		settingsRow(c, "指令文件", projectPath)
		settingsRow(c, "状态", projectInstructionsStatus(cfg.ProjectInstructions))
		if cfg.ProjectInstructions.Error != "" {
			statusLine(c, cfg.ProjectInstructions.Error, false, false)
		}
	})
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

// projectInstructionsStatus 返回项目指令状态的人类可读文案。
func projectInstructionsStatus(info backend.ProjectInstructionsInfo) string {
	if info.Error != "" {
		return "读取失败，未注入系统提示"
	}
	if info.Exists {
		return fmt.Sprintf("已找到（%d 字符 / %d 字节）", info.Chars, info.SizeBytes)
	}
	return "未找到（不存在时忽略）"
}

// saveUserInstructions 校验长度并保存全局指令，回读比对给出成功/失败回执。
func (a *chatApp) saveUserInstructions() {
	a.settings.cfg = nil // 保存必然改配置：快照缓存失效
	content := a.settings.userInstructionsDraft
	if len(content) > backend.MaxInstructionBytes {
		setStatus(&a.settings.instrStatus, &a.settings.instrStatusOK,
			fmt.Sprintf("保存失败：内容超过 %d 字节上限（当前 %d 字节）",
				backend.MaxInstructionBytes, len(content)), false)
		return
	}
	if err := a.backend.SetUserInstructions(content); err != nil {
		setStatus(&a.settings.instrStatus, &a.settings.instrStatusOK, "保存失败："+err.Error(), false)
		return
	}
	after := a.backend.Config()
	if after.UserInstructionsError != "" {
		setStatus(&a.settings.instrStatus, &a.settings.instrStatusOK, "保存失败："+after.UserInstructionsError, false)
		return
	}
	if after.UserInstructions != content {
		setStatus(&a.settings.instrStatus, &a.settings.instrStatusOK, "保存未生效：请检查指令文件是否可写", false)
		return
	}
	setStatus(&a.settings.instrStatus, &a.settings.instrStatusOK, "已保存全局指令（下一回合生效）", true)
	a.refreshCfgPanel("userInstructions")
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
