package frontend

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"

	"desktop-agent/backend"
)

// smtpPanel 渲染 SMTP 邮件发送面板：为 send_email 工具提供发信账号，
// 独立于模型配置单独保存；不会自动发送定时任务结果邮件。
// 是否允许调用 send_email 由「工具」页的内置工具开关与审批控制，这里不再重复设启用开关。
func (a *chatApp) smtpPanel(c *ui.Context) {
	t := c.Theme()
	settingsCard(c, func() {
		components.Text(c, trText("邮件发送")).FontSize(fontBody).Bold()
		components.Text(c, trText("供 Agent（含定时任务与子代理）通过 send_email 发信；不会自动发送通知。")).
			FontSize(fontCaption).TextColor(t.TextMuted)
		components.Text(c, trText("是否可用由「工具」页的 send_email 开关控制；全部字段留空保存可清除配置。")).
			FontSize(fontCaption).TextColor(t.TextMuted)
		settingsField(c, trText("SMTP 服务器"), &a.settings.smtpDraft.Host, trText("如 smtp.qq.com"), false, "")
		settingsField(c, trText("端口"), &a.settings.smtpPortDraft, trText("465 或 587"), false,
			trText("465 = 隐式 TLS；其余端口走 STARTTLS"))
		settingsField(c, trText("账号"), &a.settings.smtpDraft.User, trText("通常是完整邮箱地址"), false, "")
		settingsField(c, trText("密码/授权码"), &a.settings.smtpDraft.Password,
			trText("当前：")+maskKey(a.settings.smtpDraft.Password)+trText("（框内即最终值）"), true,
			trText("QQ / 163 等邮箱通常用「授权码」而非登录密码"))
		settingsField(c, trText("发件人"), &a.settings.smtpDraft.From, trText("留空则使用账号作为发件人"), false, "")
		settingsField(c, trText("测试收件人"), &a.settings.smtpTestTo, "me@example.com", false,
			trText("填写后点「发送测试邮件」验证当前草稿，不必先保存"))
		settingsActionRow(c, a.settings.smtpStatus, a.settings.smtpStatusOK, func() {
			// 发信是网络 IO（可能阻塞数秒）：后台执行，进行中禁用按钮。
			testLabel := trText("发送测试邮件")
			if a.settings.smtpTesting {
				testLabel = trText("发送中…")
			}
			if btn := components.Button(c, testLabel, components.ButtonOutline).Disabled(a.settings.smtpTesting); btn.Clicked() {
				a.testSMTP()
			}
			if btn := components.Button(c, trText("保存"), components.ButtonPrimary); btn.Clicked() {
				a.saveSMTP()
			}
		})
	})
}

// smtpDraftConfig 把设置页草稿转成后端配置：端口空 = 465（隐式 TLS 默认）。
// 非法端口（非数字 / 越界）就地报错，避免笔误把邮件发往错误端口。
func (a *chatApp) smtpDraftConfig() (backend.SMTPConfig, error) {
	cfg := a.settings.smtpDraft
	s := strings.TrimSpace(a.settings.smtpPortDraft)
	if s == "" {
		cfg.Port = 465
		return cfg, nil
	}
	port, err := strconv.Atoi(s)
	if err != nil || port < 1 || port > 65535 {
		return backend.SMTPConfig{}, fmt.Errorf(trText("端口必须是 1-65535 的数字，当前为 %q"), a.settings.smtpPortDraft)
	}
	cfg.Port = port
	return cfg, nil
}

// saveSMTP 校验并保存 SMTP 配置，回读比对给出成功/失败回执。
func (a *chatApp) saveSMTP() {
	a.settings.cfg = nil // 保存必然改配置：快照缓存失效
	cfg, err := a.smtpDraftConfig()
	if err != nil {
		setStatus(&a.settings.smtpStatus, &a.settings.smtpStatusOK, trText("保存失败：")+err.Error(), false)
		return
	}
	// 填写了部分字段时必须补全服务器/账号/密码；全部留空表示清除配置。
	host, user, password := strings.TrimSpace(cfg.Host), strings.TrimSpace(cfg.User), strings.TrimSpace(cfg.Password)
	if host != "" || user != "" || password != "" {
		if host == "" || user == "" || password == "" {
			setStatus(&a.settings.smtpStatus, &a.settings.smtpStatusOK,
				trText("保存失败：请填写完整的 SMTP 服务器、账号和密码（全部留空保存可清除配置）"), false)
			return
		}
	}
	if err := a.backend.SetSMTP(cfg); err != nil {
		setStatus(&a.settings.smtpStatus, &a.settings.smtpStatusOK, trText("保存失败：")+err.Error()+trText("（本进程内已生效，重启会丢失）"), false)
		return
	}
	// Config 全部字段可比较：整结构比对，backend.SMTPConfig 新增字段不会漏比较。
	if after := a.backend.Config().SMTP; after != cfg {
		setStatus(&a.settings.smtpStatus, &a.settings.smtpStatusOK, trText("保存未生效：请检查配置文件是否可写"), false)
		return
	}
	setStatus(&a.settings.smtpStatus, &a.settings.smtpStatusOK, trText("已保存邮件配置"), true)
	a.refreshCfgPanel("smtp")
}

// smtpTestResult 记录测试发信结果回执（主线程）。
func (a *chatApp) smtpTestResult(err error, to string) {
	if err != nil {
		setStatus(&a.settings.smtpStatus, &a.settings.smtpStatusOK, trText("测试失败：")+err.Error(), false)
		return
	}
	setStatus(&a.settings.smtpStatus, &a.settings.smtpStatusOK, trText("测试邮件已发送：")+to, true)
}

// testSMTP 用当前草稿（不必先保存）向指定收件人发一封测试邮件。
// 发信是网络 IO（可能阻塞数秒）：后台执行、进行中禁用按钮；
// 窗口未就绪（测试路径）时同步执行。
func (a *chatApp) testSMTP() {
	to := strings.TrimSpace(a.settings.smtpTestTo)
	if to == "" {
		setStatus(&a.settings.smtpStatus, &a.settings.smtpStatusOK, trText("测试失败：请先填写测试收件人"), false)
		return
	}
	cfg, err := a.smtpDraftConfig()
	if err != nil {
		setStatus(&a.settings.smtpStatus, &a.settings.smtpStatusOK, trText("测试失败：")+err.Error(), false)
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
