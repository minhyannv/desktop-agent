package frontend

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"

	"desktop-agent/backend"
)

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
