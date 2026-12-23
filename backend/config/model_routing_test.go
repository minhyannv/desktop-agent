package config

import (
	"path/filepath"
	"testing"
)

func TestModelIDAndRoutingConfig(t *testing.T) {
	c := LoadConfigFrom(filepath.Join(t.TempDir(), "config.json"))
	if err := c.SetModels([]ModelConfig{
		{Name: "primary", ModelID: "api-primary", BaseURL: "https://a/v1", APIKey: "k1"},
		{Name: "backup", BaseURL: "https://b/v1", APIKey: "k2"},
	}, "primary"); err != nil {
		t.Fatal(err)
	}
	info := c.LLMInfo()
	if info.Active.RequestModel() != "api-primary" {
		t.Errorf("RequestModel = %q", info.Active.RequestModel())
	}
	if info.Models[1].RequestModel() != "backup" {
		t.Errorf("ModelID default should fall back to Name: %q", info.Models[1].RequestModel())
	}
	if err := c.SetModelRouting("backup", "primary", []string{"backup", "backup", "primary", ""}); err != nil {
		t.Fatal(err)
	}
	routing := c.ModelRoutingInfo()
	if routing.UtilityModel != "backup" || routing.SubagentModel != "primary" ||
		len(routing.FallbackModels) != 1 || routing.FallbackModels[0] != "backup" {
		t.Errorf("routing = %+v", routing)
	}
	if err := c.SetModelRouting("missing", "", nil); err == nil {
		t.Error("unknown utility model should fail")
	}
	if err := c.SetSessionModel("s1", "backup"); err != nil {
		t.Fatal(err)
	}
	if c.SessionModel("s1") != "backup" || c.SessionModel("s2") != "primary" {
		t.Errorf("session model override failed")
	}
	if err := c.SetSessionModel("s1", "primary"); err != nil {
		t.Fatal(err)
	}
	if c.SessionModel("s1") != "primary" {
		t.Errorf("setting active should clear override")
	}
	// 删除模型后路由/会话覆盖自动清理。
	if err := c.SetSessionModel("s1", "backup"); err != nil {
		t.Fatal(err)
	}
	if err := c.SetModels([]ModelConfig{
		{Name: "primary", BaseURL: "https://a/v1", APIKey: "k1"},
	}, "primary"); err != nil {
		t.Fatal(err)
	}
	if c.ModelRoutingInfo().UtilityModel != "" || c.SessionModel("s1") != "primary" {
		t.Errorf("routing not cleaned after model removal: %+v", c.ModelRoutingInfo())
	}
}

func TestModelHealthCircuitBreakerAndBudget(t *testing.T) {
	c := LoadConfigFrom(filepath.Join(t.TempDir(), "config.json"))
	if err := c.SetModels([]ModelConfig{
		{Name: "m1", BaseURL: "https://a/v1", APIKey: "k1"},
		{Name: "m2", BaseURL: "https://b/v1", APIKey: "k2"},
	}, "m1"); err != nil {
		t.Fatal(err)
	}
	c.RecordModelFailure("m1", "boom")
	if c.IsModelUnavailable("m1") {
		t.Error("one failure should not open circuit")
	}
	c.RecordModelFailure("m1", "boom2")
	if !c.IsModelUnavailable("m1") {
		t.Error("two failures should open circuit")
	}
	health := c.ModelHealth()
	if len(health) != 2 || !health[0].Unavailable || health[0].Failures != 2 || health[0].LastError != "boom2" {
		t.Errorf("health = %+v", health)
	}
	c.RecordModelSuccess("m1")
	if c.IsModelUnavailable("m1") {
		t.Error("success should reset health")
	}
	if err := c.SetUsageBudget(1.5, 0.5); err != nil {
		t.Fatal(err)
	}
	if b := c.UsageBudget(); b.DailyUSD != 1.5 || b.SessionUSD != 0.5 {
		t.Errorf("budget = %+v", b)
	}
	if err := c.SetUsageBudget(-1, 0); err == nil {
		t.Error("negative budget should fail")
	}
}

func TestModelConfigValidationNewFields(t *testing.T) {
	c := LoadConfigFrom(filepath.Join(t.TempDir(), "config.json"))
	if err := c.SetModels([]ModelConfig{{
		Name: "m", BaseURL: "https://x/v1", APIKey: "k", APIKind: "bogus",
	}}, "m"); err == nil {
		t.Error("invalid apiKind should fail")
	}
	if err := c.SetModels([]ModelConfig{{
		Name: "m", BaseURL: "https://x/v1", APIKey: "k", ProxyURL: "ftp://bad",
	}}, "m"); err == nil {
		t.Error("invalid proxy should fail")
	}
	if err := c.SetModels([]ModelConfig{{
		Name: "m", BaseURL: "https://x/v1", APIKey: "k", Headers: map[string]string{"X-Test": "ok"},
		APIKind: "anthropic", Currency: "", Stop: []string{"END"},
	}}, "m"); err != nil {
		t.Fatalf("valid model failed: %v", err)
	}
	m := c.LLMInfo().Active
	if m.Currency != "USD" || m.APIKind != "anthropic" || m.Headers["X-Test"] != "ok" {
		t.Errorf("normalized model = %+v", m)
	}
}
