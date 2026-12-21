package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// 插件 userConfig 与市场记录持久化在 config.json，重启后保留且返回副本。
func TestPluginSettingsPersistence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	c := LoadConfigFrom(path)

	if c.PluginUserConfig("demo") != nil {
		t.Error("未配置时 PluginUserConfig 应返回 nil")
	}
	if got := c.PluginMarketplaces(); len(got) != 0 {
		t.Errorf("未配置时 PluginMarketplaces 应为空: %v", got)
	}

	input := map[string]any{
		"apiKey": "secret",
		"limit":  float64(3),
		"nested": map[string]any{"k": "v"},
		"tags":   []any{"a", "b"},
	}
	if err := c.SetPluginUserConfig("demo", input); err != nil {
		t.Fatalf("SetPluginUserConfig: %v", err)
	}
	// 返回值为深拷贝：修改不影响已存配置。
	got := c.PluginUserConfig("demo")
	if !reflect.DeepEqual(got, input) {
		t.Fatalf("PluginUserConfig = %#v, want %#v", got, input)
	}
	got["apiKey"] = "mutated"
	got["nested"].(map[string]any)["k"] = "mutated"
	got["tags"].([]any)[0] = "mutated"
	again := c.PluginUserConfig("demo")
	if again["apiKey"] != "secret" || again["nested"].(map[string]any)["k"] != "v" || again["tags"].([]any)[0] != "a" {
		t.Errorf("返回副本被外部修改污染内部状态: %#v", again)
	}

	if err := c.SetPluginMarketplace("official", "anthropics/claude-plugins-official"); err != nil {
		t.Fatalf("SetPluginMarketplace: %v", err)
	}
	if err := c.SetPluginMarketplace("local", "./market"); err != nil {
		t.Fatalf("SetPluginMarketplace local: %v", err)
	}
	markets := c.PluginMarketplaces()
	if markets["official"] != "anthropics/claude-plugins-official" || markets["local"] != "./market" {
		t.Errorf("PluginMarketplaces = %v", markets)
	}
	markets["official"] = "mutated"
	if c.PluginMarketplaces()["official"] != "anthropics/claude-plugins-official" {
		t.Error("PluginMarketplaces 应返回副本")
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, want := range []string{`"pluginUserConfig"`, `"marketplaces"`, `"name": "local"`, `"name": "official"`} {
		if !strings.Contains(text, want) {
			t.Errorf("config.json 缺少 %q:\n%s", want, text)
		}
	}

	// 重启加载：值完整恢复。
	reloaded := LoadConfigFrom(path)
	if got := reloaded.PluginUserConfig("demo"); !reflect.DeepEqual(got, input) {
		t.Errorf("重启后 userConfig = %#v, want %#v", got, input)
	}
	if got := reloaded.PluginMarketplaces(); len(got) != 2 ||
		got["official"] != "anthropics/claude-plugins-official" || got["local"] != "./market" {
		t.Errorf("重启后 PluginMarketplaces = %v", got)
	}

	// 空映射清除 userConfig。
	if err := reloaded.SetPluginUserConfig("demo", nil); err != nil {
		t.Fatal(err)
	}
	if reloaded.PluginUserConfig("demo") != nil {
		t.Error("空映射应清除 userConfig")
	}
	if got := LoadConfigFrom(path).PluginUserConfig("demo"); got != nil {
		t.Errorf("清除后加载仍返回配置: %v", got)
	}

	// 移除市场记录并落盘。
	if err := reloaded.RemovePluginMarketplace("local"); err != nil {
		t.Fatalf("RemovePluginMarketplace: %v", err)
	}
	if _, ok := reloaded.PluginMarketplaces()["local"]; ok {
		t.Error("移除后仍能读到 local")
	}
	if len(LoadConfigFrom(path).PluginMarketplaces()) != 1 {
		t.Error("移除未落盘")
	}

	// 参数校验。
	if err := reloaded.SetPluginUserConfig("", map[string]any{"x": 1}); err == nil {
		t.Error("空插件名应报错")
	}
	if err := reloaded.SetPluginMarketplace("", "x"); err == nil {
		t.Error("空市场名应报错")
	}
	if err := reloaded.SetPluginMarketplace("m", ""); err == nil {
		t.Error("空市场来源应报错")
	}
	if err := reloaded.RemovePluginMarketplace("missing"); err == nil {
		t.Error("移除不存在的市场应报错")
	}
}

// 配置文件中含噪声（空记录/空配置）时加载忽略而不报错。
func TestPluginSettingsLoadToleratesNoise(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	data := `{
		"marketplaces": [{"name":"","source":"x"},{"name":"m","source":""},{"name":"ok","source":"src"}],
		"pluginUserConfig": {"empty": {}, "demo": {"k": "v"}}
	}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	c := LoadConfigFrom(path)
	markets := c.PluginMarketplaces()
	if len(markets) != 1 || markets["ok"] != "src" {
		t.Errorf("市场噪声未过滤: %v", markets)
	}
	if c.PluginUserConfig("empty") != nil {
		t.Errorf("空配置应忽略: %v", c.PluginUserConfig("empty"))
	}
	if got := c.PluginUserConfig("demo"); got["k"] != "v" {
		t.Errorf("合法配置应保留: %v", got)
	}
}
