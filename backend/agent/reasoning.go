package agent

import (
	"encoding/json"
	"strings"
)

// reasoningString 从思考字段值中取字符串；部分兼容端点把 reasoning 包成对象。
func reasoningString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case map[string]any:
		for _, key := range []string{"content", "text"} {
			if s, ok := x[key].(string); ok && s != "" {
				return s
			}
		}
	}
	return ""
}

// reasoningFromObject 从 message / delta 对象提取常见思考字段：
// DeepSeek 风格 reasoning_content、OpenRouter/Ollama 风格 reasoning、
// 以及部分端点的 thinking / reasoning_text。
func reasoningFromObject(m map[string]any) string {
	for _, key := range []string{"reasoning_content", "reasoning", "thinking", "reasoning_text"} {
		if s := reasoningString(m[key]); s != "" {
			return s
		}
	}
	return ""
}

// extractReasoningDelta 从流式 chunk 的原始 JSON 提取思考增量。
// SDK 类型未声明这些兼容字段，直接解析 RawJSON 才能兼容各端点。
func extractReasoningDelta(raw string) string {
	if raw == "" {
		return ""
	}
	var v struct {
		Choices []struct {
			Delta   map[string]any `json:"delta"`
			Message map[string]any `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal([]byte(raw), &v) != nil {
		return ""
	}
	var parts []string
	for _, c := range v.Choices {
		if s := reasoningFromObject(c.Delta); s != "" {
			parts = append(parts, s)
			continue
		}
		if s := reasoningFromObject(c.Message); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "")
}

// extractReasoningMessage 从非流式响应原始 JSON 的 choices[].message 提取思考内容。
func extractReasoningMessage(raw string) string {
	if raw == "" {
		return ""
	}
	var v struct {
		Choices []struct {
			Message map[string]any `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal([]byte(raw), &v) != nil {
		return ""
	}
	var parts []string
	for _, c := range v.Choices {
		if s := reasoningFromObject(c.Message); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "")
}
