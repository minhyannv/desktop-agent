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

var themeOptions = []components.NativeSelectOption[string]{
	{Value: "system", Label: "跟随系统"},
	{Value: "light", Label: "浅色"},
	{Value: "dark", Label: "深色"},
}

var languageOptions = []components.NativeSelectOption[string]{
	{Value: "zh", Label: "简体中文"},
	{Value: "en", Label: "English"},
}

// uiPreferencesPanel 渲染主题与界面语言设置。
func (a *chatApp) uiPreferencesPanel(c *ui.Context, cfg backend.ConfigInfo) {
	t := c.Theme()
	settingsCard(c, func() {
		components.Text(c, a.tr("外观与语言")).FontSize(fontBody).Bold()
		ui.Row(c).FillWidth().Wrap().Gap(sectionGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, a.tr("主题")).FontSize(fontSmall).TextColor(t.TextMuted).Width(110)
			components.NativeSelect(c, &a.settings.themeDraft, themeOptions).Trigger.Label("主题")
			components.Text(c, a.tr("语言")).FontSize(fontSmall).TextColor(t.TextMuted).Width(60)
			components.NativeSelect(c, &a.settings.langDraft, languageOptions).Trigger.Label("界面语言")
		})
		components.Text(c, "主题切换立即生效；语言设置会用于导航与核心界面文案。").
			FontSize(fontCaption).TextColor(t.TextMuted)
		settingsActionRow(c, a.settings.uiStatus, a.settings.uiStatusOK, func() {
			if btn := components.Button(c, a.tr("保存"), components.ButtonPrimary); btn.Clicked() {
				theme, lang := a.settings.themeDraft, a.settings.langDraft
				if theme == "" {
					theme = "system"
				}
				if lang == "" {
					lang = "zh"
				}
				if err := a.backend.SetTheme(theme); err != nil {
					setStatus(&a.settings.uiStatus, &a.settings.uiStatusOK, "保存失败："+err.Error(), false)
					return
				}
				if err := a.backend.SetLanguage(lang); err != nil {
					setStatus(&a.settings.uiStatus, &a.settings.uiStatusOK, "保存失败："+err.Error(), false)
					return
				}
				applyThemeSource(theme)
				a.lang = lang
				a.settings.cfg = nil
				setStatus(&a.settings.uiStatus, &a.settings.uiStatusOK, "已保存", true)
				a.pollSnapshotsAsync()
			}
		})
	})
}

