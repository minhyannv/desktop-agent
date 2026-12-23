package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"desktop-agent/backend/config"

	"github.com/openai/openai-go/v3"
)

const maxRawResponseBytes = 16 << 20

// anthropicThinkingField 是 assistant 消息参数上的私有扩展字段，保存 Anthropic
// 响应带回的 thinking block（含 signature），供下一轮 convertAnthropicMessages 原样回放。
const anthropicThinkingField = "anthropic_thinking_blocks"

// callRawModel 分发 anthropic / responses 协议的原生非流式适配器。
func callRawModel(ctx context.Context, cfg config.ModelConfig, system string,
	msgs []openai.ChatCompletionMessageParamUnion, toolDefs []openai.ChatCompletionToolUnionParam,
	maxTokens int64) (*openai.ChatCompletion, error) {
	switch strings.ToLower(strings.TrimSpace(cfg.APIKind)) {
	case config.APIKindAnthropic:
		return callAnthropic(ctx, cfg, system, msgs, toolDefs, maxTokens)
	case config.APIKindResponses:
		return callResponses(ctx, cfg, system, msgs, toolDefs, maxTokens)
	default:
		return nil, fmt.Errorf("unsupported raw API kind %q", cfg.APIKind)
	}
}

func rawJSONMap(v any) map[string]any {
	data, err := json.Marshal(v)
	if err != nil {
		return map[string]any{}
	}
	var m map[string]any
	if json.Unmarshal(data, &m) != nil {
		return map[string]any{}
	}
	return m
}

