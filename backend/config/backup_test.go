package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestApplyBackupPreservesSecretsAndAppliesSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	c := LoadConfigFrom(path)
	if err := c.SetModels([]ModelConfig{{Name: "m1", BaseURL: "https://example.com/v1", APIKey: "sk-secret"}}, "m1"); err != nil {
		t.Fatal(err)
	}
	backup := map[string]any{
		"model": map[string]any{
			"active": "m1",
			"models": []map[string]any{{"name": "m1", "baseUrl": "https://new.example.com/v1", "apiKey": ""}},
		},
		"timezone":      "Asia/Shanghai",
		"theme":         "dark",
		"language":      "en",
		"disabledTools": []string{"bash"},
	}
	raw, _ := json.Marshal(backup)
	if err := c.ApplyBackup(raw); err != nil {
		t.Fatalf("ApplyBackup: %v", err)
	}
	info := c.LLMInfo()
	if info.APIKey != "sk-secret" {
		t.Errorf("API key lost after backup import: %q", info.APIKey)
	}
	if info.BaseURL != "https://new.example.com/v1" {
		t.Errorf("base URL not restored: %q", info.BaseURL)
	}
	if c.TimezoneInfo() != "Asia/Shanghai" || c.UIPreferencesInfo().Theme != "dark" ||
		c.UIPreferencesInfo().Language != "en" || c.IsToolEnabled("bash") {
		t.Errorf("settings not restored: tz=%q prefs=%+v bashEnabled=%v",
			c.TimezoneInfo(), c.UIPreferencesInfo(), c.IsToolEnabled("bash"))
	}
	// 磁盘上仍保留密钥（本机原有配置）。
	data, _ := os.ReadFile(path)
	if len(data) == 0 {
		t.Error("config file empty")
	}
}

func TestApplyBackupRestoresModelsFallbackAndPreservesMCPCredentials(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	c := LoadConfigFrom(path)
	if err := c.SetModels([]ModelConfig{
		{Name: "disabled", BaseURL: "https://a/v1", APIKey: "k1"},
		{Name: "keep", BaseURL: "https://old/v1", APIKey: "keep-secret"},
	}, "keep"); err != nil {
		t.Fatal(err)
	}
	if err := c.SetMCPServer("remote", MCPServerConfig{
		Transport: TransportHTTP,
		URL:       "https://old.example/mcp",
		Headers:   map[string]string{"Authorization": "Bearer cur-token", "X-Static": "one"},
		Env:       []string{"API_KEY=cur-env", "PLAIN=kept"},
	}); err != nil {
		t.Fatal(err)
	}
	backup := map[string]any{
		"model": map[string]any{
			// 备份 active 指向已停用模型，应回退到第一个可用项。
			"active": "disabled",
			"models": []map[string]any{
				{"name": "disabled", "baseUrl": "https://a/v1", "apiKey": "", "disabled": true},
				{"name": "new-model", "baseUrl": "https://new/v1", "apiKey": "", "keychain": false},
				{"name": "keep", "baseUrl": "https://new/v1", "apiKey": "", "headers": map[string]string{"X-A": "b"}},
			},
		},
		"mcpServers": map[string]any{
			"remote": map[string]any{
				"transport": "http",
				"url":       "https://new.example/mcp",
				"enabled":   true,
				"headers":   map[string]string{"Authorization": "", "X-Static": "two"},
				"env":       []string{"API_KEY=", "BADLINE", "PLAIN=from-backup", "NEW=value"},
			},
		},
	}
	raw, _ := json.Marshal(backup)
	if err := c.ApplyBackup(raw); err != nil {
		t.Fatalf("ApplyBackup: %v", err)
	}
	info := c.LLMInfo()
	// active 不能指向 disabled，且无密钥的新模型被跳过：应回退到 keep。
	if info.Model != "keep" {
		t.Fatalf("active = %q, want keep", info.Model)
	}
	if info.APIKey != "keep-secret" || info.BaseURL != "https://new/v1" {
		t.Fatalf("模型合并结果不对: %+v", info)
	}
	// 新模型缺密钥且本机不存在，应被跳过；disabled 保留但不可设为 active。
	foundDisabled, foundNew := false, false
	for _, m := range c.LLMInfo().Models {
		if m.Name == "disabled" {
			foundDisabled = true
		}
		if m.Name == "new-model" {
			foundNew = true
		}
	}
	if !foundDisabled || foundNew {
		t.Fatalf("models = %+v", c.LLMInfo().Models)
	}

	servers := c.MCPServerConfigs()
	sc := servers["remote"]
	if sc == nil {
		t.Fatal("MCP server missing after backup import")
	}
	if sc.Headers["Authorization"] != "Bearer cur-token" || sc.Headers["X-Static"] != "two" {
		t.Fatalf("headers 合并错误: %+v", sc.Headers)
	}
	envWant := []string{"API_KEY=cur-env", "PLAIN=from-backup", "NEW=value"}
	if len(sc.Env) != len(envWant) {
		t.Fatalf("env = %+v", sc.Env)
	}
	for i := range envWant {
		if sc.Env[i] != envWant[i] {
			t.Fatalf("env[%d] = %q, want %q", i, sc.Env[i], envWant[i])
		}
	}
}

func TestApplyBackupPreservesModelHeaderSecretsBySameKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	c := LoadConfigFrom(path)
	if err := c.SetModels([]ModelConfig{{
		Name: "m1", BaseURL: "https://example.com/v1", APIKey: "sk-secret",
		Headers: map[string]string{"Authorization": "Bearer local-token", "X-Static": "old"},
	}}, "m1"); err != nil {
		t.Fatal(err)
	}
	backup := map[string]any{
		"model": map[string]any{
			"active": "m1",
			"models": []map[string]any{{
				"name": "m1", "baseUrl": "https://new.example.com/v1", "apiKey": "",
				"headers": map[string]string{"Authorization": "", "X-Static": "new", "X-New": "1"},
			}},
		},
	}
	raw, _ := json.Marshal(backup)
	if err := c.ApplyBackup(raw); err != nil {
		t.Fatalf("ApplyBackup: %v", err)
	}
	m := c.LLMInfo().Active
	if m.Headers["Authorization"] != "Bearer local-token" || m.Headers["X-Static"] != "new" || m.Headers["X-New"] != "1" {
		t.Fatalf("headers merge = %+v", m.Headers)
	}
}
