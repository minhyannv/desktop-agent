package frontend

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"

	"desktop-agent/backend"
)

// maskKey 将 API Key 脱敏为 "前4位 •••• 后4位"。
func maskKey(key string) string {
	if key == "" {
		return "未配置"
	}
	r := []rune(key)
	if len(r) <= 10 {
		return "••••••"
	}
	return string(r[:4]) + " •••••• " + string(r[len(r)-4:])
}

// settingsCard 渲染设置页一张配置卡片的外壳：各面板复用同一
// 内边距 / 圆角 / 背景与行距，保证弹窗内所有卡片视觉一致。
func settingsCard(c *ui.Context, children func()) {
	t := c.Theme()
	ui.Box(c).Padding(cardPadY, cardPadX).Radius(cardRadius).Background(t.Surface).Border(1, t.Border).Gap(space10).Children(children)
}

// settingsField 渲染设置面板一行「标签 + 输入框」：
// secret 时密码框；tip 非空时挂悬浮提示（把长说明从正文收进来）。
// 窄窗口下输入框允许换到下一行。
func settingsField(c *ui.Context, label string, value *string, placeholder string, secret bool, tip string) {
	t := c.Theme()
	ui.Row(c).FillWidth().Wrap().Gap(sectionGap).AlignItems(ui.Center).Children(func() {
		components.Text(c, label).FontSize(fontSmall).TextColor(t.TextMuted).Width(110)
		box := components.TextBox(c, value, components.TextBoxOptions{}).Placeholder(placeholder)
		if secret {
			box = box.Password() // Key 输入不明文显示
		}
		if tip != "" {
			box = components.Tooltip(c, box, tip)
		}
		box.Grow(1).MinWidth(180)
	})
}

// settingsRow 渲染设置面板一行只读「标签 + 值」。
func settingsRow(c *ui.Context, label, value string) {
	t := c.Theme()
	ui.Row(c).FillWidth().Wrap().Gap(sectionGap).AlignItems(ui.Baseline).Children(func() {
		components.Text(c, label).FontSize(fontSmall).TextColor(t.TextMuted).Width(110)
		components.Text(c, value).Selectable().Grow(1).MinWidth(0)
	})
}

// settingsActionRow 统一设置卡片的底部操作行：左侧保存回执（成功/失败），
// 右侧操作按钮；窄窗口允许换行。
func settingsActionRow(c *ui.Context, status string, ok bool, actions func()) {
	ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(controlGap).Children(func() {
		statusLine(c, status, ok, false)
		ui.Box(c).Grow(1)
		if actions != nil {
			actions()
		}
	})
}

// setStatus 写入一行保存回执（ok 控制成功/失败配色）。
func setStatus(text *string, ok *bool, msg string, success bool) {
	*text, *ok = msg, success
}

// statusLine 渲染一行保存回执：成功用 Success 色、失败用危险色；空文案不占位，
// grow 为 true 时占满剩余宽度（操作行内右对齐的场景）。
func statusLine(c *ui.Context, text string, ok bool, grow bool) {
	if text == "" {
		return
	}
	t := c.Theme()
	color := t.Success
	if !ok {
		color = t.Danger
	}
	txt := components.Text(c, text).FontSize(fontCaption).TextColor(color)
	if grow {
		txt.Grow(1)
	}
}

// openSettings 打开设置弹窗：标记草稿需从后端重建（刷新密钥等），并置 open。
// 阻断式弹窗（权限/提问/确认）存在时拒绝打开，避免双重模态遮挡必须处理的请求。
func (a *chatApp) openSettings() {
	if a.blockingModalOpen() {
		a.showNotice("请先处理当前确认，再打开设置", false)
		return
	}
	if a.settings.open {
		return // 已打开时再次触发（如 Ctrl+,）不得丢弃未保存草稿
	}
	if a.rejectOtherOrdinaryDialog("settings") {
		return
	}
	if a.session.historyExpanded {
		a.session.historyExpanded = false // 设置与历史抽屉不同时叠层
	}
	a.settings.cfg = nil
	a.settings.loaded = false
	a.settings.open = true
}

// settingsScrollHeight 计算设置弹窗滚动区高度：随窗口高度伸缩，
// 默认窗口下接近原来的 560，窄高窗口下缩小以避免弹窗越界。
func settingsScrollHeight(c *ui.Context) float32 {
	_, h := c.Size()
	if h <= 0 {
		return 560
	}
	height := h - 200
	if height < 220 {
		height = 220
	}
	if height > 560 {
		height = 560
	}
	return height
}

