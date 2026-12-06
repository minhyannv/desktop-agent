package tools

// web_fetch 的契约测试。安全链按「纯函数校验 + 拨号层 + HTTP 链路」三层
// 分开测：本地 httptest 服务器用裸 client，不替换也不放宽任何生产校验规则。

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestWebFetchIsBlockedIP(t *testing.T) {
	cases := []struct {
		ip      string
		blocked bool
	}{
		{"127.0.0.1", true},
		{"10.1.2.3", true},
		{"172.16.0.1", true},
		{"192.168.1.1", true},
		{"169.254.169.254", true}, // 云元数据
		{"100.64.0.1", true},      // 运营商级 NAT
		{"0.0.0.0", true},
		{"224.0.0.1", true},
		{"192.0.2.1", true},
		{"198.18.0.1", true},
		{"240.0.0.1", true},
		{"::1", true},
		{"fc00::1", true},
		{"fe80::1", true},
		{"::ffff:127.0.0.1", true}, // IPv4-mapped 不能绕过 IPv4 规则
		{"8.8.8.8", false},
		{"93.184.216.34", false},
		{"2606:2800:220:1:248:1893:25c8:1946", false},
	}
	for _, tc := range cases {
		ip, err := netip.ParseAddr(tc.ip)
		if err != nil {
			t.Fatalf("测试输入 %q 不是合法 IP: %v", tc.ip, err)
		}
		if got := isBlockedIP(ip); got != tc.blocked {
			t.Errorf("isBlockedIP(%s) = %v, want %v", tc.ip, got, tc.blocked)
		}
	}
}

func TestWebFetchValidateURL(t *testing.T) {
	cases := []struct {
		raw     string
		wantErr bool
	}{
		{"https://example.com/docs?page=1", false},
		{"http://example.com", false},
		{"file:///etc/passwd", true},
		{"ftp://example.com/a", true},
		{"javascript:alert(1)", true},
		{"https://user:pass@example.com", true},
		{"https:///path", true},
	}
	for _, tc := range cases {
		u, err := url.Parse(tc.raw)
		if err != nil {
			t.Fatalf("url.Parse(%q): %v", tc.raw, err)
		}
		got := validateWebURL(u)
		if (got != nil) != tc.wantErr {
			t.Errorf("validateWebURL(%q) = %v, wantErr=%v", tc.raw, got, tc.wantErr)
		}
	}
}

// 拨号层是唯一真正决定「能不能连」的地方：私网/元数据/非标端口
// 必须在这里被拒绝，否则 DNS rebinding 与 302 打内网都能穿过去。
func TestWebFetchDialRejectsPrivateTargets(t *testing.T) {
	for _, addr := range []string{
		"127.0.0.1:80", "localhost:80", "[::1]:443",
		"169.254.169.254:80", "10.0.0.1:443", "example.com:8080",
	} {
		if _, err := webDialContext(context.Background(), "tcp", addr); err == nil {
			t.Errorf("webDialContext(%q) 未拒绝，SSRF 防护失效", addr)
		}
	}
}

func TestWebFetchClientHasNoProxyAndCapsRedirects(t *testing.T) {
	client := newWebFetchClient()
	transport, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatal("传输层类型不符")
	}
	// 系统代理会让 DialContext 连到代理而不是目标主机，整套 IP 校验失效。
	if transport.Proxy != nil {
		t.Error("Proxy 必须为 nil")
	}
	if !transport.DisableKeepAlives {
		t.Error("必须禁用连接复用，否则后续请求跳过拨号校验")
	}

	good := httptest.NewRequest(http.MethodGet, "https://example.com/", nil)
	if err := client.CheckRedirect(good, []*http.Request{good}); err != nil {
		t.Errorf("第一跳重定向不应被拒: %v", err)
	}
	if err := client.CheckRedirect(good, make([]*http.Request, webFetchMaxRedirects)); err == nil {
		t.Error("超过跳数上限必须拒绝")
	}
	fileURL, _ := url.Parse("file:///etc/passwd")
	bad := httptest.NewRequest(http.MethodGet, "https://example.com/", nil)
	bad.URL = fileURL
	if err := client.CheckRedirect(bad, []*http.Request{good}); err == nil {
		t.Error("重定向到 file:// 必须拒绝")
	}
}

// testClient 用裸传输层连本地 httptest 服务：只测解析/清洗/预算，
// 不触碰生产的安全拨号规则。
func testFetchTool(t *testing.T, handler http.Handler) (*WebFetchTool, string) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return &WebFetchTool{client: &http.Client{Timeout: 2 * time.Second}}, srv.URL
}

func TestWebFetchReturnsReadableText(t *testing.T) {
	page := `<html><head><title>Docs</title><script>var SECRET_SCRIPT=1;</script>` +
		`<style>.x{display:none}</style></head><body><h1>Hello</h1>` +
		`<p>World   &amp;   more</p></body></html>`
	tool, base := testFetchTool(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, page)
	}))

	out, status := tool.Execute(fmt.Sprintf(`{"url":%q}`, base))
	if status != ToolStatusSuccess {
		t.Fatalf("状态 = %q, 输出 = %s", status, out)
	}
	for _, want := range []string{"Source: " + base, "Hello", "World & more", "Docs"} {
		if !strings.Contains(out, want) {
			t.Errorf("输出缺少 %q:\n%s", want, out)
		}
	}
	for _, unwanted := range []string{"SECRET_SCRIPT", "display:none", "<h1>"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("脚本/样式/标签泄漏进正文: %q", unwanted)
		}
	}
}

func TestWebFetchFailurePaths(t *testing.T) {
	cases := []struct {
		name        string
		status      int
		contentType string
		want        string
	}{
		{"http error", 404, "text/plain", "HTTP 404"},
		{"binary response", 200, "image/png", "不支持的内容类型"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tool, base := testFetchTool(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				w.WriteHeader(tc.status)
				fmt.Fprint(w, "data")
			}))
			out, status := tool.Execute(fmt.Sprintf(`{"url":%q}`, base))
			if status != ToolStatusError || !strings.Contains(out, tc.want) {
				t.Errorf("状态=%q 输出=%q，应为 error 且含 %q", status, out, tc.want)
			}
		})
	}
}

func TestWebFetchLargeResponseIsTruncated(t *testing.T) {
	tool, base := testFetchTool(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, strings.Repeat("a", webFetchMaxBytes+1024))
	}))
	out, status := tool.Execute(fmt.Sprintf(`{"url":%q}`, base))
	if status != ToolStatusSuccess {
		t.Fatalf("状态 = %q, 输出 = %s", status, out)
	}
	if !strings.Contains(out, "内容已截断") {
		t.Error("超预算响应没有截断提示")
	}
	if got := len([]rune(out)); got > webFetchMaxText+200 {
		t.Errorf("输出 %d 字符，超出正文预算", got)
	}
}

func TestWebFetchArgumentErrors(t *testing.T) {
	tool := NewWebFetchTool()
	for _, args := range []string{`{}`, `{"url":123}`, `not-json`} {
		if out, status := tool.Execute(args); status != ToolStatusError {
			t.Errorf("Execute(%s) 状态 = %q, 应为 error；输出 = %s", args, status, out)
		}
	}
}
