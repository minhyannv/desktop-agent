package frontend

import (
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
		components.Text(c, trText("检查更新")).FontSize(fontBody).Bold()
		components.Text(c, trText("更新来自 GitHub Releases（minhyannv/desktop-agent）")).
			FontSize(fontCaption).TextColor(t.TextMuted).Selectable()
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			label := trText("检查更新")
			if a.settings.updateChecking {
				label = trText("检查中…")
			}
			if btn := components.Button(c, label, components.ButtonPrimary).Disabled(a.settings.updateChecking); btn.Clicked() {
				a.settings.updateChecking = true
				a.settings.updateStatus = ""
				a.settings.updateInfo = nil
				var info backend.UpdateInfo
				var checkErr error
				runAsync(a, "ui.checkUpdate", func() {
					info, checkErr = a.backend.CheckUpdate()
				}, func() {
					a.finishUpdateCheck(info, checkErr)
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
					// 下载必须带 SHA256 校验；GitHub Release 缺少当前平台资产摘要时给出警示并禁用下载。
					if info.SHA256 == "" {
						components.Text(c, trText("GitHub Release 未提供当前平台的 SHA256，无法校验更新包完整性，已禁止下载。")).
							FontSize(fontCaption).TextColor(t.Danger)
					}
					if btn := components.Button(c, trText("下载更新包"), components.ButtonOutline).Disabled(a.settings.updateDownloading || info.SHA256 == ""); btn.Clicked() {
						a.downloadUpdate(info)
					}
				}
			} else {
				settingsRow(c, trText("状态"), trText("当前已是最新版本（")+info.Current+trText("）"))
			}
		}
	})
}

// finishUpdateCheck 收口检查更新的异步结果：失败时清空结果，避免渲染成“已是最新版本”。
func (a *chatApp) finishUpdateCheck(info backend.UpdateInfo, checkErr error) {
	a.settings.updateChecking = false
	if checkErr != nil {
		a.settings.updateInfo = nil
		a.settings.updateStatus, a.settings.updateStatusOK = trText("检查失败：")+trErr(checkErr), false
		return
	}
	a.settings.updateInfo = &info
	a.settings.updateStatus, a.settings.updateStatusOK = trText("已检查更新"), true
}

// downloadUpdate 选择保存路径并下载更新包（必须校验 SHA256）。
func (a *chatApp) downloadUpdate(info *backend.UpdateInfo) {
	if info.SHA256 == "" {
		a.showNotice(trText("GitHub Release 未提供当前平台的 SHA256，已取消下载"), false)
		return
	}
	chooseSavePathAsync(a, "ui.updateDownload", mygo.SaveDialogOptions{
		Title:       trText("保存更新包"),
		DefaultPath: "desktop-agent-update-" + info.Latest,
		ButtonLabel: trText("下载"),
	}, func(path string, err error) {
		if err != nil {
			a.showNotice(trText("打开保存对话框失败：")+trErr(err), false)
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
				a.showNotice(trText("下载失败：")+trErr(downloadErr), false)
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
		components.Text(c, trText("配置与数据备份")).FontSize(fontBody).Bold()
		components.Text(c, trText("备份包含配置（自动剔除 API Key、SMTP 密码与联网搜索 Key）、技能、自定义指令、记忆与定时任务。")).
			FontSize(fontCaption).TextColor(t.TextMuted)
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			if btn := components.Button(c, trText("导出备份"), components.ButtonOutline).Disabled(a.settings.backupBusy); btn.Clicked() {
				a.exportBackup()
			}
			if btn := components.Button(c, trText("导入备份"), components.ButtonOutline).Disabled(a.settings.backupBusy); btn.Clicked() {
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
			setStatus(&a.settings.backupStatus, &a.settings.backupStatusOK, trText("打开保存对话框失败：")+trErr(err), false)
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
				setStatus(&a.settings.backupStatus, &a.settings.backupStatusOK, trText("导出失败：")+trErr(exportErr), false)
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
			setStatus(&a.settings.backupStatus, &a.settings.backupStatusOK, trText("导入失败：")+trErr(importErr), false)
			return
		}
		a.afterBackupImported()
		if summary != nil && len(summary.Warnings) > 0 {
			warnings := make([]string, len(summary.Warnings))
			for i, w := range summary.Warnings {
				warnings[i] = trBackendText(w)
			}
			setStatus(&a.settings.backupStatus, &a.settings.backupStatusOK,
				trText("备份已导入，但部分项目未成功：")+strings.Join(warnings, trText("；")), false)
		}
	})
}
