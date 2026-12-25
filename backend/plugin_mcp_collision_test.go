package backend

import (
	"os"
	"path/filepath"
	"testing"

	"desktop-agent/backend/config"
	"desktop-agent/backend/plugin"
)

// 用户自配服务器名含 __ 时（如 foo__bar）不得被插件 foo 的 bar 服务器覆盖或误标为插件来源。
func TestPluginMCPServerKeyCollisionDoesNotOverwriteUserServer(t *testing.T) {
	dataDir := t.TempDir()
	cfg := config.LoadConfigFrom(filepath.Join(dataDir, "config.json"))
	if err := cfg.SetMCPServer("foo__bar", config.MCPServerConfig{
		Transport: config.TransportStdio, Command: "user-own-cmd",
	}); err != nil {
		t.Fatal(err)
	}

	pm := plugin.NewManager(dataDir, cfg)
	src := t.TempDir()
	manifest := `{"name":"foo","mcpServers":{"bar":{"type":"stdio","command":"plugin-cmd"}}}`
	if err := os.WriteFile(filepath.Join(src, "plugin.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := pm.InstallDir(src); err != nil {
		t.Fatalf("InstallDir: %v", err)
	}
	if err := pm.SetEnabled("foo", true); err != nil {
		t.Fatalf("SetEnabled: %v", err)
	}

	cat := &pluginMCPCatalog{cfg: cfg, plugins: pm}
	merged := cat.MCPServerConfigs()
	got, ok := merged["foo__bar"]
	if !ok {
		t.Fatal("合并目录缺少 foo__bar")
	}
	if got.Command != "user-own-cmd" {
		t.Fatalf("用户自配服务器配置被插件覆盖: got Command=%q want user-own-cmd", got.Command)
	}
	if origin := cat.MCPServerOrigin("foo__bar"); origin != "" {
		t.Fatalf("用户自配服务器不应被标记为插件来源，got origin=%q", origin)
	}
}
