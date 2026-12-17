package frontend

import (
	"fmt"
	"strconv"
	"strings"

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
	ui.Box(c).Padding(16, 20).Radius(cardRadius).Background(t.Surface).Border(1, t.Border).Gap(10).Children(children)
}

// settingsField 渲染设置面板一行「标签 + 输入框」：
// secret 时密码框；tip 非空时挂悬浮提示（把长说明从正文收进来）。
func settingsField(c *ui.Context, label string, value *string, placeholder string, secret bool, tip string) {
	t := c.Theme()
	ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
		components.Text(c, label).FontSize(fontSmall).TextColor(t.TextMuted).Width(110)
		box := components.TextBox(c, value, components.TextBoxOptions{}).Placeholder(placeholder)
		if secret {
			box = box.Password() // Key 输入不明文显示
		}
		if tip != "" {
			box = components.Tooltip(c, box, tip)
		}
		box.Grow(1)
	})
}

// settingsRow 渲染设置面板一行只读「标签 + 值」。
func settingsRow(c *ui.Context, label, value string) {
	t := c.Theme()
	ui.Row(c).Gap(12).AlignItems(ui.Baseline).Children(func() {
		components.Text(c, label).FontSize(fontSmall).TextColor(t.TextMuted).Width(110)
		components.Text(c, value).Selectable().Grow(1)
	})
}

// setStatus 写入一行保存回执（ok 控制成功/失败配色）。
func setStatus(text *string, ok *bool, msg string, success bool) {
	*text, *ok = msg, success
}

// statusLine 渲染一行保存回执：成功强调色、失败危险色；空文案不占位，
// grow 为 true 时占满剩余宽度（操作行内右对齐的场景）。
func statusLine(c *ui.Context, text string, ok bool, grow bool) {
	if text == "" {
		return
	}
	t := c.Theme()
	color := t.Accent
	if !ok {
		color = t.Danger
	}
	txt := components.Text(c, text).FontSize(fontCaption).TextColor(color)
	if grow {
		txt.Grow(1)
	}
}

// openSettings 打开设置弹窗：标记草稿需从后端重建（刷新密钥等），并置 open。
func (a *chatApp) openSettings() {
	a.settings.loaded = false
	a.settings.open = true
}

// settingsDialog 渲染设置弹窗（全局模态浮层）：所有配置项各自成卡片，
// 在一个滚动列表里依次平铺，不分类、不切换。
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

	frameDialog(c, &a.settings.open, 820, func() {
		ui.Column(c).FillWidth().Gap(14).Children(func() {
			// 标题行：标题 + 关闭按钮。
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				components.Text(c, "设置").FontSize(fontTitle).Bold()
				ui.Box(c).Grow(1)
				if components.Button(c, "关闭", components.ButtonGhost).Clicked() {
					a.settings.open = false
				}
			})
			// 配置加载降级：当前显示的是默认配置，保存被后端阻止。
			// 必须显式提示，否则用户会以为改了设置却「保存成功」，
			// 实际原文件（含密钥）仍完好但本次进程不可写。
			if cfg.LoadDegraded {
				ui.Box(c).FillWidth().Padding(10, 12).Radius(cardRadius).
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
			// 所有配置项平铺在一个可滚动列表里（每项一张卡片）。
			components.ScrollView(c, components.ScrollViewOptions{}).
				Height(560).Gap(16).Children(func() {
				a.modelsPanel(c)
				a.webSearchPanel(c)
				a.smtpPanel(c)
				a.permissionsPanel(c)
				a.sensitiveWordPanel(c, cfg.SensitiveWordPath)
				a.envPanel(c, cfg)
				a.shortcutsPanel(c)
			})
		})
	})
}

// cfgDraft 是设置页「模型列表」的编辑草稿。
// 字段所见即所得：初始化带入当前值（含密钥，界面掩码显示），提交时空值即最终值。
type cfgDraft struct {
	models []modelDraftRow
}

// modelDraftRow 是一行模型编辑草稿。current 标记哪一行是当前选中模型，
// 跟着行走：即使把当前模型改名，保存时也能用新名字作为 active。
type modelDraftRow struct {
	name    string
	baseURL string
	apiKey  string
	current bool
}

