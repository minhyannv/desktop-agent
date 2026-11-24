// Package mailer 提供定时任务邮件通知所需的 SMTP 发信能力。
// 仅用 Go 标准库（net/smtp、crypto/tls、mime），不引入第三方依赖。
package mailer

import (
	"crypto/tls"
	"fmt"
	"mime"
	"net"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

// Config 是 SMTP 发信配置（持久化于 ~/.desktop-agent/config.json 的 smtp 段）。
type Config struct {
	Enabled  bool   `json:"enabled"`
	Host     string `json:"host"`     // SMTP 服务器，如 smtp.qq.com
	Port     int    `json:"port"`     // 端口：465 走隐式 TLS，其余走 STARTTLS
	User     string `json:"user"`     // 登录账号（通常是完整邮箱）
	Password string `json:"password"` // 登录密码 / 授权码
	From     string `json:"from"`     // 发件人邮箱（留空时回退到 User）
}

// EnabledConfigured 报告配置是否可用于发信（显式启用 + 服务器/端口/账号/密码齐备）。
func (c Config) EnabledConfigured() bool {
	return c.Enabled && strings.TrimSpace(c.Host) != "" &&
		strings.TrimSpace(c.User) != "" && c.Password != "" && c.Port > 0
}

// FromAddress 返回实际发件人地址：From 为空时回退到登录账号。
func (c Config) FromAddress() string {
	if f := strings.TrimSpace(c.From); f != "" {
		return f
	}
	return strings.TrimSpace(c.User)
}

// Sender 是发信接口：CronRunner 依赖此接口而非具体实现，便于测试注入桩。
type Sender interface {
	Send(to, subject, body string) error
}

// SMTPMailer 是基于 SMTP 的 Sender 实现。
type SMTPMailer struct {
	cfg Config
}

// New 构造一个 SMTP 发信器。
func New(cfg Config) *SMTPMailer { return &SMTPMailer{cfg: cfg} }

// Config 返回当前配置的副本（供调用方判断是否已配置完整）。
func (m *SMTPMailer) Config() Config { return m.cfg }

// sendTimeout 单次发信全链路超时：连接、TLS 握手、全部 SMTP 往返共用一个
// 总额度。SMTP 服务器挂起时若无 deadline，cron 执行 goroutine 会被永久
// 阻塞并锁死该任务的执行锁。
const sendTimeout = 30 * time.Second

// dialTimeout TCP 连接建立超时。
const dialTimeout = 15 * time.Second

// Send 向 to 发送一封纯文本邮件。subject 含非 ASCII 时按 RFC 2047 编码，
// 正文按 UTF-8 8bit 传输；未配置或缺失必填项时返回明确错误。
func (m *SMTPMailer) Send(to, subject, body string) error {
	c := m.cfg
	if !c.EnabledConfigured() {
		return fmt.Errorf("SMTP 未配置完整（需启用并填写服务器/端口/账号/密码）")
	}
	to = strings.TrimSpace(to)
	if to == "" {
		return fmt.Errorf("收件人为空")
	}
	// 拒绝 CRLF：to/from 直接拼进邮件头，含换行的地址可注入任意头
	//（如向第三方 BCC 抄送），属于头注入通道
	if err := validateAddr("收件人", to); err != nil {
		return err
	}
	from := c.FromAddress()
	if from == "" {
		return fmt.Errorf("发件人为空")
	}
	if err := validateAddr("发件人", from); err != nil {
		return err
	}

	addr := net.JoinHostPort(strings.TrimSpace(c.Host), strconv.Itoa(c.Port))
	auth := smtp.PlainAuth("", strings.TrimSpace(c.User), c.Password, strings.TrimSpace(c.Host))

	client, err := m.dial(addr)
	if err != nil {
		return fmt.Errorf("连接 SMTP 服务器失败：%w", err)
	}
	defer func() { _ = client.Quit() }()

	// 465 之外的端口走 STARTTLS（服务器声明支持才升级）；PlainAuth 要求加密通道。
	if c.Port != 465 {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(&tls.Config{ServerName: strings.TrimSpace(c.Host), MinVersion: tls.VersionTLS12}); err != nil {
				return fmt.Errorf("STARTTLS 升级失败：%w", err)
			}
		}
	}
	if err := client.Auth(auth); err != nil {
		return fmt.Errorf("SMTP 认证失败：%w", err)
	}
	if err := client.Mail(from); err != nil {
		return fmt.Errorf("设置发件人失败：%w", err)
	}
	if err := client.Rcpt(to); err != nil {
		return fmt.Errorf("设置收件人失败：%w", err)
	}
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("打开邮件数据通道失败：%w", err)
	}
	msg := buildMessage(from, to, subject, body)
	if _, err := w.Write([]byte(msg)); err != nil {
		_ = w.Close()
		return fmt.Errorf("写入邮件失败：%w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("提交邮件失败：%w", err)
	}
	return nil
}

// dial 按端口选择连接方式：465 隐式 TLS，其余明文连接（随后 STARTTLS）。
// 统一先拨号并设 deadline：TCP 与 TLS 握手挂起都会按超时失败
// （tls.Dial 内部无超时，显式 DialTimeout + tls.Client 补齐）；
// 连接建立后所有 SMTP 往返共用剩余额度（STARTTLS 在同一 conn 上
// 升级，deadline 随之保留），服务器挂起时按超时失败而非永久阻塞。
func (m *SMTPMailer) dial(addr string) (*smtp.Client, error) {
	host := strings.TrimSpace(m.cfg.Host)
	raw, err := net.DialTimeout("tcp", addr, dialTimeout)
	if err != nil {
		return nil, err
	}
	_ = raw.SetDeadline(time.Now().Add(sendTimeout))
	if m.cfg.Port == 465 {
		conn := tls.Client(raw, &tls.Config{
			ServerName: host,
			MinVersion: tls.VersionTLS12,
		})
		if err := conn.Handshake(); err != nil {
			_ = raw.Close()
			return nil, err
		}
		return smtp.NewClient(conn, host)
	}
	return smtp.NewClient(raw, host)
}

// validateAddr 拒绝包含回车/换行的地址：地址直接拼进邮件头
// （buildMessage）与协议参数，含 CRLF 的值可注入任意邮件头。
func validateAddr(role, addr string) error {
	if strings.ContainsAny(addr, "\r\n") {
		return fmt.Errorf("%s 地址含非法换行符", role)
	}
	return nil
}

// buildMessage 组装 RFC 5322 纯文本邮件报文。subject 非 ASCII 时按 RFC 2047 Q 编码。
func buildMessage(from, to, subject, body string) string {
	encodedSubject := mime.QEncoding.Encode("UTF-8", subject)
	var b strings.Builder
	b.WriteString("From: " + from + "\r\n")
	b.WriteString("To: " + to + "\r\n")
	b.WriteString("Subject: " + encodedSubject + "\r\n")
	b.WriteString("Date: " + time.Now().Format(time.RFC1123Z) + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	b.WriteString("Content-Transfer-Encoding: 8bit\r\n")
	b.WriteString("\r\n")
	b.WriteString(strings.ReplaceAll(body, "\n", "\r\n"))
	b.WriteString("\r\n")
	return b.String()
}
