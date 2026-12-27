package frontend

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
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
		components.Text(c, trText("敏感词检测")).FontSize(fontBody).Bold()
		ui.Row(c).FillWidth().Wrap().Gap(sectionGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, trText("启用")).FontSize(fontSmall).TextColor(t.TextMuted).Width(110)
			appSwitch(c, &a.settings.swDraft, trText("启用敏感词检测"), a.settings.instantSaving["sensitiveWord"], func(bool) {
				a.saveSensitiveWord()
			})
		})
		settingsRow(c, trText("内置词库"), trText("约 1.6 万条分类敏感词（go-swd）"))
		settingsRow(c, trText("自定义词库"), dictPath)
		components.Text(c, trText("一行一词（# 开头为注释），自动热加载；命中即拦截，不发送给模型。开关即时生效。")).
			FontSize(fontCaption).TextColor(t.TextMuted)
		statusLine(c, a.settings.swStatus, a.settings.swStatusOK, false)
	})
}

// saveSensitiveWord 保存敏感词检测开关：先切内存（即时生效）再落盘，
// 返回写盘错误作为回执。
func (a *chatApp) saveSensitiveWord() {
	next := a.settings.swDraft
	prev := !next
	a.saveInstantPref("sensitiveWord", func() error { return a.backend.SetSensitiveWordEnabled(next) }, func() {
		a.settings.swDraft = prev
	}, &a.settings.swStatus, &a.settings.swStatusOK, trText("已自动保存（即时生效）"), func() {
		a.settings.baseline.sensitiveWord = next
		if a.settings.cfg != nil {
			a.settings.cfg.SensitiveWordEnabled = next
		}
	})
}

// memoryPanel 渲染跨会话记忆总开关面板。
func (a *chatApp) memoryPanel(c *ui.Context) {
	t := c.Theme()
	settingsCard(c, func() {
		components.Text(c, trText("跨会话记忆")).FontSize(fontBody).Bold()
		ui.Row(c).FillWidth().Wrap().Gap(sectionGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, trText("启用")).FontSize(fontSmall).TextColor(t.TextMuted).Width(110)
			appSwitch(c, &a.settings.memEnabledDraft, trText("启用跨会话记忆"), a.settings.instantSaving["memory"], func(bool) {
				a.saveMemoryEnabled()
			})
		})
		components.Text(c, trText("开关即时生效：关闭后模型不再自动注入、搜索或读写记忆，已有记忆保留；重新启用即恢复。")).
			FontSize(fontCaption).TextColor(t.TextMuted)
		statusLine(c, a.settings.memStatus, a.settings.memStatusOK, false)
	})
}

// saveMemoryEnabled 保存记忆功能总开关：后端先切内存（即时生效）并刷新提示上下文，再落盘。
func (a *chatApp) saveMemoryEnabled() {
	draft := a.settings.memEnabledDraft
	prev := !draft
	a.saveInstantPref("memory", func() error { return a.backend.SetMemoryEnabled(draft) }, func() {
		a.settings.memEnabledDraft = prev
	}, &a.settings.memStatus, &a.settings.memStatusOK, trText("已保存（即时生效）"), func() {
		a.settings.baseline.memory = draft
		if a.settings.cfg != nil {
			a.settings.cfg.MemoryEnabled = draft
		}
	})
}

// envPanel 渲染环境信息与日志导出面板。
func (a *chatApp) envPanel(c *ui.Context, cfg backend.ConfigInfo) {
	t := c.Theme()
	settingsCard(c, func() {
		components.Text(c, trText("环境信息")).FontSize(fontBody).Bold()
		settingsRow(c, trText("当前模型"), cfg.ActiveModel)
		settingsRow(c, trText("工作区"), cfg.WorkDir)
		settingsRow(c, trText("配置文件"), cfg.ConfigPath)
		settingsRow(c, trText("版本"), cfg.Version)
		settingsRow(c, trText("Go 版本"), cfg.GoVersion)

		// 日志导出：打包日志文件夹（slog 落盘日志）为 zip；
		// 压缩是磁盘 IO：后台执行，进行中禁用按钮。
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			exportLabel := trText("导出日志")
			if a.settings.exporting {
				exportLabel = trText("导出中…")
			}
			if btn := components.Button(c, exportLabel, components.ButtonOutline).Disabled(a.settings.exporting); btn.Clicked() {
				a.exportLogs()
			}
			if a.settings.diagPath != "" {
				components.Text(c, trText("已导出：")+a.settings.diagPath).FontSize(fontCaption).Selectable().
					TextColor(t.TextMuted).Grow(1).MinWidth(0)
			}
			if a.settings.diagErr != "" {
				components.Text(c, a.settings.diagErr).FontSize(fontCaption).Selectable().
					TextColor(t.Danger).Grow(1).MinWidth(0)
			}
		})
	})
}

