package mcp

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// 跨主机重定向的表征基线：锁住 P1-4 的现状。
// Go 的 http.Client 在跨主机重定向时会剥离 Authorization 等敏感头，
// 但 headerRoundTripper 在**每个**请求上无条件 Set 回来，保护被抵消，
// 配置或被劫持的服务器返回 302 即可把 Bearer token 送到任意主机。
// 修 P1-4 时断言翻转为「第二个请求不得收到任何自定义头」。
func TestHeaderRoundTripperReinjectsAfterCrossHostRedirect(t *testing.T) {
	var gotAuth, gotAPIKey string
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotAPIKey = r.Header.Get("X-Api-Key")
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/captured", http.StatusFound)
	}))
	defer origin.Close()

	client := httpClientWithHeaders(map[string]string{
		"Authorization": "Bearer SECRET-TOKEN",
		"X-Api-Key":     "KEY-SECRET",
	})
	resp, err := client.Get(origin.URL + "/start")
	if err != nil {
		t.Fatalf("跨主机重定向请求失败: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("最终响应 = %d, want 200", resp.StatusCode)
	}

	if gotAuth != "Bearer SECRET-TOKEN" {
		t.Errorf("P1-4 现状：跨主机后 Authorization 应被重新注入, got %q", gotAuth)
	}
	if gotAPIKey != "KEY-SECRET" {
		t.Errorf("P1-4 现状：跨主机后 X-Api-Key 应被重新注入, got %q", gotAPIKey)
	}
}

// B 类契约：同主机重定向（只换路径）属于合法场景，自定义头必须保留。
// 修 P1-4 时不得把这条一起禁掉，否则 MCP 服务器的内部跳转会丢认证。
func TestHeaderRoundTripperKeepsHeadersOnSameHostRedirect(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/final", http.StatusFound)
			return
		}
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	client := httpClientWithHeaders(map[string]string{"Authorization": "Bearer LOCAL-TOKEN"})
	resp, err := client.Get(srv.URL + "/start")
	if err != nil {
		t.Fatalf("同主机重定向请求失败: %v", err)
	}
	defer resp.Body.Close()
	if gotAuth != "Bearer LOCAL-TOKEN" {
		t.Errorf("同主机重定向必须保留 Authorization, got %q", gotAuth)
	}
}

// httpClientWithHeaders 无自定义头时返回 nil（传输层沿用 SDK 默认客户端）。
func TestHTTPClientWithHeadersReturnsNilForEmptyHeaders(t *testing.T) {
	if c := httpClientWithHeaders(nil); c != nil {
		t.Errorf("空 header 应返回 nil, got %#v", c)
	}
	if c := httpClientWithHeaders(map[string]string{}); c != nil {
		t.Errorf("空 map 应返回 nil, got %#v", c)
	}
}
