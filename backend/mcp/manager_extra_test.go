package mcp

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"desktop-agent/backend/config"
	"desktop-agent/backend/errcode"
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
	m.clients["local"] = &mcpClient{Name: "local", Tools: []mcpToolDef{{Name: "read"}, {Name: "write"}}}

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
	m.connecting["off"] = &connectAttempt{}
	m.mu.Unlock()
	if msg := m.Connect("off"); !strings.Contains(msg, "already connecting") {
		t.Errorf("连接中标记未生效: %q", msg)
	}
	m.mu.Lock()
	delete(m.connecting, "off")
	m.mu.Unlock()
}

func TestBuildTransportValidation(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		cfg  config.MCPServerConfig
		want errcode.Code
	}{
		{"sse 缺 URL", config.MCPServerConfig{Transport: config.TransportSSE}, errcode.ErrMcpSseHasNoUrlConfigured},
		{"http 缺 URL", config.MCPServerConfig{Transport: config.TransportHTTP}, errcode.ErrMcpHttpHasNoUrlConfigured},
		{"stdio 缺命令", config.MCPServerConfig{Transport: config.TransportStdio}, errcode.ErrMcpStdioHasNoCommandConfigured},
		{"不支持的传输", config.MCPServerConfig{Transport: "bogus"}, errcode.ErrMcpServerUsesUnsupportedTransport},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := buildTransportWithOAuth(ctx, tc.cfg, "srv", nil)
			var coded *errcode.Error
			if !errors.As(err, &coded) || coded.Code() != tc.want {
				t.Fatalf("err = %v, want code %q", err, tc.want)
			}
		})
	}
	if tr, stderr, err := buildTransportWithOAuth(ctx, config.MCPServerConfig{Transport: config.TransportHTTP, URL: "http://example.test/mcp"}, "srv", nil); err != nil || tr == nil || stderr != nil {
		t.Errorf("合法 http 配置应成功: tr=%v stderr=%v err=%v", tr, stderr, err)
	}
}

func TestMCPClientClosedCallAndIdempotentClose(t *testing.T) {
	c := &mcpClient{Name: "srv"}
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
	if got, want := m.availableServers(), []string{"alpha", "mid", "zeta"}; !reflect.DeepEqual(got, want) {
		t.Errorf("availableServers = %v, want %v", got, want)
	}
}

// newInMemorySession 建立一对内存 MCP 服务端/客户端会话，供 registerLocked 单测使用。
func newInMemorySession(t *testing.T) *mcpsdk.ClientSession {
	t.Helper()
	server := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "test-server", Version: "1"}, nil)
	serverTransport, clientTransport := mcpsdk.NewInMemoryTransports()
	ctx := context.Background()
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test-client", Version: "1"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		_ = serverSession.Close()
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() {
		_ = session.Close()
		_ = serverSession.Close()
	})
	return session
}

// registerLocked 必须拒绝已被 Disconnect/新连接取代的旧代际，以及登记前被禁用/移除的服务器；
// 当前代际且仍启用的连接正常登记。
func TestRegisterLockedValidatesGenerationAndEnabled(t *testing.T) {
	cfg := config.LoadConfigFrom(filepath.Join(t.TempDir(), "config.json"))
	if err := cfg.SetMCPServer("srv", config.MCPServerConfig{Transport: config.TransportHTTP, URL: "http://example.test/mcp"}); err != nil {
		t.Fatal(err)
	}
	m := NewMCPManager(cfg, context.Background())
	defer m.CloseAll()

	// 禁用后登记：关闭 session 且不进入 clients。
	_, attempt1, msg := m.beginConnect("srv")
	if msg != "" {
		t.Fatalf("beginConnect: %s", msg)
	}
	if err := cfg.SetMCPServerEnabled("srv", false); err != nil {
		t.Fatal(err)
	}
	session1 := newInMemorySession(t)
	if msg := m.registerLocked("srv", attempt1, &mcpClient{Name: "srv", session: session1}, session1); !strings.Contains(msg, "no longer configured or enabled") {
		t.Errorf("禁用服务器登记应被拒绝，got %q", msg)
	}
	if len(m.clients) != 0 {
		t.Errorf("禁用服务器不应被登记: %+v", m.clients)
	}
	m.mu.Lock()
	m.discardAttemptLocked("srv", attempt1)
	m.mu.Unlock()
	m.connWg.Done()

	// 旧代际：Disconnect 后重新 beginConnect，新代际存在时旧代际登记必须被丢弃。
	if err := cfg.SetMCPServerEnabled("srv", true); err != nil {
		t.Fatal(err)
	}
	_, stale, msg := m.beginConnect("srv")
	if msg != "" {
		t.Fatalf("beginConnect stale: %s", msg)
	}
	if !m.Disconnect("srv") {
		t.Fatal("取消在飞连接时 Disconnect 应返回 true")
	}
	m.connWg.Done() // stale 没有对应 Connect goroutine，手动配对 beginConnect 的 Add
	_, current, msg := m.beginConnect("srv")
	if msg != "" {
		t.Fatalf("新代际 beginConnect: %s", msg)
	}
	sessionStale := newInMemorySession(t)
	if msg := m.registerLocked("srv", stale, &mcpClient{Name: "srv", session: sessionStale}, sessionStale); !strings.Contains(msg, "cancelled") {
		t.Errorf("旧代际登记应被拒绝，got %q", msg)
	}
	m.mu.Lock()
	stillCurrent := m.connecting["srv"] == current
	connected := len(m.clients)
	m.mu.Unlock()
	if !stillCurrent {
		t.Error("旧代际清理不应删除新代际标记")
	}
	if connected != 0 {
		t.Errorf("旧代际不应被登记: %+v", m.clients)
	}

	sessionCurrent := newInMemorySession(t)
	if msg := m.registerLocked("srv", current, &mcpClient{Name: "srv", session: sessionCurrent}, sessionCurrent); msg != "" {
		t.Errorf("当前代际登记应成功，got %q", msg)
	}
	if got := m.ConnectedServers(); !reflect.DeepEqual(got, []string{"srv"}) {
		t.Errorf("ConnectedServers = %v, want [srv]", got)
	}
	m.mu.Lock()
	m.discardAttemptLocked("srv", current)
	m.mu.Unlock()
	m.connWg.Done()
	m.Disconnect("srv")
}
