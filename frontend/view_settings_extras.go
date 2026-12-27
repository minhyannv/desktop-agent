package frontend

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"

	"desktop-agent/backend"
)

// applyThemeSource 把配置中的主题偏好应用到 MyGo 全局主题源。
func applyThemeSource(theme string) {
	switch strings.ToLower(strings.TrimSpace(theme)) {
	case "light":
		mygo.Theme.SetSource(mygo.ThemeLight)
	case "dark":
		mygo.Theme.SetSource(mygo.ThemeDark)
	default:
		mygo.Theme.SetSource(mygo.ThemeSystem)
	}
}

// uiPreferencesPanel 渲染外观与语言设置（「界面与偏好」分组）：主题与语言选择立即生效并后台落盘，无需再点保存。
func (a *chatApp) uiPreferencesPanel(c *ui.Context) {
	t := c.Theme()
	// 选项标签必须是渲染期求值，不能在包初始化时冻结语言。
	themeOptions := []components.NativeSelectOption[string]{
		{Value: "system", Label: trText("跟随系统")},
		{Value: "light", Label: trText("浅色")},
		{Value: "dark", Label: trText("深色")},
	}
	languageOptions := []components.NativeSelectOption[string]{
		{Value: "zh", Label: trText("简体中文")},
		{Value: "en", Label: "English"},
	}
	settingsCard(c, func() {
		components.Text(c, trText("外观")).FontSize(fontBody).Bold()
		ui.Row(c).FillWidth().Wrap().Gap(sectionGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, trText("主题")).FontSize(fontSmall).TextColor(t.TextMuted).Width(110)
			sel := components.NativeSelect(c, &a.settings.themeDraft, themeOptions)
			sel.Trigger.Label(trText("主题")).Disabled(a.settings.instantSaving["theme"])
			if sel.Changed() {
				a.applyThemeChange()
			}
		})
		components.Text(c, trText("主题选择后立即预览并自动保存。")).FontSize(fontCaption).TextColor(t.TextMuted)
		ui.Row(c).FillWidth().Wrap().Gap(sectionGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, trText("语言")).FontSize(fontSmall).TextColor(t.TextMuted).Width(110)
			langSel := components.NativeSelect(c, &a.settings.languageDraft, languageOptions)
			langSel.Trigger.Label(trText("语言")).Disabled(a.settings.instantSaving["language"])
			if langSel.Changed() {
				a.applyLanguageChange()
			}
		})
		components.Text(c, trText("语言选择后立即切换整个界面并自动保存，无需重启。")).FontSize(fontCaption).TextColor(t.TextMuted)
		statusLine(c, a.settings.uiStatus, a.settings.uiStatusOK, false)
	})
}

// applyLanguageChange 在语言下拉 Changed 事件中立即切换界面语言并异步落盘（失败回滚预览与草稿）。
func (a *chatApp) applyLanguageChange() {
	lang := normalizeLang(a.settings.languageDraft)
	a.settings.languageDraft = lang
	prev := normalizeLang(a.settings.baseline.language)
	prevLang := currentUILang()
	setUILang(lang)
	a.saveInstantPref("language", func() error { return a.backend.SetLanguage(lang) }, func() {
		a.settings.languageDraft = prev
		setUILang(prevLang)
	}, &a.settings.uiStatus, &a.settings.uiStatusOK, trText("已切换语言并保存"), func() {
		a.settings.baseline.language = lang
		if a.settings.cfg != nil {
			a.settings.cfg.Language = lang
		}
		a.notice.notice = "" // 清掉旧语言留下的提示条，避免中英混排
	})
}

// applyThemeChange 在主题下拉 Changed 事件中立即预览并异步落盘主题（失败回滚上次预览与草稿）。
func (a *chatApp) applyThemeChange() {
	theme := a.settings.themeDraft
	if theme == "" {
		theme = "system"
	}
	prev := a.settings.baseline.theme
	if a.win != nil { // 测试路径无原生窗口/主循环，跳过跨线程主题应用
		applyThemeSource(theme)
	}
	a.saveInstantPref("theme", func() error { return a.backend.SetTheme(theme) }, func() {
		a.settings.themeDraft = prev
		if a.win != nil {
			applyThemeSource(prev)
		}
	}, &a.settings.uiStatus, &a.settings.uiStatusOK, trText("已应用主题并保存"), func() {
		a.settings.baseline.theme = theme
		if a.settings.cfg != nil {
			a.settings.cfg.Theme = theme
		}
	})
}