// initCfgDraft 从后端配置快照重建设置页草稿。
// panels 为空 = 全量重建（首次打开 / 用户点重置）；否则只重建指定面板，
// 保存一个面板时不能把其它面板尚未保存的编辑内容一起冲掉。
func (a *chatApp) initCfgDraft(cfg backend.ConfigInfo, panels ...string) {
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
	if want("webSearch") {
		a.settings.webSearchDraft = cfg.WebSearch
		a.settings.webSearchResultsDraft = fmt.Sprint(cfg.WebSearch.MaxResults)
	}
	a.settings.loaded = true
}

// refreshCfgPanel 保存成功后只回显该面板的规范化值，保留其它面板的草稿。
func (a *chatApp) refreshCfgPanel(panel string) {
	cfg := a.backend.Config()
	a.settings.cfg = &cfg
	a.initCfgDraft(cfg, panel)
}

// initModelDraft 从配置快照重建模型列表草稿（initCfgDraft 的 models 面板）。
func (a *chatApp) initModelDraft(cfg backend.ConfigInfo) {
	rows := make([]modelDraftRow, 0, len(cfg.Models))
	for _, m := range cfg.Models {
		rows = append(rows, modelDraftRow{
			name: m.Name, baseURL: m.BaseURL, apiKey: m.APIKey,
			current: m.Name == cfg.ActiveModel,
		})
	}
	if len(rows) == 0 { // 防御：配置被手工改坏时至少给一行可编辑
		rows = append(rows, modelDraftRow{name: cfg.ActiveModel, current: true})
	}
	if !hasCurrentRow(rows) {
		rows[0].current = true
	}
	a.settings.draft = cfgDraft{models: rows}
}

func hasCurrentRow(rows []modelDraftRow) bool {
	for _, r := range rows {
		if r.current {
			return true
		}
	}
	return false
}

// currentDraftName 返回草稿里被标记为当前的模型名（保存时的 active）。
func (a *chatApp) currentDraftName() string {
	for _, r := range a.settings.draft.models {
		if r.current {
			return r.name
		}
	}
	if len(a.settings.draft.models) > 0 {
		return a.settings.draft.models[0].name
	}
	return ""
}

// addModelRow 追加一行空模型草稿（名称由用户填写）。
func (a *chatApp) addModelRow() {
	a.settings.draft.models = append(a.settings.draft.models, modelDraftRow{})
}

// removeModelRow 删除一行；删掉当前行时把「当前」标记移到第一行。
func (a *chatApp) removeModelRow(i int) {
	if i < 0 || i >= len(a.settings.draft.models) {
		return
	}
	wasCurrent := a.settings.draft.models[i].current
	a.settings.draft.models = append(a.settings.draft.models[:i], a.settings.draft.models[i+1:]...)
	if wasCurrent && len(a.settings.draft.models) > 0 {
		a.settings.draft.models[0].current = true
	}
}

// setCurrentRow 把「当前」标记移到指定行。
// 名称未填的行不能作为当前模型：保存校验会拦，但标记先行会让用户
// 误以为设置成功（「● 当前模型」亮了），这里提前不给点。
func (a *chatApp) setCurrentRow(i int) {
	if i < 0 || i >= len(a.settings.draft.models) {
		return
	}
	if strings.TrimSpace(a.settings.draft.models[i].name) == "" {
		return
	}
	for j := range a.settings.draft.models {
		a.settings.draft.models[j].current = j == i
	}
}

