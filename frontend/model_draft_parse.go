package frontend

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"

	"desktop-agent/backend"
)

func formatOptionalFloat(v *float64) string {
	if v == nil {
		return ""
	}
	return strconv.FormatFloat(*v, 'f', -1, 64)
}

func formatOptionalInt(v *int) string {
	if v == nil {
		return ""
	}
	return strconv.Itoa(*v)
}

func formatOptionalSeed(v *int64) string {
	if v == nil {
		return ""
	}
	return strconv.FormatInt(*v, 10)
}

func formatOptionalPositive(v int) string {
	if v <= 0 {
		return ""
	}
	return strconv.Itoa(v)
}

func findProviderPreset(id string) *providerPreset {
	for i := range providerPresets {
		if providerPresets[i].ID == id {
			return &providerPresets[i]
		}
	}
	return nil
}

// providerDisplayLabel 按当前界面语言显示 Provider 名称；草稿中的 label 保持中文规范值，
// 只在渲染时翻译（含「自定义 N」这类带序号的自定义 Provider）。
func providerDisplayLabel(label string) string {
	if strings.HasPrefix(label, "自定义 ") {
		return trText("自定义 ") + strings.TrimPrefix(label, "自定义 ")
	}
	return trText(label)
}

// providerKindAndLabel 把持久化/草稿中的 Provider 标识解析为模板类型与展示名（规范中文值）。
func providerKindAndLabel(id string) (string, string) {
	id = strings.TrimSpace(id)
	if p := findProviderPreset(id); p != nil {
		return p.ID, p.Label
	}
	if id == "" || id == "custom" {
		return "custom", "自定义"
	}
	if strings.HasPrefix(id, "custom-") {
		if suffix := strings.TrimPrefix(id, "custom-"); suffix != "" {
			return "custom", "自定义 " + suffix
		}
	}
	return "custom", id
}

// inferProviderID 用于旧配置（未记录 provider）：按协议与 BaseURL 推断所属 Provider。
func inferProviderID(m backend.ModelEntry) string {
	switch strings.ToLower(strings.TrimSpace(m.APIKind)) {
	case "anthropic":
		return "anthropic"
	case "azure":
		return "azure"
	}
	norm := strings.TrimRight(strings.TrimSpace(m.BaseURL), "/")
	if norm != "" {
		for _, p := range providerPresets {
			if strings.TrimRight(p.BaseURL, "/") == norm {
				return p.ID
			}
		}
	}
	return "custom"
}

// formatOptionalPositiveIntPtr 仅对正整数指针输出文本；nil 或非正值返回空串。
func formatOptionalPositiveIntPtr(v *int) string {
	if v == nil || *v <= 0 {
		return ""
	}
	return strconv.Itoa(*v)
}

func formatHeadersText(headers map[string]string) string {
	if len(headers) == 0 {
		return ""
	}
	keys := make([]string, 0, len(headers))
	for k := range headers {
		keys = append(keys, k)
	}
	sortStrings(keys)
	lines := make([]string, 0, len(keys))
	for _, k := range keys {
		lines = append(lines, k+": "+headers[k])
	}
	return strings.Join(lines, "\n")
}

func formatExtraBody(v map[string]any) string {
	if len(v) == 0 {
		return ""
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return ""
	}
	return string(data)
}

func parseHeadersText(raw string) (map[string]string, string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, ""
	}
	out := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		idx := strings.Index(line, ":")
		if idx <= 0 {
			return nil, trText("请求头格式应为每行一条 Key: Value")
		}
		k := strings.TrimSpace(line[:idx])
		v := strings.TrimSpace(line[idx+1:])
		if k == "" || strings.ContainsAny(k, "\r\n") || strings.ContainsAny(v, "\r\n") {
			return nil, trText("请求头包含非法字符")
		}
		out[k] = v
	}
	if len(out) == 0 {
		return nil, ""
	}
	return out, ""
}

func parseExtraBody(raw string) (map[string]any, string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, ""
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil, trText("额外请求体必须是 JSON 对象")
	}
	if len(m) == 0 {
		return nil, ""
	}
	return m, ""
}

func splitListText(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '\n' || r == '\r'
	})
	out := make([]string, 0, len(fields))
	seen := map[string]bool{}
	for _, f := range fields {
		f = strings.TrimSpace(f)
		if f == "" || seen[f] {
			continue
		}
		seen[f] = true
		out = append(out, f)
	}
	return out
}

func parseOptionalFloat(raw, label string) (*float64, string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, ""
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return nil, label + trText(" 必须是数字")
	}
	return &v, ""
}

func parseOptionalInt(raw, label string) (*int, string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, ""
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return nil, label + trText(" 必须是整数")
	}
	return &v, ""
}

func parseOptionalSeed(raw, label string) (*int64, string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, ""
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return nil, label + trText(" 必须是整数")
	}
	return &v, ""
}