func (a *chatApp) usagePanel(c *ui.Context) {
	t := c.Theme()
	u := a.snapshots.usage
	settingsCard(c, func() {
		components.Text(c, a.tr("用量统计")).FontSize(fontBody).Bold()
		row := func(label string, b backend.UsageBucket) {
			settingsRow(c, label, fmt.Sprintf(trText("%d 次调用 · 输入 %d / 输出 %d / 缓存 %d tokens"),
				b.Calls, b.PromptTokens, b.CompletionTokens, b.CachedTokens))
		}
		row(trText("本会话"), u.Session)
		row(trText("今日"), u.Today)
		row(trText("累计"), u.Total)
		modelSet := map[string]bool{}
		for name := range u.Models {
			modelSet[name] = true
		}
		for name := range u.ModelTotal {
			modelSet[name] = true
		}
		for name := range u.SessionModels {
			modelSet[name] = true
		}
		if len(modelSet) > 0 {
			names := make([]string, 0, len(modelSet))
			for name := range modelSet {
				names = append(names, name)
			}
			sortStrings(names)
			components.Text(c, trText("按模型")).FontSize(fontSmall).Bold().Margin(space6, 0, 0, 0)
			for _, name := range names {
				today := u.Models[name]
				total := u.ModelTotal[name]
				sess := u.SessionModels[name]
				settingsRow(c, name, fmt.Sprintf(trText("今日 %d tokens · 本会话 %d · 累计 %d"),
					today.PromptTokens+today.CompletionTokens,
					sess.PromptTokens+sess.CompletionTokens,
					total.PromptTokens+total.CompletionTokens))
			}
		}
		if len(u.History) > 0 {
			components.Text(c, trText("历史趋势（最近 7 天）")).FontSize(fontSmall).Bold().Margin(space6, 0, 0, 0)
			limit := len(u.History)
			if limit > 7 {
				limit = 7
			}
			for _, day := range u.History[:limit] {
				settingsRow(c, day.Date, fmt.Sprintf(trText("%d 次 · %d tokens"),
					day.Calls, day.PromptTokens+day.CompletionTokens))
			}
		}
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			exportLabel := trText("导出用量")
			if a.settings.usageExporting {
				exportLabel = trText("导出中…")
			}
			if btn := components.Button(c, exportLabel, components.ButtonOutline).Disabled(a.settings.usageExporting); btn.Clicked() {
				a.exportUsage()
			}
		})
		if a.settings.usageExportPath != "" {
			components.Text(c, trText("已导出：")+a.settings.usageExportPath).FontSize(fontCaption).TextColor(t.TextMuted).Selectable()
		}
		if a.settings.usageExportErr != "" {
			components.Text(c, a.settings.usageExportErr).FontSize(fontCaption).TextColor(t.Danger).Selectable()
		}
		components.Text(c, trText("仅统计成功响应。")).
			FontSize(fontCaption).TextColor(t.TextMuted)
	})
}

// exportUsage 调起保存对话框导出用量统计 JSON。
func (a *chatApp) exportUsage() {
	if a.settings.usageExporting {
		return
	}
	a.settings.usageExporting = true
	chooseSavePathAsync(a, "ui.exportUsage", mygo.SaveDialogOptions{
		Title:       trText("导出用量统计"),
		DefaultPath: "desktop-agent-usage.json",
		ButtonLabel: trText("导出"),
		Filters:     []mygo.FileFilter{{Name: "JSON", Extensions: []string{"json"}}},
	}, func(path string, err error) {
		if err != nil {
			a.settings.usageExporting = false
			a.settings.usageExportErr = trText("打开保存对话框失败：") + err.Error()
			return
		}
		if path == "" {
			a.settings.usageExporting = false
			return
		}
		var exportErr error
		runAsync(a, "ui.exportUsage", func() {
			exportErr = a.backend.ExportUsage(path)
		}, func() {
			a.settings.usageExporting = false
			if exportErr != nil {
				a.settings.usageExportErr = trText("导出失败：") + exportErr.Error()
				a.settings.usageExportPath = ""
				return
			}
			a.settings.usageExportErr = ""
			a.settings.usageExportPath = path
		})
	})
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// updatePanel 渲染应用更新检查与下载。
func (a *chatApp) updatePanel(c *ui.Context) {
	t := c.Theme()
	settingsCard(c, func() {
		components.Text(c, a.tr("检查更新")).FontSize(fontBody).Bold()
		settingsField(c, a.tr("更新源"), &a.settings.updateSourceDraft,
			trText("GitHub Release API 或返回 {version,url,notes,sha256} 的 JSON 地址"), false, "")
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			if btn := components.Button(c, a.tr("保存更新源"), components.ButtonOutline); btn.Clicked() {
				url := strings.TrimSpace(a.settings.updateSourceDraft)
				if err := a.backend.SetUpdateSource(url); err != nil {
					setStatus(&a.settings.updateStatus, &a.settings.updateStatusOK, trText("保存失败：")+err.Error(), false)
				} else {
					a.settings.cfg = nil
					a.setSettingsBaseline("updateSource")
					setStatus(&a.settings.updateStatus, &a.settings.updateStatusOK, trText("已保存更新源"), true)
				}
			}
			label := a.tr("检查更新")
			if a.settings.updateChecking {
				label = a.tr("检查中…")
			}
			if btn := components.Button(c, label, components.ButtonPrimary).Disabled(a.settings.updateChecking); btn.Clicked() {
				a.settings.updateChecking = true
				a.settings.updateStatus = ""
				var info backend.UpdateInfo
				var checkErr error
				runAsync(a, "ui.checkUpdate", func() {
					info, checkErr = a.backend.CheckUpdate()
				}, func() {
					a.settings.updateChecking = false
					a.settings.updateInfo = &info
					if checkErr != nil {
						a.settings.updateStatus, a.settings.updateStatusOK = trText("检查失败：")+checkErr.Error(), false
					} else {
						a.settings.updateStatus, a.settings.updateStatusOK = trText("已检查更新"), true
					}
				})
			}
			statusLine(c, a.settings.updateStatus, a.settings.updateStatusOK, false)
		})
		if info := a.settings.updateInfo; info != nil {
			if info.HasUpdate {
				settingsRow(c, trText("最新版本"), info.Latest+trText("（当前 ")+info.Current+trText("）"))
				if info.Notes != "" {
					components.Text(c, info.Notes).FontSize(fontCaption).TextColor(t.TextMuted).Selectable()
				}
				if info.URL != "" {
					// 更新源未给 SHA256 时明确警示：下载后无法校验完整性。
					if info.SHA256 == "" {
						components.Text(c, a.tr("该更新源未提供 SHA256，下载的更新包无法校验完整性，请确认来源可信后再使用。")).
							FontSize(fontCaption).TextColor(t.Danger)
					}
					if btn := components.Button(c, a.tr("下载更新包"), components.ButtonOutline).Disabled(a.settings.updateDownloading); btn.Clicked() {
						a.downloadUpdate(info)
					}
				}
			} else {
				settingsRow(c, trText("状态"), trText("当前已是最新版本（")+info.Current+trText("）"))
			}
		}
	})
}