// modelsPanel 渲染模型列表面板：逐行编辑（名称/地址/密钥）、设为当前、删除
// 与添加，以及保存/重置操作行与回执。
// 列表编辑动作延迟到面板渲染结束后执行，避免在遍历切片时增删元素。
func (a *chatApp) modelsPanel(c *ui.Context) {
	t := c.Theme()
	pendingAdd, pendingRemove, pendingCurrent := false, -1, -1

	settingsCard(c, func() {
		components.Text(c, fmt.Sprintf("可切换模型（%d）", len(a.settings.draft.models))).FontSize(fontBody).Bold()
		components.Text(c, "API 地址与密钥须为 OpenAI API 兼容格式").FontSize(fontCaption).TextColor(t.TextMuted)

		for i := range a.settings.draft.models {
			i := i
			r := &a.settings.draft.models[i]
			ui.Box(c).FillWidth().Padding(12, 14).Radius(10).Border(1, t.Border).Gap(6).Children(func() {
				ui.Row(c).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
					components.Text(c, "名称").FontSize(fontCaption).TextColor(t.TextMuted).Width(40)
					components.TextBox(c, &r.name, components.TextBoxOptions{}).
						Placeholder("模型 ID").Width(190)
					components.Text(c, "地址").FontSize(fontCaption).TextColor(t.TextMuted).Width(30)
					components.TextBox(c, &r.baseURL, components.TextBoxOptions{}).
						Placeholder("不填默认 OpenAI 官方地址").Grow(1)
					components.Text(c, "密钥").FontSize(fontCaption).TextColor(t.TextMuted).Width(30)
					components.TextBox(c, &r.apiKey, components.TextBoxOptions{}).
						Placeholder("该模型的 API Key").Password().Grow(1)
				})
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					if r.current {
						components.Text(c, "● 当前模型").FontSize(fontCaption).TextColor(t.Accent)
					} else if btn := components.Button(c, "设为当前", components.ButtonGhost).
						Disabled(strings.TrimSpace(r.name) == ""); btn.Clicked() {
						// 名称未填时禁用：current 标记先行会让用户误以为设置成功，
						// 实际保存时才被「模型名称不能为空」拦下。
						pendingCurrent = i
					}
					ui.Box(c).Grow(1)
					if btn := components.Button(c, "删除", components.ButtonGhost); btn.Clicked() {
						pendingRemove = i
					}
				})
			})
		}
		if btn := components.Button(c, "+ 添加模型", components.ButtonOutline); btn.Clicked() {
			pendingAdd = true
		}
	})

	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		if btn := components.Button(c, "保存模型与连接配置", components.ButtonPrimary); btn.Clicked() {
			a.saveConfig()
		}
		if btn := components.Button(c, "重置", components.ButtonOutline); btn.Clicked() {
			a.settings.loaded = false
			setStatus(&a.settings.status, &a.settings.statusOK, "已恢复为当前生效配置", true)
		}
		statusLine(c, a.settings.status, a.settings.statusOK, true)
	})

	// 面板渲染结束后再改草稿切片，下一帧重新绑定控件指针。
	if pendingRemove >= 0 {
		a.removeModelRow(pendingRemove)
	} else if pendingCurrent >= 0 {
		a.setCurrentRow(pendingCurrent)
	}
	if pendingAdd {
		a.addModelRow()
	}
}

// smtpPanel 渲染 SMTP 邮件通知面板（定时任务完成后发信）——
// 独立于模型配置单独保存。
func (a *chatApp) smtpPanel(c *ui.Context) {
	t := c.Theme()
	settingsCard(c, func() {
		components.Text(c, "邮件通知（SMTP）").FontSize(fontBody).Bold()
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			components.Text(c, "启用").FontSize(fontSmall).TextColor(t.TextMuted).Width(110)
			components.Switch(c, &a.settings.smtpDraft.Enabled, "启用邮件通知",
				components.SwitchOptions{HideLabel: true, Compact: true})
		})
		settingsField(c, "SMTP 服务器", &a.settings.smtpDraft.Host, "如 smtp.qq.com", false, "")
		settingsField(c, "端口", &a.settings.smtpPortDraft, "465 或 587", false,
			"465 = 隐式 TLS；其余端口走 STARTTLS")
		settingsField(c, "账号", &a.settings.smtpDraft.User, "通常是完整邮箱地址", false, "")
		settingsField(c, "密码/授权码", &a.settings.smtpDraft.Password,
			"当前："+maskKey(a.settings.smtpDraft.Password)+"（框内即最终值）", true,
			"QQ / 163 等邮箱通常用「授权码」而非登录密码")
		settingsField(c, "发件人", &a.settings.smtpDraft.From, "留空则使用账号作为发件人", false, "")
		settingsField(c, "通知收件人", &a.settings.smtpDraft.NotifyTo,
			"留空则发给自己（发件人地址）", false,
			"定时任务开启「邮件通知」后，运行结果发送到该地址")
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if btn := components.Button(c, "保存邮件配置", components.ButtonPrimary); btn.Clicked() {
				a.saveSMTP()
			}
			components.Text(c, "测试收件人").FontSize(fontCaption).TextColor(t.TextMuted)
			components.TextBox(c, &a.settings.smtpTestTo, components.TextBoxOptions{}).
				Placeholder("me@example.com").Width(200)
			// 发信是网络 IO（可能阻塞数秒）：后台执行，进行中禁用按钮。
			testLabel := "发送测试邮件"
			if a.settings.smtpTesting {
				testLabel = "发送中…"
			}
			if btn := components.Button(c, testLabel, components.ButtonOutline).Disabled(a.settings.smtpTesting); btn.Clicked() {
				a.testSMTP()
			}
		})
		statusLine(c, a.settings.smtpStatus, a.settings.smtpStatusOK, false)
	})
}

