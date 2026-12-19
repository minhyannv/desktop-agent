package mailer

import (
	"bufio"
	"fmt"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"desktop-agent/backend/config"
)

type fakeSMTPOpts struct {
	authFail bool
	rcptFail bool
	dataFail bool
}

// startFakeSMTP 启动一个最小 SMTP 服务器：广告 AUTH PLAIN，接收一封邮件并写入 msgs。
func startFakeSMTP(t *testing.T, opts fakeSMTPOpts) (string, int, <-chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	msgs := make(chan string, 4)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go serveFakeSMTP(conn, opts, msgs)
		}
	}()
	host, portStr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}
	return host, port, msgs
}

func serveFakeSMTP(c net.Conn, opts fakeSMTPOpts, msgs chan<- string) {
	defer c.Close()
	r := bufio.NewReader(c)
	reply := func(s string) { fmt.Fprintf(c, "%s\r\n", s) }
	reply("220 localhost ESMTP")
	inData := false
	var body strings.Builder
	for {
		raw, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line := strings.TrimRight(raw, "\r\n")
		if inData {
			if line == "." {
				inData = false
				msgs <- body.String()
				body.Reset()
				reply("250 OK")
				continue
			}
			body.WriteString(line + "\n")
			continue
		}
		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
			fmt.Fprint(c, "250-localhost\r\n250 AUTH PLAIN\r\n")
		case strings.HasPrefix(upper, "AUTH PLAIN"):
			if opts.authFail {
				reply("535 authentication failed")
			} else {
				reply("235 authentication ok")
			}
		case strings.HasPrefix(upper, "MAIL FROM"):
			reply("250 OK")
		case strings.HasPrefix(upper, "RCPT TO"):
			if opts.rcptFail {
				reply("550 no such user")
			} else {
				reply("250 OK")
			}
		case upper == "DATA":
			if opts.dataFail {
				reply("554 data rejected")
			} else {
				reply("354 go ahead")
				inData = true
			}
		case upper == "QUIT":
			reply("221 bye")
			return
		default:
			reply("500 unknown command")
		}
	}
}

func smtpCfg(host string, port int) config.SMTPConfig {
	return config.SMTPConfig{
		Enabled: true, Host: host, Port: port,
		User: "u@example.com", Password: "secret",
	}
}

func TestSendDeliversMessageToFakeServer(t *testing.T) {
	host, port, msgs := startFakeSMTP(t, fakeSMTPOpts{})
	if err := New(smtpCfg(host, port)).Send("to@example.com", "测试主题", "第一行\n第二行"); err != nil {
		t.Fatalf("Send 失败: %v", err)
	}
	select {
	case msg := <-msgs:
		for _, want := range []string{"From: u@example.com", "To: to@example.com", "第一行", "第二行"} {
			if !strings.Contains(msg, want) {
				t.Errorf("收到的邮件缺少 %q:\n%s", want, msg)
			}
		}
		if !strings.Contains(msg, "Subject: =?UTF-8?") {
			t.Errorf("非 ASCII 主题应按 RFC 2047 编码:\n%s", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("假 SMTP 服务器未收到邮件")
	}
}

func TestSendMapsSMTPStageErrors(t *testing.T) {
	cases := []struct {
		name string
		opt  fakeSMTPOpts
		want string
	}{
		{"认证失败", fakeSMTPOpts{authFail: true}, "SMTP 认证失败"},
		{"收件人被拒", fakeSMTPOpts{rcptFail: true}, "设置收件人失败"},
		{"数据被拒", fakeSMTPOpts{dataFail: true}, "打开邮件数据通道失败"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			host, port, _ := startFakeSMTP(t, c.opt)
			err := New(smtpCfg(host, port)).Send("to@example.com", "主题", "正文")
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Send 错误 = %v, want 包含 %q", err, c.want)
			}
		})
	}
}

func TestSendConnectionRefusedError(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host, portStr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}
	_ = ln.Close() // 端口已关闭，连接必然被拒

	err = New(smtpCfg(host, port)).Send("to@example.com", "主题", "正文")
	if err == nil || !strings.Contains(err.Error(), "连接 SMTP 服务器失败") {
		t.Fatalf("Send 错误 = %v, want 连接失败", err)
	}
}
