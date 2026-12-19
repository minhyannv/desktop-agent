package tools

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestGetCurrentTimeToolFormatsConfiguredTimezone(t *testing.T) {
	// 2026-12-18 是星期五；UTC 16:30 = 上海次日 00:30（周六）。
	fixed := time.Date(2026, 12, 18, 16, 30, 45, 0, time.UTC)
	tool := NewGetCurrentTimeToolWithProvider(TimezoneFunc(func() string { return "Asia/Shanghai" }))
	tool.now = func() time.Time { return fixed }

	out, status := tool.Execute("{}")
	if status != ToolStatusSuccess {
		t.Fatalf("status = %v, want success", status)
	}
	for _, want := range []string{
		"Local time: 2026-12-19 00:30:45",
		"ISO8601: 2026-12-19T00:30:45+08:00",
		"Weekday: Saturday",
		"Timezone: Asia/Shanghai (CST)",
		"UTC: 2026-12-18T16:30:45Z",
		"Unix: 1797611445",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("输出缺少 %q:\n%s", want, out)
		}
	}
}

func TestGetCurrentTimeToolFollowsSystemWhenProviderEmpty(t *testing.T) {
	fixed := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	tool := NewGetCurrentTimeToolWithProvider(TimezoneFunc(func() string { return "" }))
	tool.now = func() time.Time { return fixed }

	out, _ := tool.Execute("")
	if !strings.Contains(out, "Timezone: system local (") {
		t.Errorf("未配置时区应标注 system local:\n%s", out)
	}
	if !strings.Contains(out, "UTC: 2026-12-18T12:00:00Z") {
		t.Errorf("UTC 输出异常:\n%s", out)
	}
}

func TestGetCurrentTimeToolInvalidProviderFallsBackToSystem(t *testing.T) {
	fixed := time.Date(2026, 12, 18, 4, 5, 6, 0, time.UTC)
	tool := NewGetCurrentTimeToolWithProvider(TimezoneFunc(func() string { return "Not/AZone" }))
	tool.now = func() time.Time { return fixed }

	out, status := tool.Execute("")
	if status != ToolStatusSuccess {
		t.Fatalf("非法时区不应导致工具失败: %v", status)
	}
	if !strings.Contains(out, "Timezone: system local (") {
		t.Errorf("非法时区应回退为系统本地时区:\n%s", out)
	}
}

func TestGetCurrentTimeToolReadsProviderEachCall(t *testing.T) {
	fixed := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	tz := "UTC"
	tool := NewGetCurrentTimeToolWithProvider(TimezoneFunc(func() string { return tz }))
	tool.now = func() time.Time { return fixed }

	out, _ := tool.Execute("")
	if !strings.Contains(out, "ISO8601: 2026-06-01T00:00:00Z") {
		t.Fatalf("初始时区输出异常:\n%s", out)
	}
	tz = "Asia/Shanghai"
	out, _ = tool.Execute("")
	if !strings.Contains(out, "ISO8601: 2026-06-01T08:00:00+08:00") {
		t.Errorf("provider 变化后应读取新时区（热生效）:\n%s", out)
	}
}

func TestGetCurrentTimeToolDefinitionHasNoParameters(t *testing.T) {
	tool := NewGetCurrentTimeTool()
	if tool.Name() != "get_current_time" {
		t.Fatalf("Name = %q", tool.Name())
	}
	raw, err := json.Marshal(tool.Definition())
	if err != nil {
		t.Fatal(err)
	}
	var def struct {
		Type     string `json:"type"`
		Function struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Parameters  struct {
				Type       string         `json:"type"`
				Properties map[string]any `json:"properties"`
			} `json:"parameters"`
		} `json:"function"`
	}
	if err := json.Unmarshal(raw, &def); err != nil {
		t.Fatal(err)
	}
	if def.Function.Name != "get_current_time" || def.Function.Description != tool.Description() {
		t.Errorf("Definition 异常: %s", raw)
	}
	if def.Function.Parameters.Type != "object" || len(def.Function.Parameters.Properties) != 0 {
		t.Errorf("get_current_time 不应有参数: %s", raw)
	}
}
