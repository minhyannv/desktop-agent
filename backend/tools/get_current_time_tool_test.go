package tools

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestGetCurrentTimeToolDefaultsToSystemLocal(t *testing.T) {
	fixed := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	tool := NewGetCurrentTimeTool()
	tool.now = func() time.Time { return fixed }

	local := fixed.In(time.Local)
	out, status := tool.Execute("")
	if status != ToolStatusSuccess {
		t.Fatalf("status = %v, want success", status)
	}
	for _, want := range []string{
		"Local time: " + local.Format("2006-01-02 15:04:05"),
		"ISO8601: " + local.Format(time.RFC3339),
		"Weekday: " + local.Weekday().String(),
		"Timezone: system local (",
		"UTC: 2026-12-18T12:00:00Z",
		"Unix: 1797595200",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("输出缺少 %q:\n%s", want, out)
		}
	}
}

func TestGetCurrentTimeToolAcceptsTimezoneParameter(t *testing.T) {
	// 2026-12-18 是星期五；UTC 16:30 = 上海次日 00:30（周六）。
	fixed := time.Date(2026, 12, 18, 16, 30, 45, 0, time.UTC)
	tool := NewGetCurrentTimeTool()
	tool.now = func() time.Time { return fixed }

	out, status := tool.Execute(`{"timezone":"Asia/Shanghai"}`)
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

func TestGetCurrentTimeToolRejectsInvalidTimezone(t *testing.T) {
	fixed := time.Date(2026, 12, 18, 4, 5, 6, 0, time.UTC)
	tool := NewGetCurrentTimeTool()
	tool.now = func() time.Time { return fixed }

	out, status := tool.Execute(`{"timezone":"Not/AZone"}`)
	if status != ToolStatusError {
		t.Fatalf("非法时区应返回错误，status = %v", status)
	}
	if !strings.Contains(out, "invalid timezone") || !strings.Contains(out, "Not/AZone") {
		t.Errorf("非法时区错误信息不完整:\n%s", out)
	}
}

func TestGetCurrentTimeToolRejectsMalformedArgs(t *testing.T) {
	tool := NewGetCurrentTimeTool()
	if _, status := tool.Execute("{bad"); status != ToolStatusError {
		t.Fatalf("非法 JSON 参数应返回错误，status = %v", status)
	}
}

func TestGetCurrentTimeToolDefinitionHasOptionalTimezone(t *testing.T) {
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
				Type       string                    `json:"type"`
				Properties map[string]map[string]any `json:"properties"`
				Required   []string                  `json:"required"`
			} `json:"parameters"`
		} `json:"function"`
	}
	if err := json.Unmarshal(raw, &def); err != nil {
		t.Fatal(err)
	}
	if def.Function.Name != "get_current_time" || def.Function.Description != tool.Description() {
		t.Errorf("Definition 异常: %s", raw)
	}
	if def.Function.Parameters.Type != "object" {
		t.Errorf("parameters.type = %q, want object", def.Function.Parameters.Type)
	}
	tz, ok := def.Function.Parameters.Properties["timezone"]
	if !ok || tz["type"] != "string" || !strings.Contains(tz["description"].(string), "IANA") {
		t.Errorf("timezone 应为可选字符串参数: %s", raw)
	}
	if len(def.Function.Parameters.Required) != 0 {
		t.Errorf("timezone 不应为必填参数: %v", def.Function.Parameters.Required)
	}
}
