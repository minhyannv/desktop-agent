package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 插件启用状态持久化在 config.json 的 enabledPlugins（默认全部停用）。
func TestEnabledPluginsPersistence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	c := LoadConfigFrom(path)
	if c.PluginEnabled("demo") {
		t.Fatal("默认应停用所有插件")
	}

	if err := c.SetPluginEnabled("demo", true); err != nil {
		t.Fatalf("SetPluginEnabled: %v", err)
	}
	if err := c.SetPluginEnabled("other", true); err != nil {
		t.Fatalf("SetPluginEnabled other: %v", err)
	}
	if err := c.SetPluginEnabled("demo", true); err != nil {
		t.Fatalf("重复启用应幂等: %v", err)
	}
	if !c.PluginEnabled("demo") || !c.PluginEnabled("other") {
		t.Fatal("启用后内存状态应为 true")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"enabledPlugins"`) {
		t.Errorf("配置文件应写入 enabledPlugins: %s", raw)
	}

	reloaded := LoadConfigFrom(path)
	if !reloaded.PluginEnabled("demo") || !reloaded.PluginEnabled("other") {
		t.Fatalf("重启后应保持启用状态: demo=%v other=%v",
			reloaded.PluginEnabled("demo"), reloaded.PluginEnabled("other"))
	}

	if err := reloaded.SetPluginEnabled("demo", false); err != nil {
		t.Fatalf("停用失败: %v", err)
	}
	reloaded = LoadConfigFrom(path)
	if reloaded.PluginEnabled("demo") {
		t.Error("停用后重启不应再启用 demo")
	}
	if !reloaded.PluginEnabled("other") {
		t.Error("停用 demo 不应影响 other")
	}

	if err := reloaded.SetPluginEnabled("", true); err == nil {
		t.Error("空插件名应报错")
	}
}

// 配置中 enabledPlugins 含空串/重复项时加载要去重忽略空值。
func TestEnabledPluginsLoadToleratesNoise(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"enabledPlugins":["","a","a","b"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c := LoadConfigFrom(path)
	if c.PluginEnabled("") {
		t.Error("空插件名不应视为启用")
	}
	if !c.PluginEnabled("a") || !c.PluginEnabled("b") {
		t.Error("合法插件应启用")
	}
}
