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