// downloadUpdate 选择保存路径并下载更新包（带可选 SHA256 校验）。
func (a *chatApp) downloadUpdate(info *backend.UpdateInfo) {
	chooseSavePathAsync(a, "ui.updateDownload", mygo.SaveDialogOptions{
		Title:       trText("保存更新包"),
		DefaultPath: "desktop-agent-update-" + info.Latest,
		ButtonLabel: trText("下载"),
	}, func(path string, err error) {
		if err != nil {
			a.showNotice(trText("打开保存对话框失败：")+err.Error(), false)
			return
		}
		if path == "" {
			return
		}
		a.settings.updateDownloading = true
		var downloadErr error
		runAsync(a, "ui.updateDownload", func() {
			downloadErr = a.backend.DownloadUpdate(info.URL, path, info.SHA256)
		}, func() {
			a.settings.updateDownloading = false
			if downloadErr != nil {
				a.showNotice(trText("下载失败：")+downloadErr.Error(), false)
				return
			}
			if info.SHA256 == "" {
				a.showNotice(trText("更新包已下载，但更新源未提供 SHA256，未校验完整性：")+path, false)
				return
			}
			a.showNotice(trText("更新包已下载（已校验 SHA256）：")+path, true)
		})
	})
}

// backupPanel 渲染配置与数据备份（导出 / 导入）。
func (a *chatApp) backupPanel(c *ui.Context) {
	t := c.Theme()
	settingsCard(c, func() {
		components.Text(c, a.tr("配置与数据备份")).FontSize(fontBody).Bold()
		components.Text(c, trText("备份包含配置（自动剔除 API Key、SMTP 密码与联网搜索 Key）、技能、自定义指令、记忆与定时任务。")).
			FontSize(fontCaption).TextColor(t.TextMuted)
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			if btn := components.Button(c, a.tr("导出备份"), components.ButtonOutline).Disabled(a.settings.backupBusy); btn.Clicked() {
				a.exportBackup()
			}
			if btn := components.Button(c, a.tr("导入备份"), components.ButtonOutline).Disabled(a.settings.backupBusy); btn.Clicked() {
				a.importBackup()
			}
			statusLine(c, a.settings.backupStatus, a.settings.backupStatusOK, false)
		})
	})
}