// sensitiveWordPanel 渲染敏感词检测面板：开关（用户输入命中即拦截）
// + 词库说明 + 保存回执。开关即时生效，无需重启。
// dictPath 为自定义词库的真实绝对路径（由后端数据根决定，可能已迁出工作区）。
func (a *chatApp) sensitiveWordPanel(c *ui.Context, dictPath string) {
	t := c.Theme()
	settingsCard(c, func() {
		components.Text(c, "敏感词检测").FontSize(fontBody).Bold()
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			components.Text(c, "启用").FontSize(fontSmall).TextColor(t.TextMuted).Width(110)
			components.Switch(c, &a.settings.swDraft, "启用敏感词检测",
				components.SwitchOptions{HideLabel: true, Compact: true})
		})
		settingsRow(c, "内置词库", "约 1.6 万条分类敏感词（go-swd，含色情低俗/涉政/暴恐/违禁等）")
		settingsRow(c, "自定义词库", dictPath)
		components.Text(c, "自定义词库一行一词（# 开头为注释），修改保存后自动热加载；"+
			"开启后用户输入命中敏感词即拦截返回，不会发送给模型。").
			FontSize(fontCaption).TextColor(t.TextMuted)
		if btn := components.Button(c, "保存", components.ButtonPrimary); btn.Clicked() {
			a.saveSensitiveWord()
		}
		statusLine(c, a.settings.swStatus, a.settings.swStatusOK, false)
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

// webSearchPanel 渲染联网搜索面板：后端选择、当前后端所需的 API Key、
// 结果数与保存回执。只展示所选后端的配置：DuckDuckGo 无 Key 输入，
// Brave / Tavily 只显示各自的 Key。保存后重启生效
// （web_search 工具在启动时用配置快照构造）。
func (a *chatApp) webSearchPanel(c *ui.Context) {
	t := c.Theme()
	draft := &a.settings.webSearchDraft
	settingsCard(c, func() {
		components.Text(c, "联网搜索").FontSize(fontBody).Bold()
		components.Text(c, "web_search 工具使用的搜索后端；DuckDuckGo 无需 Key，Brave/Tavily 需填写对应 API Key。").
			FontSize(fontCaption).TextColor(t.TextMuted)
		components.Text(c, "保存后重启应用生效。").
			FontSize(fontCaption).TextColor(t.TextMuted)

		ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
			components.Text(c, "后端").FontSize(fontSmall).TextColor(t.TextMuted).Width(110)
			components.NativeSelect(c, &draft.Provider, []components.NativeSelectOption[string]{
				{Value: "duckduckgo", Label: "DuckDuckGo（无需 Key）"},
				{Value: "brave", Label: "Brave"},
				{Value: "tavily", Label: "Tavily"},
			}).Trigger.Label("搜索后端")
		})
		// 只渲染当前后端需要的 Key；切回其它后端时草稿里的旧 Key 仍保留。
		switch draft.Provider {
		case "brave":
			settingsField(c, "Brave Key", &draft.BraveAPIKey,
				"当前："+maskKey(draft.BraveAPIKey), true,
				"Brave Search 的 X-Subscription-Token")
		case "tavily":
			settingsField(c, "Tavily Key", &draft.TavilyAPIKey,
				"当前："+maskKey(draft.TavilyAPIKey), true,
				"Tavily 的 API Key")
		default:
			components.Text(c, "DuckDuckGo 无需 API Key。").
				FontSize(fontCaption).TextColor(t.TextMuted)
		}
		settingsField(c, "结果数", &a.settings.webSearchResultsDraft, "默认 5，范围 1-10", false,
			"单次返回的结果条数（上限 10）")
		if btn := components.Button(c, "保存联网搜索配置", components.ButtonPrimary); btn.Clicked() {
			a.saveWebSearch()
		}
		statusLine(c, a.settings.wsStatus, a.settings.wsStatusOK, false)
	})
}

