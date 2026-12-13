package mailer

import (
	"strings"
	"testing"

	"desktop-agent/backend/config"
)

func TestBuildMessageHeaders(t *testing.T) {
	msg := buildMessage("bot@example.com", "me@example.com", "定时任务完成", "第一行\n第二行")
	for _, want := range []string{
		"From: bot@example.com\r\n",
		"To: me@example.com\r\n",
		"MIME-Version: 1.0\r\n",
		"Content-Type: text/plain; charset=UTF-8\r\n",
		"第一行\r\n第二行",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("报文缺少 %q；msg=%q", want, msg)
		}
	}
	// 中文主题必须 RFC 2047 编码，不能裸写（部分 SMTP 服务器会拒收非 ASCII 头）。
	if strings.Contains(msg, "Subject: 定时任务完成\r\n") {
		t.Errorf("主题未做 RFC 2047 编码")
	}
	if !strings.Contains(strings.ToUpper(msg), "SUBJECT: =?UTF-8?Q?") {
		t.Errorf("主题缺少 RFC 2047 Q 编码前缀；msg=%q", msg)
	}
	// 头与正文之间必须有空行分隔。
	if !strings.Contains(msg, "\r\n\r\n") {
		t.Errorf("缺少头/正文分隔空行")
	}
}

func TestSendWithoutConfigReturnsError(t *testing.T) {
	m := New(config.SMTPConfig{})
	if err := m.Send("to@example.com", "s", "b"); err == nil {
		t.Errorf("未配置时 Send 应返回错误")
	}
	if err := New(config.SMTPConfig{Enabled: true, Host: "h", Port: 465, User: "u", Password: "p"}).
		Send("", "s", "b"); err == nil {
		t.Errorf("空收件人应返回错误")
	}
}