func (a *chatApp) exportBackup() {
	chooseSavePathAsync(a, "ui.exportBackup", mygo.SaveDialogOptions{
		Title:       trText("导出备份"),
		DefaultPath: "desktop-agent-backup.zip",
		ButtonLabel: trText("导出"),
		Filters:     []mygo.FileFilter{{Name: trText("ZIP 压缩包"), Extensions: []string{"zip"}}},
	}, func(path string, err error) {
		if err != nil {
			setStatus(&a.settings.backupStatus, &a.settings.backupStatusOK, trText("打开保存对话框失败：")+err.Error(), false)
			return
		}
		if path == "" {
			return
		}
		a.settings.backupBusy = true
		var exportErr error
		runAsync(a, "ui.exportBackup", func() {
			exportErr = a.backend.ExportBackup(path)
		}, func() {
			a.settings.backupBusy = false
			if exportErr != nil {
				setStatus(&a.settings.backupStatus, &a.settings.backupStatusOK, trText("导出失败：")+exportErr.Error(), false)
				return
			}
			setStatus(&a.settings.backupStatus, &a.settings.backupStatusOK, trText("已导出备份：")+path, true)
		})
	})
}

// afterBackupImported 在导入成功后重建配置草稿、同步主题/模型并展示回执。
// 全量重建草稿必须在写回执之前完成，否则 initCfgDraft 会清掉刚写入的备份状态。
func (a *chatApp) afterBackupImported() {
	a.settings.loaded = false
	a.syncConfigNow()
	cfg := a.backend.Config()
	a.initCfgDraft(cfg)
	if a.win != nil { // 测试路径无原生窗口，跳过跨线程主题应用
		applyThemeSource(cfg.Theme)
	}
	setStatus(&a.settings.backupStatus, &a.settings.backupStatusOK, trText("备份已导入"), true)
}

func (a *chatApp) importBackup() {
	chooseOpenPathAsync(a, "ui.importBackup", mygo.OpenDialogOptions{
		Title:   trText("导入备份"),
		Filters: []mygo.FileFilter{{Name: trText("ZIP 压缩包"), Extensions: []string{"zip"}}},
	}, func(path string, err error) {
		if err != nil || path == "" {
			return
		}
		a.confirmImportBackup(path)
	})
}

// confirmImportBackup 对选中的备份文件先二次确认，确认后才执行导入（独立成函数便于测试）。
// 导入会用备份覆盖当前数据，二次确认与删会话/删插件等破坏性操作一致；
// 取消、Esc 或点遮罩都不执行导入。
func (a *chatApp) confirmImportBackup(path string) {
	a.askConfirm(trText("导入备份"),
		trText("导入将用备份覆盖当前的配置、记忆、人格设定、自定义指令、同名技能与全部定时任务，且无法撤销。确定继续？"),
		trText("覆盖并导入"), func() {
			a.runImportBackup(path)
		})
}

// runImportBackup 用户确认后执行实际导入（后台线程执行，完成后回主线程展示回执）。
func (a *chatApp) runImportBackup(path string) {
	a.settings.backupBusy = true
	var summary *backend.BackupImportSummary
	var importErr error
	runAsync(a, "ui.importBackup", func() {
		summary, importErr = a.backend.ImportBackup(path)
	}, func() {
		a.settings.backupBusy = false
		if importErr != nil {
			setStatus(&a.settings.backupStatus, &a.settings.backupStatusOK, trText("导入失败：")+importErr.Error(), false)
			return
		}
		a.afterBackupImported()
		if summary != nil && len(summary.Warnings) > 0 {
			setStatus(&a.settings.backupStatus, &a.settings.backupStatusOK,
				trText("备份已导入，但部分项目未成功：")+strings.Join(summary.Warnings, trText("；")), false)
		}
		if summary != nil && len(summary.PendingPlugins) > 0 {
			a.askConfirmImportPlugins(summary.PendingPlugins)
		}
	})
}

// askConfirmImportPlugins 对备份建议恢复的插件逐项展示名称与其外部命令说明并请求用户确认：
// 未经明确确认绝不把插件置为启用；确认后逐个走完整启用流程（SetPluginEnabled）。
func (a *chatApp) askConfirmImportPlugins(names []string) {
	if len(names) == 0 {
		return
	}
	lines := make([]string, 0, len(names))
	for _, n := range names {
		lines = append(lines, "- "+n)
	}
	body := trText("以下插件在备份中处于启用状态，本机已安装但当前未启用。\n\n恢复启用后其脚本 Hooks、MCP 服务器与指令将接入当前环境，是否逐个启用？\n\n") + strings.Join(lines, "\n")
	a.askConfirm(trText("启用备份中的插件"), body, trText("启用这些插件"), func() {
		a.enableImportedPluginsSequentially(append([]string(nil), names...), 0)
	})
}

// enableImportedPluginsSequentially 串行链式启用待确认插件（每次 SetPluginEnabled 自带插件 busy 单飞，串行调用避免互相拒绝）。
func (a *chatApp) enableImportedPluginsSequentially(names []string, idx int) {
	if idx >= len(names) {
		a.pollSnapshotsAsync()
		return
	}
	name := names[idx]
	_ = a.setPluginEnabledCallback(name, true, false, func() {
		a.enableImportedPluginsSequentially(names, idx+1)
	})
}
