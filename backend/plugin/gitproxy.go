package plugin

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"desktop-agent/backend/errcode"
	"desktop-agent/backend/netguard"
	"desktop-agent/backend/safego"
)

// gitProxyDial 是代理对外拨号函数（默认 netguard.DialContext：解析并固定公网 IP、
// 仅 80/443）；单测可替换为本地测试服务拨号。
var gitProxyDial = netguard.DialContext

// gitHTTPProxy 是仅供一次 git 子进程使用的本地 HTTP 代理：
// git/libcurl 的 HTTP(S) 连接经代理拨号，由 netguard 在拨号时解析并固定公网 IP，
// 重定向逐跳校验（同时 git 侧关闭 followRedirects），避免 DNS rebinding 与
// 子进程自行解析绕过 SSRF 边界。
type gitHTTPProxy struct {
	ln       net.Listener
	proxyURL string
	closeOne sync.Once
	mu       sync.Mutex
	conns    map[net.Conn]struct{}
}

func startGitProxy() (*gitHTTPProxy, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, errcode.Errorf(errcode.ErrFailedToStartGitNetworkProxy, err)
	}
	p := &gitHTTPProxy{
		ln:       ln,
		proxyURL: "http://" + ln.Addr().String(),
		conns:    make(map[net.Conn]struct{}),
	}
	safego.Go("plugin.gitProxy", func() { p.serve() })
	return p, nil
}

func (p *gitHTTPProxy) addConn(c net.Conn) {
	p.mu.Lock()
	p.conns[c] = struct{}{}
	p.mu.Unlock()
}

func (p *gitHTTPProxy) closeConn(c net.Conn) {
	_ = c.Close()
	p.mu.Lock()
	delete(p.conns, c)
	p.mu.Unlock()
}

func (p *gitHTTPProxy) Close() {
	p.closeOne.Do(func() {
		_ = p.ln.Close()
		p.mu.Lock()
		for c := range p.conns {
			_ = c.Close()
		}
		p.conns = map[net.Conn]struct{}{}
		p.mu.Unlock()
	})
}

func (p *gitHTTPProxy) serve() {
	for {
		c, err := p.ln.Accept()
		if err != nil {
			return
		}
		p.addConn(c)
		conn := c
		safego.Go("plugin.gitProxyConn", func() { p.handle(conn) })
	}
}

func (p *gitHTTPProxy) handle(conn net.Conn) {
	defer p.closeConn(conn)
	br := bufio.NewReader(conn)
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	if req.Method == http.MethodConnect {
		p.handleConnect(conn, req)
		return
	}
	ctx := context.Background()
	if err := netguard.ValidateURL(req.URL); err != nil {
		writeProxyError(conn, http.StatusForbidden, err.Error())
		return
	}
	// 不跟随重定向：git 侧已禁用重定向，代理也只转发单跳响应；
	// 即使有后续请求也会重新经过本代理逐跳校验。
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           gitProxyDial,
		DisableKeepAlives:     true,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}
	// 超时上限防止挂起不返回响应头或无限慢速滴水的上游把代理 goroutine 与连接永久占住；
	// 注意不从 br 另起 goroutine 探读（req.Body 仍由 outReq 读取，并发读会抢字节）。
	client := &http.Client{
		Transport: transport,
		Timeout:   5 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	outReq := req.Clone(ctx)
	outReq.RequestURI = ""
	outReq.Close = true
	// 避免把本地代理认证头转发给目标站点。
	outReq.Header.Del("Proxy-Authorization")
	resp, err := client.Do(outReq)
	if err != nil {
		writeProxyError(conn, http.StatusBadGateway, err.Error())
		return
	}
	defer resp.Body.Close()
	resp.Close = true
	_ = resp.Write(conn)
}

func (p *gitHTTPProxy) handleConnect(conn net.Conn, req *http.Request) {
	target := req.RequestURI
	if target == "" {
		target = req.Host
	}
	if !strings.Contains(target, ":") {
		target += ":443"
	}
	host, port, err := net.SplitHostPort(target)
	if err != nil || host == "" || port == "" {
		writeProxyError(conn, http.StatusBadRequest, "invalid CONNECT target")
		return
	}
	remote, err := gitProxyDial(context.Background(), "tcp", net.JoinHostPort(host, port))
	if err != nil {
		writeProxyError(conn, http.StatusForbidden, err.Error())
		return
	}
	p.addConn(remote)
	defer p.closeConn(remote)
	if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	done := make(chan struct{}, 2)
	for _, copyFn := range []func(){
		func() {
			_, _ = io.Copy(remote, conn)
			_ = remote.Close()
			done <- struct{}{}
		},
		func() {
			_, _ = io.Copy(conn, remote)
			_ = conn.Close()
			done <- struct{}{}
		},
	} {
		fn := copyFn
		safego.Go("plugin.gitProxyCopy", fn)
	}
	<-done
}

func writeProxyError(conn net.Conn, code int, msg string) {
	body := msg
	resp := &http.Response{
		StatusCode:    code,
		Status:        fmt.Sprintf("%d %s", code, http.StatusText(code)),
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        http.Header{"Content-Type": []string{"text/plain; charset=utf-8"}, "Connection": []string{"close"}},
		Body:          io.NopCloser(strings.NewReader(body)),
		ContentLength: int64(len(body)),
		Close:         true,
	}
	_ = resp.Write(conn)
}
