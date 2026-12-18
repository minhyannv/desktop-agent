package mailer

import (
	"strings"
	"testing"

	"desktop-agent/backend/config"
)

// 地址含 CRLF 可在邮件头中注入任意字段（如 Bcc），必须在拨号前拒绝。
func TestSendRejectsHeaderInjectionAddresses(t *testing.T) {
	base := config.SMTPConfig{Enabled: true, Host: "smtp.invalid", Port: 465, User: "bot@example.com", Password: "pw"}
	cases := []struct {
		name string
		cfg  config.SMTPConfig
		to   string
	}{
		{"收件人含换行", base, "me@example.com\r\nBcc: victim@example.com"},
		{"收件人含 LF", base, "me@example.com\nBcc: victim@example.com"},
		{"发件人含换行", config.SMTPConfig{
			Enabled: true, Host: "smtp.invalid", Port: 465,
			User: "bot@example.com\r\nBcc: x@example.com", Password: "pw",
		}, "me@example.com"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := New(tc.cfg).Send(tc.to, "主题", "正文")
			if err == nil || !strings.Contains(err.Error(), "换行") {
				t.Fatalf("应拒绝含换行地址，got %v", err)
			}
		})
	}
}

func TestValidateAddr(t *testing.T) {
	if err := validateAddr("收件人", "me@example.com"); err != nil {
		t.Errorf("正常地址不应报错: %v", err)
	}
	for _, bad := range []string{"a@b\r", "a@b\n", "a@b\r\n"} {
		if err := validateAddr("收件人", bad); err == nil {
			t.Errorf("validateAddr(%q) 应报错", bad)
		}
	}
}

func TestImplicitTLSPort(t *testing.T) {
	if !implicitTLSPort(465) {
		t.Error("465 应走隐式 TLS")
	}
	for _, port := range []int{25, 587, 2525} {
		if implicitTLSPort(port) {
			t.Errorf("端口 %d 应走 STARTTLS 分支", port)
		}
	}
}
