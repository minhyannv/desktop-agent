package config

import (
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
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
	if err := c.SetSubagentModel("primary"); err != nil {
		t.Fatal(err)
	}
	if got := c.DefaultSubagentModel(); got != "primary" {
		t.Errorf("subagent model = %q", got)
	}
	if err := c.SetSubagentModel("missing"); err == nil {
		t.Error("unknown subagent model should fail")
	}
	if err := c.SetSubagentModel(""); err != nil || c.DefaultSubagentModel() != "" {
		t.Errorf("clearing subagent model failed: err=%v model=%q", err, c.DefaultSubagentModel())
	}
	if err := c.SetSubagentModel("primary"); err != nil {
		t.Fatal(err)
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
	// 删除模型后默认子代理模型与会话覆盖自动清理。
	if err := c.SetSessionModel("s1", "backup"); err != nil {
		t.Fatal(err)
	}
	if err := c.SetSubagentModel("backup"); err != nil {
		t.Fatal(err)
	}
	if err := c.SetModels([]ModelConfig{
		{Name: "primary", BaseURL: "https://a/v1", APIKey: "k1"},
	}, "primary"); err != nil {
		t.Fatal(err)
	}
	if c.DefaultSubagentModel() != "" || c.SessionModel("s1") != "primary" {
		t.Errorf("model selection not cleaned after model removal: subagent=%q session=%q", c.DefaultSubagentModel(), c.SessionModel("s1"))
	}
	// SetModelsAndSubagentModel 带默认子代理模型时同样要清理失效的会话覆盖。
	if err := c.SetModels([]ModelConfig{
		{Name: "primary", BaseURL: "https://a/v1", APIKey: "k1"},
		{Name: "backup", BaseURL: "https://b/v1", APIKey: "k2"},
	}, "primary"); err != nil {
		t.Fatal(err)
	}
	if err := c.SetSessionModel("s1", "backup"); err != nil {
		t.Fatal(err)
	}
	if err := c.SetModelsAndSubagentModel([]ModelConfig{
		{Name: "primary", BaseURL: "https://a/v1", APIKey: "k1"},
	}, "primary", "primary"); err != nil {
		t.Fatal(err)
	}
	if c.DefaultSubagentModel() != "primary" || c.SessionModel("s1") != "primary" {
		t.Errorf("SetModelsAndSubagentModel 未清理会话覆盖: subagent=%q session=%q", c.DefaultSubagentModel(), c.SessionModel("s1"))
	}
}

func TestModelHealthCircuitBreaker(t *testing.T) {
	c := LoadConfigFrom(filepath.Join(t.TempDir(), "config.json"))
	if err := c.SetModels([]ModelConfig{
		{Name: "m1", BaseURL: "https://a/v1", APIKey: "k1"},
		{Name: "m2", BaseURL: "https://b/v1", APIKey: "k2"},
	}, "m1"); err != nil {
		t.Fatal(err)
	}
	h := NewModelHealthTracker()
	h.RecordModelFailure("m1", "boom")
	if h.IsModelUnavailable("m1") {
		t.Error("one failure should not open circuit")
	}
	h.RecordModelFailure("m1", "boom2")
	if !h.IsModelUnavailable("m1") {
		t.Error("two failures should open circuit")
	}
	health := h.Snapshot(c.LLMInfo().Models)
	if len(health) != 2 || !health[0].Unavailable || health[0].Failures != 2 || health[0].LastError != "boom2" {
		t.Errorf("health = %+v", health)
	}
	h.RecordModelSuccess("m1")
	if h.IsModelUnavailable("m1") {
		t.Error("success should reset health")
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
		APIKind: "anthropic", Stop: []string{"END"},
	}}, "m"); err != nil {
		t.Fatalf("valid model failed: %v", err)
	}
	m := c.LLMInfo().Active
	if m.APIKind != "anthropic" || m.Headers["X-Test"] != "ok" {
		t.Errorf("normalized model = %+v", m)
	}
}

func TestSetActiveModelRejectsDisabled(t *testing.T) {
	c := LoadConfigFrom(filepath.Join(t.TempDir(), "config.json"))
	if err := c.SetModels([]ModelConfig{
		{Name: "a", BaseURL: "https://a/v1", APIKey: "k"},
		{Name: "b", BaseURL: "https://b/v1", APIKey: "k", Disabled: true},
	}, "a"); err != nil {
		t.Fatal(err)
	}
	if err := c.SetActiveModel("b"); err == nil {
		t.Error("停用模型不应允许设为当前模型")
	}
	if got := c.LLMInfo().Model; got != "a" {
		t.Errorf("active = %q, want a", got)
	}
}

func TestRecordModelFailureTruncatesRunes(t *testing.T) {
	c := LoadConfigFrom(filepath.Join(t.TempDir(), "config.json"))
	if err := c.SetModels([]ModelConfig{{Name: "m", BaseURL: "https://x/v1", APIKey: "k"}}, "m"); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("中", 250)
	h := NewModelHealthTracker()
	h.RecordModelFailure("m", long)
	health := h.Snapshot(c.LLMInfo().Models)
	if len(health) != 1 {
		t.Fatalf("health = %+v", health)
	}
	if !utf8.ValidString(health[0].LastError) {
		t.Fatalf("LastError 非合法 UTF-8: %q", health[0].LastError)
	}
	if got := utf8.RuneCountInString(health[0].LastError); got > 201 {
		t.Fatalf("LastError 截断后 rune 数 = %d", got)
	}
}

func TestModelSelectionPersistsAcrossReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	c := LoadConfigFrom(path)
	if err := c.SetModels([]ModelConfig{
		{Name: "primary", BaseURL: "https://a/v1", APIKey: "k1"},
		{Name: "backup", BaseURL: "https://b/v1", APIKey: "k2"},
	}, "primary"); err != nil {
		t.Fatal(err)
	}
	if err := c.SetSubagentModel("primary"); err != nil {
		t.Fatal(err)
	}
	if err := c.SetSessionModel("s1", "backup"); err != nil {
		t.Fatal(err)
	}
	reloaded := LoadConfigFrom(path)
	if got := reloaded.DefaultSubagentModel(); got != "primary" {
		t.Fatalf("subagent model lost after reload: %q", got)
	}
	if got := reloaded.SessionModel("s1"); got != "backup" {
		t.Fatalf("session model lost after reload: %q", got)
	}
}