// settingsDialog 渲染设置弹窗（全局模态浮层）：按分组标签（模型 / 助手 /
// 服务 / 审批与安全 / 关于）组织内容，一次只展示当前分组，减少单页纵向长度。
// 各面板独立成函数，此处只负责装配。
func (a *chatApp) settingsDialog(c *ui.Context) {
	if !a.settings.open {
		return
	}
	t := c.Theme()
	// 配置快照缓存：弹窗常驻时避免每帧重建大快照；保存/切模型后失效重建。
	if a.settings.cfg == nil {
		cfg := a.backend.Config()
		a.settings.cfg = &cfg
	}
	cfg := *a.settings.cfg
	// 首次打开或保存后：从后端配置初始化编辑草稿（含完整密钥，界面掩码显示）。
	if !a.settings.loaded {
		a.initCfgDraft(cfg)
	}

	frameDialog(c, &a.settings.open, dialogXL, func() {
		ui.Column(c).FillWidth().Gap(sectionGap).Children(func() {
			dialogHeader(c, "设置", func() { a.settings.open = false })
			components.Text(c, "带「保存」按钮的设置需点击保存后生效；审批下拉与 Hook 增删即时生效；关闭前会提示未保存修改。").
				FontSize(fontCaption).TextColor(t.TextMuted)
			// 配置加载降级：当前显示的是默认配置，保存被后端阻止。
			// 必须显式提示，否则用户会以为改了设置却「保存成功」，
			// 实际原文件（含密钥）仍完好但本次进程不可写。
			if cfg.LoadDegraded {
				ui.Box(c).FillWidth().Padding(space10, space12).Radius(cardRadius).
					Background(t.Surface).Border(1, t.Warning).Children(func() {
					components.Text(c, "配置加载失败，已保护原文件不被覆盖：").
						FontSize(fontSmall).Bold().TextColor(t.Warning)
					components.Text(c, cfg.DegradedReason+"。修复原文件后重启应用即可恢复正常保存。").
						FontSize(fontCaption).TextColor(t.Warning).Selectable()
				})
			}
			// 回合进行中：新模型从下一回合起生效（Agent 在回合开头绑定模型与客户端）。
			if a.runningNow() {
				components.Text(c, "回合进行中：保存的配置下一回合生效").
					FontSize(fontCaption).TextColor(t.Warning)
			}
			// 分组标签：点击切换只展示当前分组，避免所有配置一次平铺。
			a.settings.tab = max(0, min(a.settings.tab, 4))
			components.Tabs(c, &a.settings.tab, components.TabsSegmented,
				a.tr("模型"), a.tr("助手"), a.tr("服务"), a.tr("审批与安全"), a.tr("关于与诊断"))
			// 当前分组的配置项放在可滚动容器里（每项一张卡片）。
			components.ScrollView(c, components.ScrollViewOptions{}).
				Height(settingsScrollHeight(c)).Gap(space16).Children(func() {
				switch a.settings.tab {
				case 1:
					a.assistantPanel(c, cfg)
				case 2:
					a.webSearchPanel(c)
					a.smtpPanel(c)
				case 3:
					a.permissionsPanel(c)
					a.sensitiveWordPanel(c, cfg.SensitiveWordPath)
					a.memoryPanel(c)
				case 4:
					a.envPanel(c, cfg)
					a.usagePanel(c)
					a.updatePanel(c)
					a.backupPanel(c)
					a.shortcutsPanel(c)
				default:
					a.modelsPanel(c)
				}
			})
		})
	})
	// X / Esc / 遮罩点击都会把 open 置 false；若有未保存草稿，恢复打开并二次确认放弃修改。
	if !a.settings.open && a.settingsDirty() {
		a.settings.open = true
		a.askConfirm("关闭设置", "仍有未保存的修改，关闭后这些修改将丢失。", "放弃修改", func() {
			a.settings.open = false
		})
	}
}

