// view_settings.go：设置面板 —— 多模型列表 / SMTP 邮件通知 / 日志导出。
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
	if len(key) <= 10 {
		return "••••••"
	}
	return key[:4] + " •••••• " + key[len(key)-4:]
}

// settingsField 渲染设置面板一行「标签 + 输入框」：
// secret 时密码框；tip 非空时挂悬浮提示（把长说明从正文收进来）。
func settingsField(c *ui.Context, label string, value *string, placeholder string, secret bool, tip string) {
	t := c.Theme()
	ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
		components.Text(c, label).FontSize(13).TextColor(t.TextMuted).Width(110)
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
		components.Text(c, label).FontSize(13).TextColor(t.TextMuted).Width(110)
		components.Text(c, value).Selectable().Grow(1)
	})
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
	txt := components.Text(c, text).FontSize(12).TextColor(color)
	if grow {
		txt.Grow(1)
	}
}

// settingsView 渲染设置：可增删改的模型列表（BaseURL / APIKey 每模型独立必填）、
// SMTP 邮件通知、环境信息与日志导出。
// 模型列表一次性提交并回读校验；输入框左下角的选择器负责即时切换。
// 三个面板各自独立成函数（modelsPanel / smtpPanel / envPanel），此处只做装配。
func (a *chatApp) settingsView(c *ui.Context) {
	t := c.Theme()
	// 配置快照缓存：设置页常驻时避免每帧重建大快照；保存/切模型后失效重建
	if a.settings.cfg == nil {
		cfg := a.backend.Config()
		a.settings.cfg = &cfg
	}
	cfg := *a.settings.cfg

	// 首次进入或保存后：从后端配置初始化编辑草稿（含完整密钥，界面掩码显示）
	if !a.settings.loaded {
		a.initCfgDraft(cfg)
	}

	ui.Column(c).Fill().AlignItems(ui.Center).Children(func() {
		components.ScrollView(c, components.ScrollViewOptions{}).
			MaxWidth(pageWidth).Fill().Padding(28, 0, 24, 0).Gap(24).Children(func() {
			pageHeader(c, "设置", "模型、邮件、敏感词与快捷键", nil)

			// 回合进行中：新模型从下一回合起生效（Agent 在回合开头绑定模型与客户端）
			if a.runningNow() {
				components.Text(c, "回合进行中：保存的配置下一回合生效").
					FontSize(12).TextColor(t.Warning)
			}

			a.modelsPanel(c)
			a.smtpPanel(c)
			a.sensitiveWordPanel(c)
			a.envPanel(c, cfg)
			a.shortcutsPanel(c)
		})
	})
}