// webSearchResults 校验结果数草稿：空 = 默认 5，非数字或不在 1-10 就地报错，
// 避免后端 normalizeWebSearch 静默钳制后用户以为原值已保存。
func (a *chatApp) webSearchResults() (int, error) {
	s := strings.TrimSpace(a.settings.webSearchResultsDraft)
	if s == "" {
		return 5, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > 10 {
		return 0, fmt.Errorf("结果数必须是 1-10 的数字，当前为 %q", a.settings.webSearchResultsDraft)
	}
	return n, nil
}

// saveWebSearch 校验并保存联网搜索配置，回读比对给出成功/失败回执。
// 选择 Brave/Tavily 但未填 Key 时允许保存（后端工具缺 Key 时才报错），仅追加提示。
func (a *chatApp) saveWebSearch() {
	a.settings.cfg = nil // 保存必然改配置：快照缓存失效
	results, err := a.webSearchResults()
	if err != nil {
		setStatus(&a.settings.wsStatus, &a.settings.wsStatusOK, "保存失败："+err.Error(), false)
		return
	}
	cfg := a.settings.webSearchDraft
	cfg.BraveAPIKey = strings.TrimSpace(cfg.BraveAPIKey)   // 与后端 normalize 对齐，避免回读比对误判
	cfg.TavilyAPIKey = strings.TrimSpace(cfg.TavilyAPIKey) // 同上
	cfg.MaxResults = results
	if err := a.backend.SetWebSearch(cfg); err != nil {
		setStatus(&a.settings.wsStatus, &a.settings.wsStatusOK, "保存失败："+err.Error(), false)
		return
	}
	// backend.WebSearchConfig 全字段可比较：整结构比对，新增字段不会漏比较。
	if after := a.backend.Config().WebSearch; after != cfg {
		setStatus(&a.settings.wsStatus, &a.settings.wsStatusOK, "保存未生效：请检查配置文件是否可写", false)
		return
	}
	msg := "已保存联网搜索配置（重启后生效）"
	if !webSearchKeyPresent(cfg) {
		msg += "；当前后端未填对应 API Key，搜索时会报错"
	}
	setStatus(&a.settings.wsStatus, &a.settings.wsStatusOK, msg, true)
	a.refreshCfgPanel("webSearch")
}

// webSearchKeyPresent 判断当前后端所需的 API Key 是否已填写：
// DuckDuckGo 无需 Key，Brave/Tavily 各自检查对应字段。
func webSearchKeyPresent(c backend.WebSearchConfig) bool {
	switch c.Provider {
	case "brave":
		return strings.TrimSpace(c.BraveAPIKey) != ""
	case "tavily":
		return strings.TrimSpace(c.TavilyAPIKey) != ""
	default:
		return true
	}
}

// permissionsPanel 渲染权限审批面板：工具调用审批（默认模式 + 按工具模式）与工作区边界审批。
// 两组独立可叠加：工具设为「无需审批」时，越界访问仍按边界模式确认。
// 修改即时保存，下一次工具调用按新值判定；可配置工具含内置工具与 MCP 工具。
func (a *chatApp) permissionsPanel(c *ui.Context) {
	t := c.Theme()
	sel := &a.settings.permSel
	settingsCard(c, func() {
		components.Text(c, "权限审批").FontSize(fontBody).Bold()
		components.Text(c, "每次审批：每次调用都确认；本会话审批：当前会话内同一操作确认一次；无需审批：直接放行。").
			FontSize(fontCaption).TextColor(t.TextMuted)
		components.Text(c, "定时任务无人值守，无法弹窗确认，只能执行「无需审批」的工具。").
			FontSize(fontCaption).TextColor(t.TextMuted)

		components.Text(c, "工具调用审批").FontSize(fontCaption).Bold()
		components.Text(c, "决定调用某个工具本身是否需要确认。").
			FontSize(fontCaption).TextColor(t.TextMuted)
		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
			components.Text(c, "默认审批").FontSize(fontSmall).TextColor(t.TextMuted).Width(110)
			permissionSelect(c, sel.ptr(backend.PermissionTargetDefault, a.settings.perm.Default), false).
				Trigger.Label("默认审批")
			components.Text(c, "未单独设置的工具").FontSize(fontCaption).TextColor(t.TextMuted)
		})
		for _, name := range a.settings.perm.ToolNames {
			ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
				components.Text(c, name).FontSize(fontSmall).Grow(1)
				permissionSelect(c, sel.ptr(name, a.settings.perm.Tools[name]), true).
					Trigger.Label(name + " 审批")
			})
			a.commitPermission(name)
		}
		a.commitPermission(backend.PermissionTargetDefault)

		components.Text(c, "工作区边界审批").FontSize(fontCaption).Bold()
		components.Text(c, "访问工作区外路径时叠加的一道闸门，与上面的工具审批叠加：工具即使「无需审批」，越界访问仍按此模式确认。").
			FontSize(fontCaption).TextColor(t.TextMuted)
		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
			components.Text(c, "越过工作区").FontSize(fontSmall).TextColor(t.TextMuted).Width(110)
			permissionSelect(c, sel.ptr(backend.PermissionTargetOutsideWorkspace, a.settings.perm.OutsideWorkspace), false).
				Trigger.Label("越过工作区")
			components.Text(c, "读写、拷贝、重定向到工作区外路径").FontSize(fontCaption).TextColor(t.TextMuted)
		})
		a.commitPermission(backend.PermissionTargetOutsideWorkspace)

		statusLine(c, a.settings.permStatus, a.settings.permStatusOK, false)
	})
}