func (a *chatApp) settingsDraftFingerprints() map[string]string {
	return map[string]string{
		"models":        fmt.Sprintf("%#v", a.settings.draft),
		"smtp":          fmt.Sprintf("%#v|%s", a.settings.smtpDraft, a.settings.smtpPortDraft),
		"sensitiveWord": fmt.Sprintf("%v", a.settings.swDraft),
		"memory":        fmt.Sprintf("%v", a.settings.memEnabledDraft),
		"webSearch":     fmt.Sprintf("%#v|%s", a.settings.webSearchDraft, a.settings.webSearchResultsDraft),
		"timezone":      a.settings.timezoneDraft,
		"uiPrefs":       a.settings.themeDraft + "|" + a.settings.langDraft,
		"updateSource":  a.settings.updateSourceDraft,
		"hooks":         fmt.Sprintf("%#v|%#v|%#v", a.settings.hooksDraft, a.settings.hookAdd, a.settings.hookEdit),
	}
}

// setSettingsBaseline 记录指定面板（空 = 全部）当前草稿指纹为“已保存”基线。
func (a *chatApp) setSettingsBaseline(panels ...string) {
	current := a.settingsDraftFingerprints()
	if a.settings.baseline == nil {
		a.settings.baseline = map[string]string{}
	}
	if len(panels) == 0 {
		for k, v := range current {
			a.settings.baseline[k] = v
		}
		return
	}
	for _, p := range panels {
		if v, ok := current[p]; ok {
			a.settings.baseline[p] = v
		}
	}
}

// settingsDirty 报告设置弹窗是否存在尚未保存的草稿修改。
func (a *chatApp) settingsDirty() bool {
	if len(a.settings.baseline) == 0 {
		return false
	}
	current := a.settingsDraftFingerprints()
	for k, saved := range a.settings.baseline {
		if cur, ok := current[k]; ok && cur != saved {
			return true
		}
	}
	return false
}

// initCfgDraft 从后端配置快照重建设置页草稿。
// panels 为空 = 全量重建（首次打开 / 用户点重置）；否则只重建指定面板，
// 保存一个面板时不能把其它面板尚未保存的编辑内容一起冲掉。
func (a *chatApp) initCfgDraft(cfg backend.ConfigInfo, panels ...string) {
	if len(panels) == 0 {
		// 全量重建同时清理上一次打开遗留的各面板回执，避免重开后仍显示旧“已保存”。
		a.settings.status = ""
		a.settings.smtpStatus = ""
		a.settings.swStatus = ""
		a.settings.wsStatus = ""
		a.settings.tzStatus = ""
		a.settings.memStatus = ""
		a.settings.permStatus = ""
		a.settings.uiStatus = ""
		a.settings.updateStatus = ""
		a.settings.backupStatus = ""
		a.settings.usageExportPath = ""
		a.settings.usageExportErr = ""
		a.settings.hooksStatus = ""
	}
	want := func(p string) bool {
		if len(panels) == 0 {
			return true
		}
		for _, x := range panels {
			if x == p {
				return true
			}
		}
		return false
	}
	if want("models") {
		a.initModelDraft(cfg)
	}
	if want("smtp") {
		a.settings.smtpDraft = cfg.SMTP
		a.settings.smtpPortDraft = fmt.Sprint(cfg.SMTP.Port)
	}
	if want("sensitiveWord") {
		a.settings.swDraft = cfg.SensitiveWordEnabled
	}
	if want("memory") {
		a.settings.memEnabledDraft = cfg.MemoryEnabled
	}
	if want("webSearch") {
		a.settings.webSearchDraft = cfg.WebSearch
		a.settings.webSearchResultsDraft = fmt.Sprint(cfg.WebSearch.MaxResults)
	}
	if want("timezone") {
		a.settings.timezoneDraft = cfg.Timezone
	}
	if want("uiPrefs") {
		a.settings.themeDraft = cfg.Theme
		a.settings.langDraft = cfg.Language
		a.settings.updateSourceDraft = cfg.UpdateSource
	}
	if want("hooks") {
		a.settings.hooksDraft = a.backend.ScriptHooks()
		a.settings.hookEditing = false
		a.settings.hookEdit = hookDraft{}
		a.settings.hookEditErr = ""
		a.settings.hookAddErr = ""
		a.settings.hooksStatus = ""
		if len(panels) == 0 {
			a.settings.hookAddOpen = false
			a.settings.hookAdd = hookDraft{}
		}
	}
	a.settings.loaded = true
	a.setSettingsBaseline(panels...)
}

// refreshCfgPanel 保存成功后只回显该面板的规范化值，保留其它面板的草稿。
func (a *chatApp) refreshCfgPanel(panel string) {
	cfg := a.backend.Config()
	a.settings.cfg = &cfg
	a.initCfgDraft(cfg, panel)
}
