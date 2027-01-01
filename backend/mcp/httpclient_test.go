package mcp

import (
	"net"
	"net/http"
	"net/url"
	"testing"
)

func TestMCPAddressPolicy(t *testing.T) {
	allowed := []string{"127.0.0.1", "::1", "10.0.0.5", "192.168.1.10", "172.16.0.1", "8.8.8.8", "fd00::1"}
	for _, raw := range allowed {
		if isForbiddenMCPIP(net.ParseIP(raw)) {
			t.Errorf("地址 %s 应允许用于显式配置的 MCP 服务器", raw)
		}
	}
	blocked := []string{"169.254.169.254", "100.100.100.200", "fe80::1", "0.0.0.0", "::", "224.0.0.1", "ff02::1"}
	for _, raw := range blocked {
		if !isForbiddenMCPIP(net.ParseIP(raw)) {
			t.Errorf("地址 %s 应被 MCP 拨号层拒绝", raw)
		}
	}
}

func TestCheckMCPRedirect(t *testing.T) {
	mustURL := func(raw string) *http.Request {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		return &http.Request{URL: u}
	}
	if err := checkMCPRedirect(mustURL("https://a.example/next"), []*http.Request{mustURL("https://a.example/start")}); err != nil {
		t.Errorf("正常重定向不应报错: %v", err)
	}
	if err := checkMCPRedirect(mustURL("http://a.example/next"), []*http.Request{mustURL("https://a.example/start")}); err == nil {
		t.Error("https 降级到 http 应被拒绝")
	}
	if err := checkMCPRedirect(mustURL("file:///etc/passwd"), []*http.Request{mustURL("https://a.example/start")}); err == nil {
		t.Error("非 http(s) 重定向应被拒绝")
	}
}