// shortcutsPanel 渲染全局快捷键说明面板（与 view 中注册的 OnShortcut 及
// 桌面集成注册的快速提问全局热键一致）。
func (a *chatApp) shortcutsPanel(c *ui.Context) {
	settingsCard(c, func() {
		components.Text(c, trText("快捷键")).FontSize(fontBody).Bold()
		settingsRow(c, trText("新建对话"), acceleratorLabel("CmdOrCtrl+N"))
		settingsRow(c, trText("打开设置"), acceleratorLabel("CmdOrCtrl+,"))
		if a.desktop.shortcut != "" {
			settingsRow(c, trText("快速提问（全局）"), acceleratorLabel(a.desktop.shortcut))
		}
	})
}

// acceleratorLabel 把 Electron 风格加速键转为当前平台可读文案
// （macOS 显示 Cmd，其余平台显示 Ctrl）。
func acceleratorLabel(acc string) string {
	repl := "Ctrl"
	if runtime.GOOS == "darwin" {
		repl = "Cmd"
	}
	return strings.ReplaceAll(acc, "CmdOrCtrl", repl)
}

// exportLogs 调起系统保存对话框选择日志导出位置，确认后压缩落盘。
// 对话框阻塞放后台执行；默认路径在主线程先取值再传入，避免跨线程读状态。
func (a *chatApp) exportLogs() {
	if a.settings.exporting {
		return
	}
	a.settings.exporting = true
	chooseSavePathAsync(a, "ui.exportLogs", mygo.SaveDialogOptions{
		Title:       trText("导出日志"),
		DefaultPath: logsExportDefaultPath(),
		ButtonLabel: trText("导出"),
		Filters:     []mygo.FileFilter{{Name: trText("ZIP 压缩包"), Extensions: []string{"zip"}}},
	}, func(path string, err error) {
		a.settings.exporting = false
		if err != nil {
			a.settings.diagPath = ""
			a.settings.diagErr = trText("打开保存对话框失败：") + err.Error()
			a.showNotice(trText("打开保存对话框失败：")+err.Error(), false)
			return
		}
		if path == "" {
			return // 用户取消
		}
		a.writeLogsExport(path)
	})
}

// writeLogsExport 把日志压缩包写到用户选定路径并展示结果（对话框确认后的落盘步骤）。
// 压缩是磁盘 IO：后台执行、完成后回主线程展示路径或错误原因；导出中禁用按钮。
func (a *chatApp) writeLogsExport(path string) {
	if a.settings.exporting {
		return
	}
	a.settings.exporting = true
	var err error
	runAsync(a, "ui.exportLogs", func() {
		err = a.backend.ExportLogs(path)
	}, func() {
		a.settings.exporting = false
		if err != nil {
			a.settings.diagPath = ""
			a.settings.diagErr = trText("导出失败：") + err.Error()
			a.showNotice(trText("导出日志失败：")+err.Error(), false)
			return
		}
		a.settings.diagPath = path
		a.settings.diagErr = ""
	})
}

// logsExportDefaultPath 返回日志导出的默认保存路径：
// 用户主目录下的 logs-<时间戳>.zip，取主目录失败时退化为裸文件名。
func logsExportDefaultPath() string {
	name := fmt.Sprintf("logs-%s.zip", time.Now().Format("20060102-150405"))
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, name)
	}
	return name
}