func contentText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []any:
		var parts []string
		for _, item := range x {
			if m, ok := item.(map[string]any); ok {
				if t, ok := m["text"].(string); ok && t != "" {
					parts = append(parts, t)
				}
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func parseDataURL(u string) (mediaType, data string, ok bool) {
	if !strings.HasPrefix(u, "data:") {
		return "", "", false
	}
	rest := strings.TrimPrefix(u, "data:")
	idx := strings.Index(rest, ",")
	if idx < 0 {
		return "", "", false
	}
	meta := rest[:idx]
	data = rest[idx+1:]
	mediaType = strings.Split(meta, ";")[0]
	if mediaType == "" {
		mediaType = "image/png"
	}
	return mediaType, data, true
}

func rawToolDefsAnthropic(toolDefs []openai.ChatCompletionToolUnionParam) []any {
	out := make([]any, 0, len(toolDefs))
	for _, def := range toolDefs {
		raw := rawJSONMap(def)
		fn, _ := raw["function"].(map[string]any)
		if fn == nil {
			continue
		}
		name, _ := fn["name"].(string)
		if name == "" {
			continue
		}
		item := map[string]any{"name": name}
		if desc, ok := fn["description"].(string); ok && desc != "" {
			item["description"] = desc
		}
		if params, ok := fn["parameters"]; ok {
			item["input_schema"] = params
		} else {
			item["input_schema"] = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		out = append(out, item)
	}
	return out
}

func anthropicUserBlocks(content any) []any {
	switch x := content.(type) {
	case string:
		if x == "" {
			return nil
		}
		return []any{map[string]any{"type": "text", "text": x}}
	case []any:
		var blocks []any
		for _, item := range x {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			switch m["type"] {
			case "text":
				if t, _ := m["text"].(string); t != "" {
					blocks = append(blocks, map[string]any{"type": "text", "text": t})
				}
			case "image_url":
				iu, _ := m["image_url"].(map[string]any)
				urlStr, _ := iu["url"].(string)
				if urlStr == "" {
					continue
				}
				if mediaType, data, ok := parseDataURL(urlStr); ok {
					blocks = append(blocks, map[string]any{"type": "image", "source": map[string]any{
						"type": "base64", "media_type": mediaType, "data": data,
					}})
				} else {
					blocks = append(blocks, map[string]any{"type": "image", "source": map[string]any{
						"type": "url", "url": urlStr,
					}})
				}
			case "input_audio":
				format := ""
				if ia, ok := m["input_audio"].(map[string]any); ok {
					format, _ = ia["format"].(string)
				}
				note := "[音频附件未发送：Anthropic Messages 协议暂不支持音频输入]"
				if format != "" {
					note = "[音频附件（" + format + "）未发送：Anthropic Messages 协议暂不支持音频输入]"
				}
				blocks = append(blocks, map[string]any{"type": "text", "text": note})
			}
		}
		return blocks
	}
	return nil
}

func convertAnthropicMessages(msgs []openai.ChatCompletionMessageParamUnion) ([]any, []string) {
	var out []any
	var system []string
	appendMsg := func(role string, blocks []any) {
		if len(blocks) == 0 {
			return
		}
		if n := len(out); n > 0 {
			if last, ok := out[n-1].(map[string]any); ok && last["role"] == role {
				if existing, ok := last["content"].([]any); ok {
					last["content"] = append(existing, blocks...)
					return
				}
			}
		}
		out = append(out, map[string]any{"role": role, "content": blocks})
	}
	for _, m := range msgs {
		raw := rawJSONMap(m)
		role, _ := raw["role"].(string)
		switch role {
		case "system", "developer":
			if t := contentText(raw["content"]); t != "" {
				system = append(system, t)
			}
		case "user":
			appendMsg("user", anthropicUserBlocks(raw["content"]))
		case "assistant":
			var blocks []any
			if thinkingBlocks, ok := raw[anthropicThinkingField].([]any); ok {
				for _, item := range thinkingBlocks {
					tb, ok := item.(map[string]any)
					if !ok {
						continue
					}
					blockType, _ := tb["type"].(string)
					if blockType == "redacted_thinking" {
						data, _ := tb["data"].(string)
						if data == "" {
							continue
						}
						blocks = append(blocks, map[string]any{
							"type": "redacted_thinking", "data": data,
						})
						continue
					}
					thinking, _ := tb["thinking"].(string)
					signature, _ := tb["signature"].(string)
					if thinking == "" && signature == "" {
						continue
					}
					blocks = append(blocks, map[string]any{
						"type": "thinking", "thinking": thinking, "signature": signature,
					})
				}
			}
			if t := contentText(raw["content"]); t != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": t})
			}
			if tcs, ok := raw["tool_calls"].([]any); ok {
				for _, item := range tcs {
					tc, _ := item.(map[string]any)
					fn, _ := tc["function"].(map[string]any)
					name, _ := fn["name"].(string)
					id, _ := tc["id"].(string)
					argsStr, _ := fn["arguments"].(string)
					input := map[string]any{}
					if strings.TrimSpace(argsStr) != "" {
						if json.Unmarshal([]byte(argsStr), &input) != nil {
							input = map[string]any{"_raw": argsStr}
						}
					}
					blocks = append(blocks, map[string]any{
						"type": "tool_use", "id": id, "name": name, "input": input,
					})
				}
			}
			appendMsg("assistant", blocks)
		case "tool":
			id, _ := raw["tool_call_id"].(string)
			text := contentText(raw["content"])
			appendMsg("user", []any{map[string]any{
				"type": "tool_result", "tool_use_id": id, "content": text,
			}})
		}
	}
	return out, system
}

func callAnthropic(ctx context.Context, cfg config.ModelConfig, system string,
	msgs []openai.ChatCompletionMessageParamUnion, toolDefs []openai.ChatCompletionToolUnionParam,
	maxTokens int64) (*openai.ChatCompletion, error) {
	base := strings.TrimSpace(cfg.BaseURL)
	if base == "" {
		base = "https://api.anthropic.com/v1"
	}
	endpoint := strings.TrimRight(base, "/") + "/messages"
	converted, systemParts := convertAnthropicMessages(msgs)
	if strings.TrimSpace(system) != "" {
		systemParts = append([]string{system}, systemParts...)
	}
	body := map[string]any{
		"model":      cfg.RequestModel(),
		"max_tokens": maxTokens,
		"messages":   converted,
	}
	if len(systemParts) > 0 {
		body["system"] = strings.Join(systemParts, "\n\n")
	}
	if cfg.Temperature != nil {
		body["temperature"] = *cfg.Temperature
	}
	if cfg.TopP != nil {
		body["top_p"] = *cfg.TopP
	}
	if len(cfg.Stop) > 0 {
		body["stop_sequences"] = cfg.Stop
	}
	if tools := rawToolDefsAnthropic(toolDefs); len(tools) > 0 {
		body["tools"] = tools
		switch cfg.ToolChoice {
		case "auto":
			body["tool_choice"] = map[string]any{"type": "auto"}
		case "required":
			body["tool_choice"] = map[string]any{"type": "any"}
		case "none":
			body["tool_choice"] = map[string]any{"type": "none"}
		}
	}
	if cfg.ReasoningBudget != nil && *cfg.ReasoningBudget > 0 {
		body["thinking"] = map[string]any{"type": "enabled", "budget_tokens": *cfg.ReasoningBudget}
	}
	for k, v := range cfg.ExtraBody {
		if strings.TrimSpace(k) != "" {
			body[k] = v
		}
	}
	rawResp, err := doRawJSON(ctx, cfg, endpoint, body, map[string]string{
		"x-api-key":         cfg.APIKey,
		"anthropic-version": "2023-06-01",
	})
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Content []struct {
			Type      string `json:"type"`
			Text      string `json:"text"`
			Thinking  string `json:"thinking"`
			Signature string `json:"signature"`
			Data      string `json:"data"`
			ID        string `json:"id"`
			Name      string `json:"name"`
			Input     any    `json:"input"`
		} `json:"content"`
		StopReason string `json:"stop_reason"`
		Usage      struct {
			InputTokens              int64 `json:"input_tokens"`
			OutputTokens             int64 `json:"output_tokens"`
			CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
			CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(rawResp, &parsed); err != nil {
		return nil, fmt.Errorf("解析 anthropic 响应失败：%w", err)
	}
	var text, thinking strings.Builder
	var thinkingBlocks []any
	var toolCalls []any
	for _, block := range parsed.Content {
		switch block.Type {
		case "text":
			text.WriteString(block.Text)
		case "thinking":
			thinking.WriteString(block.Thinking)
			thinkingBlocks = append(thinkingBlocks, map[string]any{
				"type": "thinking", "thinking": block.Thinking, "signature": block.Signature,
			})
		case "redacted_thinking":
			if block.Data != "" {
				thinkingBlocks = append(thinkingBlocks, map[string]any{
					"type": "redacted_thinking", "data": block.Data,
				})
			}
		case "tool_use":
			args, _ := json.Marshal(block.Input)
			toolCalls = append(toolCalls, map[string]any{
				"id": block.ID, "type": "function",
				"function": map[string]any{"name": block.Name, "arguments": string(args)},
			})
		}
	}
	finish := "stop"
	switch parsed.StopReason {
	case "max_tokens":
		finish = "length"
	case "tool_use":
		finish = "tool_calls"
	}
	message := map[string]any{"role": "assistant", "content": text.String()}
	if thinking.Len() > 0 {
		message["reasoning_content"] = thinking.String()
	}
	if len(thinkingBlocks) > 0 {
		message[anthropicThinkingField] = thinkingBlocks
	}
	if len(toolCalls) > 0 {
		message["tool_calls"] = toolCalls
	}
	// Anthropic 的 input_tokens 不含缓存读取/写入，而归一化后的 prompt_tokens
	// 与 OpenAI 口径一致，应包含总输入（未缓存 + 缓存读取 + 缓存写入）。
	promptTokens := parsed.Usage.InputTokens + parsed.Usage.CacheReadInputTokens + parsed.Usage.CacheCreationInputTokens
	cachedTokens := parsed.Usage.CacheReadInputTokens + parsed.Usage.CacheCreationInputTokens
	return chatCompletionFromMap(map[string]any{
		"id": "anthropic", "object": "chat.completion", "created": time.Now().Unix(),
		"model": cfg.RequestModel(),
		"choices": []any{map[string]any{
			"index": 0, "finish_reason": finish, "message": message,
		}},
		"usage": map[string]any{
			"prompt_tokens": promptTokens, "completion_tokens": parsed.Usage.OutputTokens,
			"total_tokens":          promptTokens + parsed.Usage.OutputTokens,
			"prompt_tokens_details": map[string]any{"cached_tokens": cachedTokens},
		},
	})
}

func rawToolDefsResponses(toolDefs []openai.ChatCompletionToolUnionParam) []any {
	out := make([]any, 0, len(toolDefs))
	for _, def := range toolDefs {
		raw := rawJSONMap(def)
		fn, _ := raw["function"].(map[string]any)
		if fn == nil {
			continue
		}
		name, _ := fn["name"].(string)
		if name == "" {
			continue
		}
		item := map[string]any{"type": "function", "name": name}
		if desc, ok := fn["description"].(string); ok && desc != "" {
			item["description"] = desc
		}
		if params, ok := fn["parameters"]; ok {
			item["parameters"] = params
		}
		out = append(out, item)
	}
	return out
}

func responsesInput(msgs []openai.ChatCompletionMessageParamUnion, system string) ([]any, string) {
	var input []any
	var instructions []string
	if strings.TrimSpace(system) != "" {
		instructions = append(instructions, system)
	}
	for _, m := range msgs {
		raw := rawJSONMap(m)
		role, _ := raw["role"].(string)
		switch role {
		case "system", "developer":
			if t := contentText(raw["content"]); t != "" {
				instructions = append(instructions, t)
			}
		case "user":
			content := raw["content"]
			switch x := content.(type) {
			case string:
				input = append(input, map[string]any{"role": "user", "content": x})
			case []any:
				var parts []any
				for _, item := range x {
					part, ok := item.(map[string]any)
					if !ok {
						continue
					}
					switch part["type"] {
					case "text":
						if t, _ := part["text"].(string); t != "" {
							parts = append(parts, map[string]any{"type": "input_text", "text": t})
						}
					case "image_url":
						iu, _ := part["image_url"].(map[string]any)
						if u, _ := iu["url"].(string); u != "" {
							parts = append(parts, map[string]any{"type": "input_image", "image_url": u})
						}
					case "input_audio":
						format := ""
						if ia, ok := part["input_audio"].(map[string]any); ok {
							format, _ = ia["format"].(string)
						}
						note := "[音频附件未发送：当前 Responses 适配暂不支持音频输入]"
						if format != "" {
							note = "[音频附件（" + format + "）未发送：当前 Responses 适配暂不支持音频输入]"
						}
						parts = append(parts, map[string]any{"type": "input_text", "text": note})
					}
				}
				input = append(input, map[string]any{"role": "user", "content": parts})
			}
		case "assistant":
			if t := contentText(raw["content"]); t != "" {
				input = append(input, map[string]any{"role": "assistant", "content": t})
			}
			if tcs, ok := raw["tool_calls"].([]any); ok {
				for _, item := range tcs {
					tc, _ := item.(map[string]any)
					fn, _ := tc["function"].(map[string]any)
					name, _ := fn["name"].(string)
					args, _ := fn["arguments"].(string)
					id, _ := tc["id"].(string)
					input = append(input, map[string]any{
						"type": "function_call", "call_id": id, "name": name, "arguments": args,
					})
				}
			}
		case "tool":
			id, _ := raw["tool_call_id"].(string)
			input = append(input, map[string]any{
				"type": "function_call_output", "call_id": id, "output": contentText(raw["content"]),
			})
		}
	}
	return input, strings.Join(instructions, "\n\n")
}

func callResponses(ctx context.Context, cfg config.ModelConfig, system string,
	msgs []openai.ChatCompletionMessageParamUnion, toolDefs []openai.ChatCompletionToolUnionParam,
	maxTokens int64) (*openai.ChatCompletion, error) {
	base := strings.TrimSpace(cfg.BaseURL)
	if base == "" {
		base = "https://api.openai.com/v1"
	}
	endpoint := strings.TrimRight(base, "/") + "/responses"
	input, instructions := responsesInput(msgs, system)
	body := map[string]any{
		"model":             cfg.RequestModel(),
		"input":             input,
		"max_output_tokens": maxTokens,
	}
	if instructions != "" {
		body["instructions"] = instructions
	}
	if cfg.Temperature != nil {
		body["temperature"] = *cfg.Temperature
	}
	if cfg.TopP != nil {
		body["top_p"] = *cfg.TopP
	}
	if cfg.ResponseFormat == "json_object" {
		body["text"] = map[string]any{"format": map[string]any{"type": "json_object"}}
	}
	if tools := rawToolDefsResponses(toolDefs); len(tools) > 0 {
		body["tools"] = tools
		if cfg.ToolChoice != "" {
			body["tool_choice"] = cfg.ToolChoice
		}
	}
	if effort := strings.TrimSpace(cfg.ReasoningEffort); effort != "" && config.ValidReasoningEffort(effort) {
		body["reasoning"] = map[string]any{"effort": effort}
	}
	for k, v := range cfg.ExtraBody {
		if strings.TrimSpace(k) != "" {
			body[k] = v
		}
	}
	rawResp, err := doRawJSON(ctx, cfg, endpoint, body, map[string]string{
		"Authorization": "Bearer " + cfg.APIKey,
	})
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Output []struct {
			Type    string `json:"type"`
			ID      string `json:"id"`
			CallID  string `json:"call_id"`
			Name    string `json:"name"`
			Args    string `json:"arguments"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			Summary []struct {
				Text string `json:"text"`
			} `json:"summary"`
		} `json:"output"`
		Status            string `json:"status"`
		IncompleteDetails struct {
			Reason string `json:"reason"`
		} `json:"incomplete_details"`
		Usage struct {
			InputTokens        int64 `json:"input_tokens"`
			OutputTokens       int64 `json:"output_tokens"`
			InputTokensDetails struct {
				CachedTokens int64 `json:"cached_tokens"`
			} `json:"input_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(rawResp, &parsed); err != nil {
		return nil, fmt.Errorf("解析 responses 响应失败：%w", err)
	}
	var text, thinking strings.Builder
	var toolCalls []any
	for _, item := range parsed.Output {
		switch item.Type {
		case "message":
			for _, c := range item.Content {
				if c.Type == "output_text" || c.Type == "text" {
					text.WriteString(c.Text)
				}
			}
		case "function_call":
			id := item.CallID
			if id == "" {
				id = item.ID
			}
			toolCalls = append(toolCalls, map[string]any{
				"id": id, "type": "function",
				"function": map[string]any{"name": item.Name, "arguments": item.Args},
			})
		case "reasoning":
			for _, s := range item.Summary {
				thinking.WriteString(s.Text)
			}
		}
	}
	finish := "stop"
	if len(toolCalls) > 0 {
		finish = "tool_calls"
	} else if parsed.Status == "incomplete" && parsed.IncompleteDetails.Reason == "max_output_tokens" {
		finish = "length"
	}
	message := map[string]any{"role": "assistant", "content": text.String()}
	if thinking.Len() > 0 {
		message["reasoning_content"] = thinking.String()
	}
	if len(toolCalls) > 0 {
		message["tool_calls"] = toolCalls
	}
	return chatCompletionFromMap(map[string]any{
		"id": "responses", "object": "chat.completion", "created": time.Now().Unix(),
		"model": cfg.RequestModel(),
		"choices": []any{map[string]any{
			"index": 0, "finish_reason": finish, "message": message,
		}},
		"usage": map[string]any{
			"prompt_tokens": parsed.Usage.InputTokens, "completion_tokens": parsed.Usage.OutputTokens,
			"total_tokens":          parsed.Usage.InputTokens + parsed.Usage.OutputTokens,
			"prompt_tokens_details": map[string]any{"cached_tokens": parsed.Usage.InputTokensDetails.CachedTokens},
		},
	})
}

// assistantMessageParam 把响应消息转成历史参数，并保留 Anthropic thinking block
// 扩展字段（含 signature），使原生适配器下一轮回放思考块。
func assistantMessageParam(msg openai.ChatCompletionMessage) openai.ChatCompletionMessageParamUnion {
	p := msg.ToParam()
	raw := msg.RawJSON()
	if raw == "" || p.OfAssistant == nil {
		return p
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &obj); err != nil {
		return p
	}
	rawBlocks, ok := obj[anthropicThinkingField]
	if !ok {
		return p
	}
	var blocks []any
	if err := json.Unmarshal(rawBlocks, &blocks); err != nil || len(blocks) == 0 {
		return p
	}
	p.OfAssistant.SetExtraFields(map[string]any{anthropicThinkingField: blocks})
	return p
}

func chatCompletionFromMap(m map[string]any) (*openai.ChatCompletion, error) {
	data, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	var resp openai.ChatCompletion
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

func doRawJSON(ctx context.Context, cfg config.ModelConfig, endpoint string, body map[string]any, headers map[string]string) ([]byte, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		if v != "" {
			req.Header.Set(k, v)
		}
	}
	for k, v := range cfg.Headers {
		if strings.TrimSpace(k) != "" {
			req.Header.Set(k, v)
		}
	}
	resp, err := newHTTPClient(cfg).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, maxRawResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(payload) > maxRawResponseBytes {
		return nil, fmt.Errorf("API 响应超过大小上限")
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("API error %d: %s", resp.StatusCode, strings.TrimSpace(string(payload)))
	}
	return payload, nil
}
