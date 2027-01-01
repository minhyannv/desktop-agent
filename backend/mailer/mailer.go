package mailer

import (
	"crypto/tls"
	"mime"
	"net"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"desktop-agent/backend/config"
	"desktop-agent/backend/errcode"
)

// SMTPMailer 是基于 SMTP 的发信实现。
type SMTPMailer struct {
	cfg config.SMTPConfig
}

// New 构造一个 SMTP 发信器。
func New(cfg config.SMTPConfig) *SMTPMailer { return &SMTPMailer{cfg: cfg} }

// sendTimeout 单次发信全链路超时：连接、TLS 握手、全部 SMTP 往返共用一个
// 总额度。SMTP 服务器挂起时若无 deadline，工具调用 goroutine 会被永久阻塞。
const sendTimeout = 30 * time.Second

// dialTimeout TCP 连接建立超时。
const dialTimeout = 15 * time.Second

// Send 向 to 发送一封纯文本邮件。subject 含非 ASCII 时按 RFC 2047 编码，
// 正文按 UTF-8 8bit 传输；未配置或缺失必填项时返回明确错误。
func (m *SMTPMailer) Send(to, subject, body string) error {
	c := m.cfg
	if !c.Configured() {
		return errcode.Errorf(errcode.ErrSmtpIsIncompleteServerPortAccountAndPasswordAreRequired)
	}
	to = strings.TrimSpace(to)
	if to == "" {
		return errcode.Errorf(errcode.ErrRecipientIsEmpty)
	}
	// 拒绝 CRLF：to/from 直接拼进邮件头，含换行的地址可注入任意头
	// （如向第三方 BCC 抄送），属于头注入通道。
	if err := validateAddr("收件人", to); err != nil {
		return err
	}
	from := c.FromAddress()
	if from == "" {
		return errcode.Errorf(errcode.ErrSenderIsEmpty)
	}
	if err := validateAddr("发件人", from); err != nil {
		return err
	}

	addr := net.JoinHostPort(strings.TrimSpace(c.Host), strconv.Itoa(c.Port))
	auth := smtp.PlainAuth("", strings.TrimSpace(c.User), c.Password, strings.TrimSpace(c.Host))

	client, err := m.dial(addr)
	if err != nil {
		return errcode.Errorf(errcode.ErrFailedToConnectToSmtpServer, err)
	}
	defer func() { _ = client.Quit() }()

	// 465 之外的端口走 STARTTLS（服务器声明支持才升级），PlainAuth 要求加密通道。
	if !implicitTLSPort(c.Port) {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(&tls.Config{ServerName: strings.TrimSpace(c.Host), MinVersion: tls.VersionTLS12}); err != nil {
				return errcode.Errorf(errcode.ErrStarttlsUpgradeFailed, err)
			}
		}
	}
	if err := client.Auth(auth); err != nil {
		return errcode.Errorf(errcode.ErrSmtpAuthenticationFailed, err)
	}
	if err := client.Mail(from); err != nil {
		return errcode.Errorf(errcode.ErrFailedToSetSender, err)
	}
	if err := client.Rcpt(to); err != nil {
		return errcode.Errorf(errcode.ErrFailedToSetRecipient, err)
	}
	w, err := client.Data()
	if err != nil {
		return errcode.Errorf(errcode.ErrFailedToOpenMailDataChannel, err)
	}
	msg := buildMessage(from, to, subject, body)
	if _, err := w.Write([]byte(msg)); err != nil {
		_ = w.Close()
		return errcode.Errorf(errcode.ErrFailedToWriteEmail, err)
	}
	if err := w.Close(); err != nil {
		return errcode.Errorf(errcode.ErrFailedToSubmitEmail, err)
	}
	return nil
}

// dial 按端口选择连接方式：465 隐式 TLS，其余明文连接（随后 STARTTLS）。
// 统一以拨号前时刻计算全链路 deadline，覆盖 TCP 连接、TLS 握手与全部 SMTP 往返；
// 新建客户端失败时关闭已拨通连接，避免连接泄漏。
func (m *SMTPMailer) dial(addr string) (*smtp.Client, error) {
	host := strings.TrimSpace(m.cfg.Host)
	start := time.Now()
	raw, err := net.DialTimeout("tcp", addr, dialTimeout)
	if err != nil {
		return nil, err
	}
	_ = raw.SetDeadline(start.Add(sendTimeout))
	if implicitTLSPort(m.cfg.Port) {
		conn := tls.Client(raw, &tls.Config{
			ServerName: host,
			MinVersion: tls.VersionTLS12,
		})
		if err := conn.Handshake(); err != nil {
			_ = raw.Close()
			return nil, err
		}
		client, err := smtp.NewClient(conn, host)
		if err != nil {
			_ = conn.Close()
			return nil, err
		}
		return client, nil
	}
	client, err := smtp.NewClient(raw, host)
	if err != nil {
		_ = raw.Close()
		return nil, err
	}
	return client, nil
}

// implicitTLSPort 判定端口是否走隐式 TLS（465 = SMTPS），其余端口先明文再 STARTTLS。
func implicitTLSPort(port int) bool {
	return port == 465
}

// validateAddr 拒绝包含回车/换行的地址：地址直接拼进邮件头
// （buildMessage）与协议参数，含 CRLF 的值可注入任意邮件头。
func validateAddr(role, addr string) error {
	if strings.ContainsAny(addr, "\r\n") {
		return errcode.Errorf(errcode.ErrAddressContainsAnIllegalNewline, role)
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
	// 先把已有的 CRLF 归一为 LF，再整体转 CRLF，避免出现 "\r\r\n"。
	body = strings.ReplaceAll(body, "\r\n", "\n")
	b.WriteString(strings.ReplaceAll(body, "\n", "\r\n"))
	b.WriteString("\r\n")
	return b.String()
}
