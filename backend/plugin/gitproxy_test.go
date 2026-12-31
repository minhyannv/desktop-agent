package plugin

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// 用本地测试服务替换公网拨号（netguard 默认会拒绝回环地址），验证代理对
// HTTP 明文请求转发与 HTTPS CONNECT 隧道的协议处理。
func TestGitProxyForwardsHTTPAndConnect(t *testing.T) {
	oldDial := gitProxyDial
	gitProxyDial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		d := net.Dialer{}
		return d.DialContext(ctx, network, addr)
	}
	t.Cleanup(func() { gitProxyDial = oldDial })

	proxy, err := startGitProxy()
	if err != nil {
		t.Fatalf("startGitProxy: %v", err)
	}
	defer proxy.Close()
	proxyURL, err := url.Parse(proxy.proxyURL)
	if err != nil {
		t.Fatal(err)
	}

	// HTTP 目标。
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("http-ok"))
	}))
	defer httpSrv.Close()
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)}}
	resp, err := client.Get(httpSrv.URL + "/hello")
	if err != nil {
		t.Fatalf("HTTP 经代理请求失败: %v", err)
	}
	body := make([]byte, 16)
	n, _ := resp.Body.Read(body)
	resp.Body.Close()
	if string(body[:n]) != "http-ok" {
		t.Errorf("HTTP 代理响应 = %q", body[:n])
	}

	// HTTPS CONNECT 隧道。
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("tls-ok"))
	}))
	defer tlsSrv.Close()
	tlsClient := &http.Client{Transport: &http.Transport{
		Proxy:           http.ProxyURL(proxyURL),
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // 测试服务器自签证书
	}}
	resp, err = tlsClient.Get(tlsSrv.URL + "/secure")
	if err != nil {
		t.Fatalf("HTTPS CONNECT 经代理请求失败: %v", err)
	}
	n, _ = resp.Body.Read(body)
	resp.Body.Close()
	if string(body[:n]) != "tls-ok" {
		t.Errorf("HTTPS 代理响应 = %q", body[:n])
	}
}

// Git 来源只接受 http/https，拒绝 SSH / SCP 与带凭据 URL（统一经受约束代理）。
func TestGitURLRejectsUnproxiedProtocols(t *testing.T) {
	for _, raw := range []string{
		"git@github.com:owner/repo.git",
		"ssh://git@github.com/owner/repo.git",
		"git://github.com/owner/repo.git",
		"https://user:pass@github.com/owner/repo.git",
		"https://token@github.com/owner/repo.git",
		"file:///tmp/repo",
	} {
		if _, _, err := resolveInputSource(raw); err == nil {
			t.Errorf("resolveInputSource(%q) 应被拒绝", raw)
		}
	}
	if got, _, err := resolveInputSource("https://github.com/owner/repo.git"); err != nil || got != "https://github.com/owner/repo.git" {
		t.Errorf("合法 https Git 地址应保留: %q err=%v", got, err)
	}
	if got, _, err := resolveInputSource("owner/repo"); err != nil || got != "https://github.com/owner/repo.git" {
		t.Errorf("owner/repo 应展开为 GitHub 地址: %q err=%v", got, err)
	}
}