// usagePanel 渲染 token/成本统计：今日、本会话、累计、按模型明细、历史趋势与预算。
func (a *chatApp) usagePanel(c *ui.Context, cfg backend.ConfigInfo) {
	t := c.Theme()
	u := a.snapshots.usage
	settingsCard(c, func() {
		components.Text(c, a.tr("用量统计")).FontSize(fontBody).Bold()
		row := func(label string, b backend.UsageBucket) {
			settingsRow(c, label, fmt.Sprintf("%d 次调用 · 输入 %d / 输出 %d / 缓存 %d tokens · 费用 %.4f",
				b.Calls, b.PromptTokens, b.CompletionTokens, b.CachedTokens, b.CostUSD))
		}
		row("本会话", u.Session)
		row("今日", u.Today)
		row("累计", u.Total)
		// 预算提示。
		if cfg.DailyBudgetUSD > 0 && u.Today.CostUSD > cfg.DailyBudgetUSD {
			components.Text(c, fmt.Sprintf("今日费用 %.4f 已超过每日预算 %.4f", u.Today.CostUSD, cfg.DailyBudgetUSD)).
				FontSize(fontCaption).TextColor(t.Danger)
		}
		if cfg.SessionBudgetUSD > 0 && u.Session.CostUSD > cfg.SessionBudgetUSD {
			components.Text(c, fmt.Sprintf("本会话费用 %.4f 已超过会话预算 %.4f", u.Session.CostUSD, cfg.SessionBudgetUSD)).
				FontSize(fontCaption).TextColor(t.Danger)
		}
		currencyOf := func(name string) string {
			for _, m := range cfg.Models {
				if m.Name == name && m.Currency != "" {
					return m.Currency
				}
			}
			return "USD"
		}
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
			components.Text(c, "按模型").FontSize(fontSmall).Bold().Margin(space6, 0, 0, 0)
			for _, name := range names {
				today := u.Models[name]
				total := u.ModelTotal[name]
				sess := u.SessionModels[name]
				settingsRow(c, name, fmt.Sprintf("%s · 今日 %d tokens/%.4f · 本会话 %d/%.4f · 累计 %d/%.4f",
					currencyOf(name), today.PromptTokens+today.CompletionTokens, today.CostUSD,
					sess.PromptTokens+sess.CompletionTokens, sess.CostUSD,
					total.PromptTokens+total.CompletionTokens, total.CostUSD))
			}
		}
		if len(u.History) > 0 {
			components.Text(c, "历史趋势（最近 7 天）").FontSize(fontSmall).Bold().Margin(space6, 0, 0, 0)
			limit := len(u.History)
			if limit > 7 {
				limit = 7
			}
			for _, day := range u.History[:limit] {
				settingsRow(c, day.Date, fmt.Sprintf("%d 次 · %d tokens · %.4f",
					day.Calls, day.PromptTokens+day.CompletionTokens, day.CostUSD))
			}
		}
		// 预算配置。
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, "每日预算").FontSize(fontCaption).TextColor(t.TextMuted).Width(80)
			components.TextBox(c, &a.settings.usageDailyDraft, components.TextBoxOptions{}).
				Placeholder("0=不限").Width(100)
			components.Text(c, "会话预算").FontSize(fontCaption).TextColor(t.TextMuted).Width(80)
			components.TextBox(c, &a.settings.usageSessionDraft, components.TextBoxOptions{}).
				Placeholder("0=不限").Width(100)
			if btn := components.Button(c, "保存预算", components.ButtonOutline); btn.Clicked() {
				daily, msg := parseOptionalNonNegative(a.settings.usageDailyDraft, "每日预算")
				if msg != "" {
					setStatus(&a.settings.usageStatus, &a.settings.usageStatusOK, msg, false)
				} else {
					session, msg2 := parseOptionalNonNegative(a.settings.usageSessionDraft, "会话预算")
					if msg2 != "" {
						setStatus(&a.settings.usageStatus, &a.settings.usageStatusOK, msg2, false)
					} else if err := a.backend.SetUsageBudget(daily, session); err != nil {
						setStatus(&a.settings.usageStatus, &a.settings.usageStatusOK, "保存失败："+err.Error(), false)
					} else {
						a.settings.cfg = nil
						setStatus(&a.settings.usageStatus, &a.settings.usageStatusOK, "已保存预算", true)
					}
				}
			}
			exportLabel := "导出用量"
			if a.settings.usageExporting {
				exportLabel = "导出中…"
			}
			if btn := components.Button(c, exportLabel, components.ButtonOutline).Disabled(a.settings.usageExporting); btn.Clicked() {
				a.exportUsage()
			}
			statusLine(c, a.settings.usageStatus, a.settings.usageStatusOK, false)
		})
		if a.settings.usageExportPath != "" {
			components.Text(c, "已导出："+a.settings.usageExportPath).FontSize(fontCaption).TextColor(t.TextMuted).Selectable()
		}
		if a.settings.usageExportErr != "" {
			components.Text(c, a.settings.usageExportErr).FontSize(fontCaption).TextColor(t.Danger).Selectable()
		}
		components.Text(c, "模型填写输入/输出/缓存单价后自动估算成本；仅统计成功响应。").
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
		Title:       "导出用量统计",
		DefaultPath: "desktop-agent-usage.json",
		ButtonLabel: "导出",
		Filters:     []mygo.FileFilter{{Name: "JSON", Extensions: []string{"json"}}},
	}, func(path string, err error) {
		if err != nil {
			a.settings.usageExporting = false
			a.settings.usageExportErr = "打开保存对话框失败：" + err.Error()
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
				a.settings.usageExportErr = "导出失败：" + exportErr.Error()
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
			"GitHub Release API 或返回 {version,url,notes,sha256} 的 JSON 地址", false, "")
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			if btn := components.Button(c, a.tr("保存更新源"), components.ButtonOutline); btn.Clicked() {
				url := strings.TrimSpace(a.settings.updateSourceDraft)
				if err := a.backend.SetUpdateSource(url); err != nil {
					setStatus(&a.settings.updateStatus, &a.settings.updateStatusOK, "保存失败："+err.Error(), false)
				} else {
					a.settings.cfg = nil
					setStatus(&a.settings.updateStatus, &a.settings.updateStatusOK, "已保存更新源", true)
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
						a.settings.updateStatus, a.settings.updateStatusOK = "检查失败："+checkErr.Error(), false
					} else {
						a.settings.updateStatus, a.settings.updateStatusOK = "已检查更新", true
					}
				})
			}
			statusLine(c, a.settings.updateStatus, a.settings.updateStatusOK, false)
		})
		if info := a.settings.updateInfo; info != nil {
			if info.HasUpdate {
				settingsRow(c, "最新版本", info.Latest+"（当前 "+info.Current+"）")
				if info.Notes != "" {
					components.Text(c, info.Notes).FontSize(fontCaption).TextColor(t.TextMuted).Selectable()
				}
				if info.URL != "" {
					if btn := components.Button(c, a.tr("下载更新包"), components.ButtonOutline).Disabled(a.settings.updateDownloading); btn.Clicked() {
						a.downloadUpdate(info)
					}
				}
			} else {
				settingsRow(c, "状态", "当前已是最新版本（"+info.Current+"）")
			}
		}
	})
}

