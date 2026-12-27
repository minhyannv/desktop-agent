package frontend

import (
	"fmt"
	"reflect"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"

	"desktop-agent/backend"
)

// maskKey 将 API Key 脱敏为 "前4位 •••• 后4位"。
func maskKey(key string) string {
	if key == "" {
		return trText("未配置")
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
		a.showNotice(trText("请先处理当前确认，再打开设置"), false)
		return
	}
	if a.settings.open {
		return // 已打开时再次触发（如 Ctrl+,）不得丢弃未保存草稿
	}
	if a.rejectOtherOrdinaryDialog(dialogSettings) {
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
	height := min(float32(560), max(float32(140), h*0.92-170))
	return height
}

// settingsDialog 渲染设置弹窗（全局模态浮层）：按「配置作用对象」分为 5 组
// （模型 / 工具与服务 / 安全与隐私 / 界面与偏好 / 系统与维护），一次只展示当前分组。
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

	dlg := frameDialog(c, &a.settings.open, dialogXL, func() {
		ui.Column(c).FillWidth().Gap(sectionGap).Children(func() {
			dialogHeader(c, trText("设置"), func() {
				// 关闭按钮回调里直接判断 dirty：无脏草稿直接关；有脏草稿弹确认且不先把 open 置 false。
				if a.settingsDirty() {
					a.askConfirm(trText("关闭设置"), trText("仍有未保存的修改，关闭后这些修改将丢失。"), trText("放弃修改"), func() {
						a.settings.open = false
					})
					return
				}
				a.settings.open = false
			})
			components.Text(c, trText("主题、时区、审批下拉与开关类设置即时生效；模型、邮件、搜索、脚本 Hooks 等表单点卡片内「保存」后生效。")).
				FontSize(fontCaption).TextColor(t.TextMuted)
			// 配置加载降级：当前显示的是默认配置，保存被后端阻止。
			// 必须显式提示，否则用户会以为改了设置却「保存成功」，
			// 实际原文件（含密钥）仍完好但本次进程不可写。
			if cfg.LoadDegraded {
				ui.Box(c).FillWidth().Padding(space10, space12).Radius(cardRadius).
					Background(t.Surface).Border(1, t.Warning).Children(func() {
					components.Text(c, trText("配置加载失败，已保护原文件不被覆盖：")).
						FontSize(fontSmall).Bold().TextColor(t.Warning)
					components.Text(c, cfg.DegradedReason+trText("。修复原文件后重启应用即可恢复正常保存。")).
						FontSize(fontCaption).TextColor(t.Warning).Selectable()
				})
			}
			// 回合进行中：新模型从下一回合起生效（Agent 在回合开头绑定模型与客户端）。
			if a.runningNow() {
				components.Text(c, trText("回合进行中：保存的配置下一回合生效")).
					FontSize(fontCaption).TextColor(t.Warning)
			}
			// 分组按「配置作用对象」划分：模型 / 工具与服务 / 安全与隐私 / 界面与偏好 / 系统与维护。
			a.settings.tab = max(0, min(a.settings.tab, 4))
			components.Tabs(c, &a.settings.tab, components.TabsSegmented,
				a.tr("模型"), a.tr("工具与服务"), a.tr("安全与隐私"), a.tr("界面与偏好"), a.tr("系统与维护"))
			// 当前分组的配置项放在可滚动容器里（每项一张卡片）。
			components.ScrollView(c, components.ScrollViewOptions{}).
				Height(settingsScrollHeight(c)).Gap(space16).Children(func() {
				switch a.settings.tab {
				case 0: // 模型
					a.modelsPanel(c)
				case 1: // 工具与服务：各内置工具与自动化的后端/行为参数
					a.hooksPanel(c)
					a.webSearchPanel(c)
					a.smtpPanel(c)
					a.timezonePanel(c, cfg)
				case 2: // 安全与隐私
					a.permissionsPanel(c)
					a.sensitiveWordPanel(c, cfg.SensitiveWordPath)
					a.memoryPanel(c)
				case 3: // 界面与偏好
					a.uiPreferencesPanel(c)
					a.shortcutsPanel(c)
				default: // 4 系统与维护
					a.envPanel(c, cfg)
					a.usagePanel(c)
					a.updatePanel(c)
					a.backupPanel(c)
				}
			})
		})
	})
	// Esc / 遮罩点击（原生 Dismissed 通知，仅发生一次）且有未保存草稿时：恢复 open 并弹一次确认。
	// 普通弹窗在确认框期间保持挂载（见 renderOrdinaryDialogs），滚动位置与输入框焦点不丢失。
	if dlg.Dismissed() && a.settingsDirty() {
		a.settings.open = true
		a.askConfirm(trText("关闭设置"), trText("仍有未保存的修改，关闭后这些修改将丢失。"), trText("放弃修改"), func() {
			a.settings.open = false
		})
	}
}