// permissionSelect 渲染审批模式下拉：inherit 为 true 时多一项「跟随默认」（值为空）。
func permissionSelect(c *ui.Context, value *string, inherit bool) *components.NativeSelectParts {
	options := []components.NativeSelectOption[string]{}
	if inherit {
		options = append(options, components.NativeSelectOption[string]{Value: "", Label: "跟随默认"})
	}
	options = append(options,
		components.NativeSelectOption[string]{Value: backend.PermissionModeAsk, Label: "每次审批"},
		components.NativeSelectOption[string]{Value: backend.PermissionModeSession, Label: "本会话审批"},
		components.NativeSelectOption[string]{Value: backend.PermissionModeAllow, Label: "无需审批"},
	)
	return components.NativeSelect(c, value, options)
}

// commitPermission 提交一个审批对象的模式变化，失败时就地给出回执。
func (a *chatApp) commitPermission(target string) {
	changed, err := a.settings.permSel.commit(target, func(mode string) error {
		return a.backend.SetPermissionMode(target, mode)
	})
	switch {
	case err != nil:
		setStatus(&a.settings.permStatus, &a.settings.permStatusOK, "保存失败："+err.Error(), false)
	case changed:
		setStatus(&a.settings.permStatus, &a.settings.permStatusOK, "已保存并写入配置文件，下一次工具调用生效", true)
	}
}

// permSelectValues 把审批配置快照转成下拉绑定值：两个全局对象 + 每个可配置工具
// （未单独配置的工具值为空，即跟随默认）。
func permSelectValues(p backend.PermissionSettings) map[string]string {
	on := make(map[string]string, len(p.ToolNames)+2)
	on[backend.PermissionTargetDefault] = p.Default
	on[backend.PermissionTargetOutsideWorkspace] = p.OutsideWorkspace
	for _, name := range p.ToolNames {
		on[name] = p.Tools[name]
	}
	return on
}

