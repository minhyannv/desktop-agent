package frontend

import (
	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"

	"desktop-agent/backend"
)

// sensitiveWordPanel 渲染敏感词检测面板：开关（用户输入命中即拦截）
// + 词库说明 + 保存回执。开关即时生效，无需重启。
// dictPath 为自定义词库的真实绝对路径（由后端数据根决定，可能已迁出工作区）。
func (a *chatApp) sensitiveWordPanel(c *ui.Context, dictPath string) {
	t := c.Theme()
	settingsCard(c, func() {
		components.Text(c, "敏感词检测").FontSize(fontBody).Bold()
		ui.Row(c).FillWidth().Wrap().Gap(sectionGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, "启用").FontSize(fontSmall).TextColor(t.TextMuted).Width(110)
			components.Switch(c, &a.settings.swDraft, "启用敏感词检测",
				components.SwitchOptions{HideLabel: true, Compact: true})
		})
		settingsRow(c, "内置词库", "约 1.6 万条分类敏感词（go-swd）")
		settingsRow(c, "自定义词库", dictPath)
		components.Text(c, "一行一词（# 开头为注释），保存后自动生效；命中即拦截，不发送给模型。").
			FontSize(fontCaption).TextColor(t.TextMuted)
		settingsActionRow(c, a.settings.swStatus, a.settings.swStatusOK, func() {
			if btn := components.Button(c, "保存", components.ButtonPrimary); btn.Clicked() {
				a.saveSensitiveWord()
			}
		})
	})
}

// saveSensitiveWord 保存敏感词检测开关：先切内存（即时生效）再落盘，
// 返回写盘错误作为回执。
func (a *chatApp) saveSensitiveWord() {
	if err := a.backend.SetSensitiveWordEnabled(a.settings.swDraft); err != nil {
		setStatus(&a.settings.swStatus, &a.settings.swStatusOK, "保存失败："+err.Error(), false)
		return
	}
	setStatus(&a.settings.swStatus, &a.settings.swStatusOK, "已保存（即时生效）", true)
}

// envPanel 渲染环境信息与日志导出面板。
func (a *chatApp) envPanel(c *ui.Context, cfg backend.ConfigInfo) {
	t := c.Theme()
	settingsCard(c, func() {
		components.Text(c, "环境信息").FontSize(fontBody).Bold()
		settingsRow(c, "当前模型", cfg.ActiveModel)
		settingsRow(c, "工作区", cfg.WorkDir)
		settingsRow(c, "配置文件", cfg.ConfigPath)
		settingsRow(c, "版本", cfg.Version)
		settingsRow(c, "Go 版本", cfg.GoVersion)

		// 日志导出：打包日志文件夹（slog 落盘日志）为 zip；
		// 压缩是磁盘 IO：后台执行，进行中禁用按钮。
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			exportLabel := "导出日志"
			if a.settings.exporting {
				exportLabel = "导出中…"
			}
			if btn := components.Button(c, exportLabel, components.ButtonOutline).Disabled(a.settings.exporting); btn.Clicked() {
				a.exportLogs()
			}
			if a.settings.diagPath != "" {
				components.Text(c, "已导出："+a.settings.diagPath).FontSize(fontCaption).Selectable().
					TextColor(t.TextMuted).Grow(1).MinWidth(0)
			}
			if a.settings.diagErr != "" {
				components.Text(c, a.settings.diagErr).FontSize(fontCaption).Selectable().
					TextColor(t.Danger).Grow(1).MinWidth(0)
			}
		})
	})
}

// shortcutsPanel 渲染全局快捷键说明面板（与 view 中注册的 OnShortcut 一致）。
func (a *chatApp) shortcutsPanel(c *ui.Context) {
	settingsCard(c, func() {
		components.Text(c, "快捷键").FontSize(fontBody).Bold()
		settingsRow(c, "新建会话", "Ctrl+N")
		settingsRow(c, "打开设置", "Ctrl+,")
	})
}

// exportLogs 导出运行日志为 zip。压缩是磁盘 IO：后台执行、完成后回主线程
// 展示路径或错误原因；进行中禁用按钮防重复点击。窗口未就绪（测试路径）时同步执行。
func (a *chatApp) exportLogs() {
	if a.settings.exporting {
		return
	}
	a.settings.exporting = true
	var path string
	var err error
	runAsync(a, "ui.exportLogs", func() {
		path, err = a.backend.ExportLogs()
	}, func() {
		a.settings.exporting = false
		if err != nil {
			a.settings.diagPath = ""
			a.settings.diagErr = "导出失败：" + err.Error()
			a.showNotice("导出日志失败："+err.Error(), false)
			return
		}
		a.settings.diagPath = path
		a.settings.diagErr = ""
	})
}