// downloadUpdate 选择保存路径并下载更新包（带可选 SHA256 校验）。
func (a *chatApp) downloadUpdate(info *backend.UpdateInfo) {
	chooseSavePathAsync(a, "ui.updateDownload", mygo.SaveDialogOptions{
		Title:       "保存更新包",
		DefaultPath: "desktop-agent-update-" + info.Latest,
		ButtonLabel: "下载",
	}, func(path string, err error) {
		if err != nil {
			a.showNotice("打开保存对话框失败："+err.Error(), false)
			return
		}
		if path == "" {
			return
		}
		a.settings.updateDownloading = true
		runAsync(a, "ui.updateDownload", func() {
			err = a.backend.DownloadUpdate(info.URL, path, info.SHA256)
		}, func() {
			a.settings.updateDownloading = false
			if err != nil {
				a.showNotice("下载失败："+err.Error(), false)
				return
			}
			a.showNotice("更新包已下载："+path, true)
		})
	})
}

// backupPanel 渲染配置与数据备份（导出 / 导入）。
func (a *chatApp) backupPanel(c *ui.Context) {
	t := c.Theme()
	settingsCard(c, func() {
		components.Text(c, a.tr("配置与数据备份")).FontSize(fontBody).Bold()
		components.Text(c, "备份包含配置（自动剔除 API Key、SMTP 密码与联网搜索 Key）、技能、自定义命令、记忆与定时任务。").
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
		Title:       "导出备份",
		DefaultPath: "desktop-agent-backup.zip",
		ButtonLabel: "导出",
		Filters:     []mygo.FileFilter{{Name: "ZIP 压缩包", Extensions: []string{"zip"}}},
	}, func(path string, err error) {
		if err != nil {
			setStatus(&a.settings.backupStatus, &a.settings.backupStatusOK, "打开保存对话框失败："+err.Error(), false)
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
				setStatus(&a.settings.backupStatus, &a.settings.backupStatusOK, "导出失败："+exportErr.Error(), false)
				return
			}
			setStatus(&a.settings.backupStatus, &a.settings.backupStatusOK, "已导出备份："+path, true)
		})
	})
}

func (a *chatApp) importBackup() {
	chooseOpenPathAsync(a, "ui.importBackup", mygo.OpenDialogOptions{
		Title:   "导入备份",
		Filters: []mygo.FileFilter{{Name: "ZIP 压缩包", Extensions: []string{"zip"}}},
	}, func(path string, err error) {
		if err != nil {
			setStatus(&a.settings.backupStatus, &a.settings.backupStatusOK, "打开文件框失败："+err.Error(), false)
			return
		}
		if path == "" {
			return
		}
		a.settings.backupBusy = true
		var importErr error
		runAsync(a, "ui.importBackup", func() {
			importErr = a.backend.ImportBackup(path)
		}, func() {
			a.settings.backupBusy = false
			if importErr != nil {
				setStatus(&a.settings.backupStatus, &a.settings.backupStatusOK, "导入失败："+importErr.Error(), false)
				return
			}
			a.settings.cfg = nil
			a.settings.loaded = false
			a.syncConfigNow()
			applyThemeSource(a.backend.Config().Theme)
			a.pollSnapshotsAsync()
			setStatus(&a.settings.backupStatus, &a.settings.backupStatusOK, "备份已导入", true)
		})
	})
}
