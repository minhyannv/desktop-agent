package backend

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"

	"desktop-agent/backend/config"
	"desktop-agent/backend/mcp"
)

// MCP 配置门面：新增/回填/启停/删除与配置中心往返一致（不发起真实连接）。
func TestFacadeMCPConfigRoundTrip(t *testing.T) {
	dir := t.TempDir()
	cfg := config.LoadConfigFrom(filepath.Join(dir, "config.json"))
	mgr := mcp.NewMCPManager(cfg, context.Background())
	sys := &System{cfg: cfg, mcp: mgr}
	t.Cleanup(func() { mgr.CloseAll() })

	args := []string{"-y", "server-filesystem", "/tmp"}
	env := []string{"TOKEN=a=b"}
	if err := sys.AddMCPServer("fs", "stdio", "", "npx", args, env, nil, ""); err != nil {
		t.Fatalf("AddMCPServer: %v", err)
	}
	got, ok := sys.GetMCPServerConfig("fs")
	if !ok {
		t.Fatal("GetMCPServerConfig 应找到新建服务器")
	}
	if got.Transport != "stdio" || got.Command != "npx" || !got.Enabled ||
		!reflect.DeepEqual(got.Args, args) || !reflect.DeepEqual(got.Env, env) {
		t.Errorf("回填配置不符: %+v", got)
	}
	if _, ok := sys.GetMCPServerConfig("missing"); ok {
		t.Error("不存在的服务器应返回 false")
	}

	if err := sys.SetMCPServerEnabled("fs", false); err != nil {
		t.Fatalf("停用失败: %v", err)
	}
	got, _ = sys.GetMCPServerConfig("fs")
	if got.Enabled {
		t.Error("停用后 Enabled 应为 false")
	}
	if err := sys.SetMCPServerEnabled("missing", false); err == nil {
		t.Error("停用不存在的服务器应报错")
	}

	if err := sys.RemoveMCPServer("fs"); err != nil {
		t.Fatalf("RemoveMCPServer: %v", err)
	}
	if _, ok := sys.GetMCPServerConfig("fs"); ok {
		t.Error("删除后仍能读到配置")
	}
	if err := sys.RemoveMCPServer("fs"); err == nil {
		t.Error("重复删除应报错")
	}
}