// modelsPanel 渲染模型列表面板：逐行编辑（名称/地址/密钥）、设为当前、删除
// 与添加，以及保存/重置操作行与回执。
// 列表编辑动作延迟到面板渲染结束后执行，避免在遍历切片时增删元素。
func (a *chatApp) modelsPanel(c *ui.Context) {
	t := c.Theme()
	pendingAdd, pendingRemove, pendingCurrent := false, -1, -1

	ui.Box(c).Padding(16, 20).Radius(12).Background(t.Surface).Gap(10).Children(func() {
		components.Text(c, fmt.Sprintf("可切换模型（%d）", len(a.settings.draft.models))).FontSize(14).Bold()
		components.Text(c, "API 地址与密钥须为 OpenAI API 兼容格式").FontSize(12).TextColor(t.TextMuted)

		for i := range a.settings.draft.models {
			i := i
			r := &a.settings.draft.models[i]
			ui.Box(c).FillWidth().Padding(12, 14).Radius(10).Border(1, t.Border).Gap(6).Children(func() {
				ui.Row(c).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
					components.Text(c, "名称").FontSize(12).TextColor(t.TextMuted).Width(40)
					components.TextBox(c, &r.name, components.TextBoxOptions{}).
						Placeholder("模型 ID").Width(190)
					components.Text(c, "地址").FontSize(12).TextColor(t.TextMuted).Width(30)
					components.TextBox(c, &r.baseURL, components.TextBoxOptions{}).
						Placeholder("不填默认 OpenAI 官方地址").Grow(1)
					components.Text(c, "密钥").FontSize(12).TextColor(t.TextMuted).Width(30)
					components.TextBox(c, &r.apiKey, components.TextBoxOptions{}).
						Placeholder("该模型的 API Key").Password().Grow(1)
				})
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					if r.current {
						components.Text(c, "● 当前模型").FontSize(12).TextColor(t.Accent)
					} else if btn := components.Button(c, "设为当前", components.ButtonGhost).
						Disabled(strings.TrimSpace(r.name) == ""); btn.Clicked() {
						// 名称未填时禁用：current 标记先行会让用户误以为设置成功，
						// 实际保存时才被「模型名称不能为空」拦下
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
			a.settings.status, a.settings.statusOK = "已恢复为当前生效配置", true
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
	ui.Box(c).Padding(16, 20).Radius(12).Background(t.Surface).Gap(10).Children(func() {
		components.Text(c, "邮件通知（SMTP）").FontSize(14).Bold()
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			components.Text(c, "启用").FontSize(13).TextColor(t.TextMuted).Width(110)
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
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if btn := components.Button(c, "保存邮件配置", components.ButtonPrimary); btn.Clicked() {
				a.saveSMTP()
			}
			components.Text(c, "测试收件人").FontSize(12).TextColor(t.TextMuted)
			components.TextBox(c, &a.settings.smtpTestTo, components.TextBoxOptions{}).
				Placeholder("me@example.com").Width(200)
			// 发信是网络 IO（可能阻塞数秒）：后台执行，进行中禁用按钮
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
func (a *chatApp) sensitiveWordPanel(c *ui.Context) {
	t := c.Theme()
	ui.Box(c).Padding(16, 20).Radius(12).Background(t.Surface).Gap(10).Children(func() {
		components.Text(c, "敏感词检测").FontSize(14).Bold()
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			components.Text(c, "启用").FontSize(13).TextColor(t.TextMuted).Width(110)
			components.Switch(c, &a.settings.swDraft, "启用敏感词检测",
				components.SwitchOptions{HideLabel: true, Compact: true})
		})
		settingsRow(c, "内置词库", "约 1.6 万条分类敏感词（go-swd，含色情低俗/涉政/暴恐/违禁等）")
		settingsRow(c, "自定义词库", "~/.desktop-agent/sensitive-words.txt")
		components.Text(c, "自定义词库一行一词（# 开头为注释），修改保存后自动热加载；"+
			"开启后用户输入命中敏感词即拦截返回，不会发送给模型。").
			FontSize(12).TextColor(t.TextMuted)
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
		a.settings.swStatus, a.settings.swStatusOK = "保存失败："+err.Error(), false
		return
	}
	a.settings.swStatus, a.settings.swStatusOK = "已保存（即时生效）", true
}

// envPanel 渲染环境信息与日志导出面板。
func (a *chatApp) envPanel(c *ui.Context, cfg backend.ConfigInfo) {
	t := c.Theme()
	ui.Box(c).Padding(16, 20).Radius(12).Background(t.Surface).Gap(10).Children(func() {
		settingsRow(c, "当前模型", cfg.ActiveModel)
		settingsRow(c, "工作目录", cfg.WorkDir)
		settingsRow(c, "配置文件", cfg.ConfigPath)
		settingsRow(c, "版本", cfg.Version)
		settingsRow(c, "Go 版本", cfg.GoVersion)

		// 日志导出：打包日志文件夹（slog 落盘日志）为 zip；
		// 压缩是磁盘 IO：后台执行，进行中禁用按钮
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			exportLabel := "导出日志"
			if a.settings.exporting {
				exportLabel = "导出中…"
			}
			if btn := components.Button(c, exportLabel, components.ButtonOutline).Disabled(a.settings.exporting); btn.Clicked() {
				a.exportLogs()
			}
			if a.settings.diagPath != "" {
				components.Text(c, "已导出："+a.settings.diagPath).FontSize(12).Selectable().
					TextColor(t.TextMuted).Grow(1)
			}
		})
	})
}

// shortcutsPanel 渲染全局快捷键说明面板（与 view 中注册的 OnShortcut 一致）。
func (a *chatApp) shortcutsPanel(c *ui.Context) {
	t := c.Theme()
	ui.Box(c).Padding(16, 20).Radius(12).Background(t.Surface).Gap(10).Children(func() {
		components.Text(c, "快捷键").FontSize(14).Bold()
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
		// API 地址可选：不填默认 OpenAI 官方地址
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
		a.settings.status, a.settings.statusOK = "保存失败："+reason, false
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
		a.settings.status, a.settings.statusOK = "保存失败："+err.Error()+"（本进程内已生效，重启会丢失）", false
		a.settings.loaded = false // 下一帧从后端重建草稿（以实际落盘值为准）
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
		a.settings.status, a.settings.statusOK = "保存未生效：请检查配置文件是否可写", false
	} else {
		a.settings.status, a.settings.statusOK = "已保存并写入配置文件，下一回合完全生效", true
	}
	// 回读不匹配只代表写盘失败：内存配置已生效，选择器仍需即时跟上
	// 实际生效的列表与选中项，与其他失败路径对齐。
	a.syncConfigNow()
	a.settings.loaded = false // 下一帧从后端重建草稿
}

// smtpDraftConfig 把设置页草稿转成后端配置：端口空 = 465（隐式 TLS 默认）。
// 非法端口（非数字 / 越界）就地报错，不再静默回退 465 ——
// 把 587 敲成 5877 这类笔误应当被指出，而不是悄悄发往错误端口。
func (a *chatApp) smtpDraftConfig() (backend.SMTPConfig, error) {
	cfg := a.settings.smtpDraft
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
		a.settings.smtpStatus, a.settings.smtpStatusOK = "保存失败："+err.Error(), false
		return
	}
	if cfg.Enabled {
		if strings.TrimSpace(cfg.Host) == "" || strings.TrimSpace(cfg.User) == "" || cfg.Password == "" {
			a.settings.smtpStatus, a.settings.smtpStatusOK = "保存失败：启用时必须填写服务器、账号和密码", false
			return
		}
	}
	if err := a.backend.SetSMTP(cfg); err != nil {
		a.settings.smtpStatus, a.settings.smtpStatusOK = "保存失败："+err.Error()+"（本进程内已生效，重启会丢失）", false
		return
	}
	// Config 全部字段可比较：整结构比对，backend.SMTPConfig 新增字段不会漏比较
	if after := a.backend.Config().SMTP; after != cfg {
		a.settings.smtpStatus, a.settings.smtpStatusOK = "保存未生效：请检查配置文件是否可写", false
		return
	}
	a.settings.smtpStatus, a.settings.smtpStatusOK = "已保存邮件配置", true
	a.settings.loaded = false // 下一帧从后端重建草稿（回显规范化后的值）
}

// exportLogs 导出运行日志为 zip。压缩是磁盘 IO：后台执行、完成后回主线程
// 展示路径；进行中禁用按钮防重复点击。窗口未就绪（测试路径）时同步执行。
func (a *chatApp) exportLogs() {
	if a.settings.exporting {
		return
	}
	if a.win == nil {
		a.settings.diagPath = a.backend.ExportLogs()
		return
	}
	a.settings.exporting = true
	go func() {
		path := a.backend.ExportLogs()
		a.win.Update(func() {
			a.settings.exporting = false
			a.settings.diagPath = path
		})
	}()
}

// smtpTestResult 记录测试发信结果回执（主线程）。
func (a *chatApp) smtpTestResult(err error, to string) {
	if err != nil {
		a.settings.smtpStatus, a.settings.smtpStatusOK = "测试失败："+err.Error(), false
		return
	}
	a.settings.smtpStatus, a.settings.smtpStatusOK = "测试邮件已发送："+to, true
}

// testSMTP 用当前草稿（不必先保存）向指定收件人发一封测试邮件。
// 发信是网络 IO（可能阻塞数秒）：后台执行、进行中禁用按钮；
// 窗口未就绪（测试路径）时同步执行。
func (a *chatApp) testSMTP() {
	to := strings.TrimSpace(a.settings.smtpTestTo)
	if to == "" {
		a.settings.smtpStatus, a.settings.smtpStatusOK = "测试失败：请先填写测试收件人", false
		return
	}
	cfg, err := a.smtpDraftConfig()
	if err != nil {
		a.settings.smtpStatus, a.settings.smtpStatusOK = "测试失败："+err.Error(), false
		return
	}
	if a.win == nil {
		a.smtpTestResult(a.backend.TestSMTP(cfg, to), to)
		return
	}
	if a.settings.smtpTesting {
		return
	}
	a.settings.smtpTesting = true
	go func() {
		err := a.backend.TestSMTP(cfg, to)
		a.win.Update(func() {
			a.settings.smtpTesting = false
			a.smtpTestResult(err, to)
		})
	}()
}
