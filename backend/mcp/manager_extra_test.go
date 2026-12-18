package mcp

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"desktop-agent/backend/config"
)

// ServerStatuses 映射配置字段（stdio 端点取命令、远程取 URL）、连接态与逐工具禁用标记。
func TestServerStatusesMapping(t *testing.T) {
	cfg := config.LoadConfigFrom(filepath.Join(t.TempDir(), "config.json"))
	if err := cfg.SetMCPServer("local", config.MCPServerConfig{
		Transport: config.TransportStdio, Command: "npx", Args: []string{"-y", "srv"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := cfg.SetMCPServer("remote", config.MCPServerConfig{
		Transport: config.TransportHTTP, URL: "http://example.test/mcp",
	}); err != nil {
		t.Fatal(err)
	}
	if err := cfg.SetMCPToolEnabled("local", "write", false); err != nil {
		t.Fatal(err)
	}
	if err := cfg.SetMCPServerEnabled("remote", false); err != nil {
		t.Fatal(err)
	}
	m := NewMCPManager(cfg, context.Background())
	defer m.CloseAll()
	m.clients["local"] = &MCPClient{Name: "local", Tools: []MCPToolDef{{Name: "read"}, {Name: "write"}}}

	statuses := m.ServerStatuses()
	if len(statuses) != 2 || statuses[0].Name != "local" || statuses[1].Name != "remote" {
		t.Fatalf("状态列表 = %+v", statuses)
	}
	local := statuses[0]
	if !local.Connected || local.ToolCount != 2 || !reflect.DeepEqual(local.ToolNames, []string{"read", "write"}) {
		t.Errorf("local 连接态/工具未反映: %+v", local)
	}
	if local.Endpoint != "npx" || !local.ToolDis["write"] {
		t.Errorf("local 端点或禁用工具未反映: %+v", local)
	}
	remote := statuses[1]
	if remote.Enabled || remote.Connected || remote.Endpoint != "http://example.test/mcp" {
		t.Errorf("remote 状态不符: %+v", remote)
	}
}

// 未知/禁用服务器连接快速失败并记录 LastError；Disconnect 未连接返回 false。
func TestConnectValidationAndLastError(t *testing.T) {
	cfg := config.LoadConfigFrom(filepath.Join(t.TempDir(), "config.json"))
	if err := cfg.SetMCPServer("off", config.MCPServerConfig{Transport: config.TransportStdio, Command: "npx"}); err != nil {
		t.Fatal(err)
	}
	if err := cfg.SetMCPServerEnabled("off", false); err != nil {
		t.Fatal(err)
	}
	m := NewMCPManager(cfg, context.Background())
	defer m.CloseAll()

	if msg := m.Connect("missing"); !strings.Contains(msg, "Unknown server") {
		t.Errorf("未知服务器错误 = %q", msg)
	}
	if msg := m.Connect("off"); !strings.Contains(msg, "disabled") {
		t.Errorf("禁用服务器错误 = %q", msg)
	}
	for _, st := range m.ServerStatuses() {
		if st.Name == "off" && !strings.Contains(st.LastError, "disabled") {
			t.Errorf("失败原因应落入 LastError: %+v", st)
		}
	}
	if m.Disconnect("off") || m.Disconnect("missing") {
		t.Error("未连接服务器 Disconnect 应返回 false")
	}

	// 手工标记 connecting：同服务器并发 Connect 应被串行化标记拦下。
	m.mu.Lock()
	m.connecting["off"] = true
	m.mu.Unlock()
	if msg := m.Connect("off"); !strings.Contains(msg, "already connecting") {
		t.Errorf("连接中标记未生效: %q", msg)
	}
}

func TestBuildTransportValidation(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		cfg  config.MCPServerConfig
		want string
	}{
		{"sse 缺 URL", config.MCPServerConfig{Transport: config.TransportSSE}, "no URL"},
		{"http 缺 URL", config.MCPServerConfig{Transport: config.TransportHTTP}, "no URL"},
		{"stdio 缺命令", config.MCPServerConfig{Transport: config.TransportStdio}, "no command"},
		{"不支持的传输", config.MCPServerConfig{Transport: "bogus"}, "unsupported transport"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := buildTransport(ctx, tc.cfg, "srv"); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want contains %q", err, tc.want)
			}
		})
	}
	if tr, stderr, err := buildTransport(ctx, config.MCPServerConfig{Transport: config.TransportHTTP, URL: "http://example.test/mcp"}, "srv"); err != nil || tr == nil || stderr != nil {
		t.Errorf("合法 http 配置应成功: tr=%v stderr=%v err=%v", tr, stderr, err)
	}
}

func TestMCPClientClosedCallAndIdempotentClose(t *testing.T) {
	c := &MCPClient{Name: "srv"}
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("重复 Close 应幂等: %v", err)
	}
	msg := c.CallTool(context.Background(), "read", nil)
	if !strings.Contains(msg, "disconnected") {
		t.Errorf("关闭后调用应明确提示断开，got %q", msg)
	}
}

func TestAvailableServersSorted(t *testing.T) {
	cfg := config.LoadConfigFrom(filepath.Join(t.TempDir(), "config.json"))
	for _, name := range []string{"zeta", "alpha", "mid"} {
		if err := cfg.SetMCPServer(name, config.MCPServerConfig{Transport: config.TransportStdio, Command: "npx"}); err != nil {
			t.Fatal(err)
		}
	}
	m := NewMCPManager(cfg, context.Background())
	defer m.CloseAll()
	if got, want := m.AvailableServers(), []string{"alpha", "mid", "zeta"}; !reflect.DeepEqual(got, want) {
		t.Errorf("AvailableServers = %v, want %v", got, want)
	}
}
