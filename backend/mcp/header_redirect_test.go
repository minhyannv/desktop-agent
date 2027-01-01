package mcp

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// 跨主机重定向时 headerRoundTripper 主动删除全部自定义头，避免配置的凭据随 302 到达任意主机。
func TestHeaderRoundTripperDropsHeadersOnCrossHostRedirect(t *testing.T) {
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

	if gotAuth != "" {
		t.Errorf("跨主机后不得携带 Authorization, got %q", gotAuth)
	}
	if gotAPIKey != "" {
		t.Errorf("跨主机后不得携带 X-Api-Key, got %q", gotAPIKey)
	}
}

// 初始请求自带同名自定义头时，跨主机重定向仍必须剥离。
// Go 在发起请求前就 Clone 了初始 header；非敏感自定义头会被复制到第二个请求，
// 因此 RoundTrip 里「不注入」不够，必须主动 Del —— 这是 else 分支存在的理由。
func TestHeaderRoundTripperStripsPresetHeadersOnCrossHostRedirect(t *testing.T) {
	var gotAPIKey string
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAPIKey = r.Header.Get("X-Api-Key")
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/captured", http.StatusFound)
	}))
	defer origin.Close()

	client := httpClientWithHeaders(map[string]string{"X-Api-Key": "CONFIG-KEY"})
	req, err := http.NewRequest(http.MethodGet, origin.URL+"/start", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Api-Key", "PRESET-KEY") // 调用方在快照前就放进了 header
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("跨主机重定向请求失败: %v", err)
	}
	defer resp.Body.Close()
	if gotAPIKey != "" {
		t.Errorf("跨主机后不得携带调用方预置的 X-Api-Key, got %q", gotAPIKey)
	}
}

// B 类契约：同主机重定向（只换路径）属合法场景，自定义头必须保留，否则内部跳转会丢认证。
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

// 无自定义头时仍返回带受限传输层的客户端，绝不能返回 nil 让 SDK 回退默认客户端。
func TestHTTPClientWithHeadersUsesRestrictedTransportWhenEmpty(t *testing.T) {
	for _, headers := range []map[string]string{nil, {}} {
		c := httpClientWithHeaders(headers)
		if c == nil || c.Transport == nil {
			t.Fatalf("空 header 也必须返回受约束客户端, got %#v", c)
		}
		tr, ok := c.Transport.(*headerRoundTripper)
		if !ok || tr.base == nil {
			t.Fatalf("传输层未包装 headerRoundTripper: %#v", c.Transport)
		}
	}
}

// HTTPS 降级到同主机明文 HTTP 时必须剥离自定义头，避免凭据明文发送。
func TestHeaderRoundTripperDropsHeadersOnHTTPSDowngrade(t *testing.T) {
	var got []string
	base := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		got = append(got, req.Header.Get("Authorization"))
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: http.NoBody}, nil
	})
	tr := &headerRoundTripper{base: base, headers: map[string]string{"Authorization": "Bearer SECRET"}}
	makeReq := func(raw string) *http.Request {
		u, _ := url.Parse(raw)
		return &http.Request{URL: u, Header: make(http.Header)}
	}
	if _, err := tr.RoundTrip(makeReq("https://example.com/start")); err != nil {
		t.Fatal(err)
	}
	// 模拟重定向客户端已预置/复制的头。
	req := makeReq("http://example.com/downgrade")
	req.Header.Set("Authorization", "Bearer SECRET")
	if _, err := tr.RoundTrip(req); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "Bearer SECRET" || got[1] != "" {
		t.Errorf("HTTPS 降级应剥离自定义头: %v", got)
	}
	// 同主机同协议保留头。
	req3 := makeReq("https://example.com/upgrade")
	req3.Header.Set("Authorization", "stale")
	if _, err := tr.RoundTrip(req3); err != nil {
		t.Fatal(err)
	}
	if got[len(got)-1] != "Bearer SECRET" {
		t.Errorf("同主机同协议应重新注入配置头: %v", got)
	}
	// http→https 升级同样保留头。
	up := &headerRoundTripper{base: base, headers: map[string]string{"Authorization": "Bearer SECRET"}}
	if _, err := up.RoundTrip(makeReq("http://example.com/http")); err != nil {
		t.Fatal(err)
	}
	if _, err := up.RoundTrip(makeReq("https://example.com/upgrade")); err != nil {
		t.Fatal(err)
	}
	if got[len(got)-1] != "Bearer SECRET" {
		t.Errorf("http→https 升级应保留头: %v", got)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
