package mcp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"desktop-agent/backend/config"
)

// Connect 约定：成功返回空串（仅失败返回原因文本），调用方据此判断成功/失败。
func TestConnectSuccessReturnsEmptyString(t *testing.T) {
	server := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "test-server", Version: "1"}, nil)
	handler := mcpsdk.NewStreamableHTTPHandler(func(*http.Request) *mcpsdk.Server { return server }, nil)
	ts := httptest.NewServer(handler)
	defer ts.Close()

	cfg := config.LoadConfigFrom(filepath.Join(t.TempDir(), "config.json"))
	if err := cfg.SetMCPServer("remote", config.MCPServerConfig{
		Transport: config.TransportHTTP, URL: ts.URL,
	}); err != nil {
		t.Fatal(err)
	}
	m := NewMCPManager(cfg, context.Background())
	defer m.CloseAll()

	if msg := m.Connect("remote"); msg != "" {
		t.Fatalf("连接成功应返回空串, got %q", msg)
	}
	statuses := m.ServerStatuses()
	if len(statuses) != 1 || !statuses[0].Connected || statuses[0].LastError != "" {
		t.Fatalf("连接成功后状态不符: %+v", statuses)
	}
}