// cloneCfgDraft 深拷贝模型草稿（切片与后续编辑隔离）。
func cloneCfgDraft(d cfgDraft) cfgDraft {
	out := d
	if d.providers != nil {
		out.providers = append([]providerDraft{}, d.providers...)
	}
	if d.models != nil {
		out.models = append([]modelDraftRow{}, d.models...)
	}
	if d.fallbackRows != nil {
		out.fallbackRows = append([]uint64{}, d.fallbackRows...)
	}
	return out
}

// cloneScriptHooks 深拷贝 hook 列表（含每条的 Args 切片），避免基线被草稿修改污染。
func cloneScriptHooks(list []backend.ScriptHookConfig) []backend.ScriptHookConfig {
	if list == nil {
		return nil
	}
	out := make([]backend.ScriptHookConfig, len(list))
	for i, h := range list {
		out[i] = h
		if h.Args != nil {
			out[i].Args = append([]string{}, h.Args...)
		}
	}
	return out
}

// touchSettingsBaselinePanel 判断本次基线更新是否覆盖指定面板。
func touchSettingsBaselinePanel(panels []string, panel string) bool {
	if len(panels) == 0 {
		return true
	}
	for _, p := range panels {
		if p == panel {
			return true
		}
	}
	return false
}

// setSettingsBaseline 记录指定面板（空 = 全部）当前草稿快照为“已保存”基线。
func (a *chatApp) setSettingsBaseline(panels ...string) {
	b := &a.settings.baseline
	if b.recorded == nil {
		b.recorded = map[string]bool{}
	}
	touch := func(panel string) bool { return touchSettingsBaselinePanel(panels, panel) }
	if touch("models") {
		b.models = cloneCfgDraft(a.settings.draft)
		b.recorded["models"] = true
	}
	if touch("smtp") {
		b.smtp = a.settings.smtpDraft
		b.smtpPort = a.settings.smtpPortDraft
		b.recorded["smtp"] = true
	}
	if touch("sensitiveWord") {
		b.sensitiveWord = a.settings.swDraft
		b.recorded["sensitiveWord"] = true
	}
	if touch("memory") {
		b.memory = a.settings.memEnabledDraft
		b.recorded["memory"] = true
	}
	if touch("webSearch") {
		b.webSearch = a.settings.webSearchDraft
		b.webSearchMax = a.settings.webSearchResultsDraft
		b.recorded["webSearch"] = true
	}
	if touch("timezone") {
		b.timezone = a.settings.timezoneDraft
		b.recorded["timezone"] = true
	}
	if touch("uiPrefs") {
		b.theme = a.settings.themeDraft
		b.language = normalizeLang(a.settings.languageDraft)
		b.recorded["uiPrefs"] = true
	}
	if touch("updateSource") {
		b.updateSource = a.settings.updateSourceDraft
		b.recorded["updateSource"] = true
	}
	if touch("hooks") {
		b.hooks = cloneScriptHooks(a.settings.hooksDraft)
		b.hookAdd = a.settings.hookAdd
		b.hookEdit = a.settings.hookEdit
		b.recorded["hooks"] = true
	}
}

// settingsDirty 报告是否存在尚未显式保存的表单草稿（主题/时区/开关/审批下拉已即时落盘，不参与脏拦截）。
func (a *chatApp) settingsDirty() bool {
	b := &a.settings.baseline
	if len(b.recorded) == 0 {
		return false
	}
	changed := func(panel string, diff bool) bool { return b.recorded[panel] && diff }
	if changed("models", !reflect.DeepEqual(a.settings.draft, b.models)) {
		return true
	}
	if changed("smtp", a.settings.smtpDraft != b.smtp || a.settings.smtpPortDraft != b.smtpPort) {
		return true
	}
	if changed("webSearch", a.settings.webSearchDraft != b.webSearch || a.settings.webSearchResultsDraft != b.webSearchMax) {
		return true
	}
	if changed("updateSource", a.settings.updateSourceDraft != b.updateSource) {
		return true
	}
	if changed("hooks", !reflect.DeepEqual(a.settings.hooksDraft, b.hooks) ||
		a.settings.hookAdd != b.hookAdd || a.settings.hookEdit != b.hookEdit) {
		return true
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
		a.settings.languageDraft = normalizeLang(cfg.Language)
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