// envPanel 渲染环境信息与日志导出面板。
func (a *chatApp) envPanel(c *ui.Context, cfg backend.ConfigInfo) {
	t := c.Theme()
	settingsCard(c, func() {
		settingsRow(c, "当前模型", cfg.ActiveModel)
		settingsRow(c, "工作目录", cfg.WorkDir)
		settingsRow(c, "配置文件", cfg.ConfigPath)
		settingsRow(c, "版本", cfg.Version)
		settingsRow(c, "Go 版本", cfg.GoVersion)

		// 日志导出：打包日志文件夹（slog 落盘日志）为 zip；
		// 压缩是磁盘 IO：后台执行，进行中禁用按钮。
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			exportLabel := "导出日志"
			if a.settings.exporting {
				exportLabel = "导出中…"
			}
			if btn := components.Button(c, exportLabel, components.ButtonOutline).Disabled(a.settings.exporting); btn.Clicked() {
				a.exportLogs()
			}
			if a.settings.diagPath != "" {
				components.Text(c, "已导出："+a.settings.diagPath).FontSize(fontCaption).Selectable().
					TextColor(t.TextMuted).Grow(1)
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

// validateModelDraft 在提交前做本地校验，避免非法列表导致半截写入：
// 名称非空唯一、BaseURL / APIKey 必填（后端同样校验，前端先拦、错误文案指明具体模型）。
func (a *chatApp) validateModelDraft() string {
	rows := a.settings.draft.models
	if len(rows) == 0 {
		return "至少保留一个模型"
	}
	seen := make(map[string]bool, len(rows))
	for _, r := range rows {
		name := strings.TrimSpace(r.name)
		if name == "" {
			return "模型名称不能为空"
		}
		if seen[name] {
			return "模型名称重复：" + name
		}
		seen[name] = true
		// API 地址可选：不填默认 OpenAI 官方地址。
		if strings.TrimSpace(r.apiKey) == "" {
			return "模型 " + name + " 缺少 API Key"
		}
	}
	if !hasCurrentRow(rows) {
		return "请指定一个当前模型"
	}
	return ""
}

// saveConfig 提交模型列表，校验写盘错误并回读比对。
// 后端 setter 返回真实写盘错误（内存可能已生效但配置文件没写成功），
// 叠加 Config() 回读比对，给用户明确的成功/失败回执。
func (a *chatApp) saveConfig() {
	a.settings.cfg = nil // 保存必然改配置：快照缓存失效
	if reason := a.validateModelDraft(); reason != "" {
		setStatus(&a.settings.status, &a.settings.statusOK, "保存失败："+reason, false)
		return
	}

	wantActive := a.currentDraftName()
	models := make([]backend.ModelEntry, 0, len(a.settings.draft.models))
	for _, r := range a.settings.draft.models {
		models = append(models, backend.ModelEntry{
			Name: strings.TrimSpace(r.name), BaseURL: r.baseURL, APIKey: r.apiKey,
		})
	}

	if err := a.backend.SaveModels(models, wantActive); err != nil {
		setStatus(&a.settings.status, &a.settings.statusOK, "保存失败："+err.Error()+"（本进程内已生效，重启会丢失）", false)
		a.refreshCfgPanel("models")
		return
	}

	after := a.backend.Config()
	matched := after.ActiveModel == wantActive && len(after.Models) == len(models)
	if matched {
		for i := range models {
			if after.Models[i].Name != models[i].Name ||
				after.Models[i].BaseURL != models[i].BaseURL ||
				after.Models[i].APIKey != models[i].APIKey {
				matched = false
				break
			}
		}
	}
	if !matched {
		setStatus(&a.settings.status, &a.settings.statusOK, "保存未生效：请检查配置文件是否可写", false)
	} else {
		setStatus(&a.settings.status, &a.settings.statusOK, "已保存并写入配置文件，下一回合完全生效", true)
	}
	// 回读不匹配只代表写盘失败：内存配置已生效，选择器仍需即时跟上
	// 实际生效的列表与选中项，与其他失败路径对齐。
	a.syncConfigNow()
	a.refreshCfgPanel("models")
}

// smtpDraftConfig 把设置页草稿转成后端配置：端口空 = 465（隐式 TLS 默认）。
// 非法端口（非数字 / 越界）就地报错，避免笔误把邮件发往错误端口。
func (a *chatApp) smtpDraftConfig() (backend.SMTPConfig, error) {
	cfg := a.settings.smtpDraft
	// 与后端 SetSMTP 的规范化对齐：不去空白会让保存后的回读比对误报「未生效」。
	cfg.NotifyTo = strings.TrimSpace(cfg.NotifyTo)
	s := strings.TrimSpace(a.settings.smtpPortDraft)
	if s == "" {
		cfg.Port = 465
		return cfg, nil
	}
	port, err := strconv.Atoi(s)
	if err != nil || port < 1 || port > 65535 {
		return backend.SMTPConfig{}, fmt.Errorf("端口必须是 1-65535 的数字，当前为 %q", a.settings.smtpPortDraft)
	}
	cfg.Port = port
	return cfg, nil
}

// saveSMTP 校验并保存 SMTP 配置，回读比对给出成功/失败回执。
func (a *chatApp) saveSMTP() {
	a.settings.cfg = nil // 保存必然改配置：快照缓存失效
	cfg, err := a.smtpDraftConfig()
	if err != nil {
		setStatus(&a.settings.smtpStatus, &a.settings.smtpStatusOK, "保存失败："+err.Error(), false)
		return
	}
	if cfg.Enabled {
		if strings.TrimSpace(cfg.Host) == "" || strings.TrimSpace(cfg.User) == "" || cfg.Password == "" {
			setStatus(&a.settings.smtpStatus, &a.settings.smtpStatusOK, "保存失败：启用时必须填写服务器、账号和密码", false)
			return
		}
	}
	if err := a.backend.SetSMTP(cfg); err != nil {
		setStatus(&a.settings.smtpStatus, &a.settings.smtpStatusOK, "保存失败："+err.Error()+"（本进程内已生效，重启会丢失）", false)
		return
	}
	// Config 全部字段可比较：整结构比对，backend.SMTPConfig 新增字段不会漏比较。
	if after := a.backend.Config().SMTP; after != cfg {
		setStatus(&a.settings.smtpStatus, &a.settings.smtpStatusOK, "保存未生效：请检查配置文件是否可写", false)
		return
	}
	setStatus(&a.settings.smtpStatus, &a.settings.smtpStatusOK, "已保存邮件配置", true)
	a.refreshCfgPanel("smtp")
}

// exportLogs 导出运行日志为 zip。压缩是磁盘 IO：后台执行、完成后回主线程
// 展示路径；进行中禁用按钮防重复点击。窗口未就绪（测试路径）时同步执行。
func (a *chatApp) exportLogs() {
	if a.settings.exporting {
		return
	}
	a.settings.exporting = true
	var path string
	runAsync(a, "ui.exportLogs", func() {
		path = a.backend.ExportLogs()
	}, func() {
		a.settings.exporting = false
		a.settings.diagPath = path
	})
}

// smtpTestResult 记录测试发信结果回执（主线程）。
func (a *chatApp) smtpTestResult(err error, to string) {
	if err != nil {
		setStatus(&a.settings.smtpStatus, &a.settings.smtpStatusOK, "测试失败："+err.Error(), false)
		return
	}
	setStatus(&a.settings.smtpStatus, &a.settings.smtpStatusOK, "测试邮件已发送："+to, true)
}

// testSMTP 用当前草稿（不必先保存）向指定收件人发一封测试邮件。
// 发信是网络 IO（可能阻塞数秒）：后台执行、进行中禁用按钮；
// 窗口未就绪（测试路径）时同步执行。
func (a *chatApp) testSMTP() {
	to := strings.TrimSpace(a.settings.smtpTestTo)
	if to == "" {
		setStatus(&a.settings.smtpStatus, &a.settings.smtpStatusOK, "测试失败：请先填写测试收件人", false)
		return
	}
	cfg, err := a.smtpDraftConfig()
	if err != nil {
		setStatus(&a.settings.smtpStatus, &a.settings.smtpStatusOK, "测试失败："+err.Error(), false)
		return
	}
	if a.settings.smtpTesting {
		return
	}
	a.settings.smtpTesting = true
	runAsync(a, "ui.smtpTest", func() {
		err = a.backend.TestSMTP(cfg, to)
	}, func() {
		a.settings.smtpTesting = false
		a.smtpTestResult(err, to)
	})
}
