package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"desktop-agent/backend/config"
	"desktop-agent/backend/errcode"

	"github.com/openai/openai-go/v3"
)

// ---- OpenAI Responses 强类型请求结构 ----

type responsesRequestBody struct {
	Model           string                    `json:"model"`
	Input           []any                     `json:"input"`
	MaxOutputTokens int64                     `json:"max_output_tokens"`
	Instructions    string                    `json:"instructions,omitempty"`
	Temperature     *float64                  `json:"temperature,omitempty"`
	TopP            *float64                  `json:"top_p,omitempty"`
	Text            *responsesTextFormat      `json:"text,omitempty"`
	Tools           []responsesToolDef        `json:"tools,omitempty"`
	ToolChoice      string                    `json:"tool_choice,omitempty"`
	Reasoning       *responsesReasoningConfig `json:"reasoning,omitempty"`
	Stream          bool                      `json:"stream,omitempty"`
}

type responsesTextFormat struct {
	Format responsesTextFormatType `json:"format"`
}

type responsesTextFormatType struct {
	Type string `json:"type"`
}

type responsesReasoningConfig struct {
	Effort string `json:"effort"`
}

type responsesToolDef struct {
	Type        string         `json:"type"` // function
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

// responses 的 input item 保持既有线上结构：消息项为 role+content，工具项带显式 type。
type responsesTextMessageItem struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type responsesPartsMessageItem struct {
	Role    string `json:"role"`
	Content []any  `json:"content"` // 元素为 responsesInputTextPart / responsesInputImagePart
}

type responsesInputTextPart struct {
	Type string `json:"type"` // input_text
	Text string `json:"text"`
}

type responsesInputImagePart struct {
	Type     string `json:"type"` // input_image
	ImageURL string `json:"image_url"`
}

type responsesFunctionCallItem struct {
	Type      string `json:"type"` // function_call
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"` // Responses 协议要求 JSON 字符串
}

type responsesFunctionCallOutputItem struct {
	Type   string `json:"type"` // function_call_output
	CallID string `json:"call_id"`
	Output string `json:"output"`
}

func responsesToolDefs(toolDefs []openai.ChatCompletionToolUnionParam) []responsesToolDef {
	out := make([]responsesToolDef, 0, len(toolDefs))
	for _, def := range toolDefs {
		if def.OfFunction == nil {
			continue
		}
		fn := def.OfFunction.Function
		if fn.Name == "" {
			continue
		}
		item := responsesToolDef{
			Type:        "function",
			Name:        fn.Name,
			Description: fn.Description.Or(""),
		}
		if fn.Parameters != nil {
			item.Parameters = fn.Parameters
		}
		out = append(out, item)
	}
	return out
}

// buildResponsesInput 用强类型 item struct 构造 Responses input 列表与 instructions。
func buildResponsesInput(msgs []openai.ChatCompletionMessageParamUnion, system string) ([]any, string, error) {
	input := make([]any, 0, len(msgs))
	var instructions []string
	if strings.TrimSpace(system) != "" {
		instructions = append(instructions, system)
	}
	for _, m := range msgs {
		switch {
		case m.OfSystem != nil:
			t := ""
			if s := m.OfSystem.Content.OfString; s.Valid() {
				t = s.Value
			} else {
				t = textPartsJoined(m.OfSystem.Content.OfArrayOfContentParts)
			}
			if t != "" {
				instructions = append(instructions, t)
			}
		case m.OfDeveloper != nil:
			t := ""
			if s := m.OfDeveloper.Content.OfString; s.Valid() {
				t = s.Value
			} else {
				t = textPartsJoined(m.OfDeveloper.Content.OfArrayOfContentParts)
			}
			if t != "" {
				instructions = append(instructions, t)
			}
		case m.OfUser != nil:
			u := m.OfUser
			if s := u.Content.OfString; s.Valid() {
				input = append(input, responsesTextMessageItem{Role: "user", Content: s.Value})
				continue
			}
			if u.Content.OfArrayOfContentParts == nil {
				continue
			}
			parts := make([]any, 0, len(u.Content.OfArrayOfContentParts))
			for _, p := range u.Content.OfArrayOfContentParts {
				typ, text, imageURL := inspectUserPart(p)
				switch typ {
				case "text":
					if text != "" {
						parts = append(parts, responsesInputTextPart{Type: "input_text", Text: text})
					}
				case "image_url":
					if imageURL != "" {
						parts = append(parts, responsesInputImagePart{Type: "input_image", ImageURL: imageURL})
					}
				default:
					// 未知或未支持的分片类型转成显式 input_text 说明块，不静默丢弃。
					parts = append(parts, responsesInputTextPart{Type: "input_text", Text: unsupportedPartNotice(typ)})
				}
			}
			input = append(input, responsesPartsMessageItem{Role: "user", Content: parts})
		case m.OfAssistant != nil:
			if t := assistantContentText(m.OfAssistant); t != "" {
				input = append(input, responsesTextMessageItem{Role: "assistant", Content: t})
			}
			for _, tc := range m.OfAssistant.ToolCalls {
				id, name, argsStr, ok := toolCallFields(tc)
				if !ok {
					continue
				}
				normalizedArgs, err := normalizeToolArgumentsString(argsStr)
				if err != nil {
					return nil, "", errcode.Errorf(errcode.ErrInvalidArgumentsForToolCallIdName, id, name, err)
				}
				input = append(input, responsesFunctionCallItem{
					Type: "function_call", CallID: id, Name: name, Arguments: normalizedArgs,
				})
			}
		case m.OfTool != nil:
			text := ""
			if s := m.OfTool.Content.OfString; s.Valid() {
				text = s.Value
			} else {
				text = textPartsJoined(m.OfTool.Content.OfArrayOfContentParts)
			}
			input = append(input, responsesFunctionCallOutputItem{
				Type: "function_call_output", CallID: m.OfTool.ToolCallID, Output: text,
			})
		}
	}
	return input, strings.Join(instructions, "\n\n"), nil
}

// buildResponsesRequest 构造 Responses 请求（流式与非流式共用）。
func buildResponsesRequest(cfg config.ModelConfig, system string,
	msgs []openai.ChatCompletionMessageParamUnion, toolDefs []openai.ChatCompletionToolUnionParam,
	maxTokens int64, stream bool) (string, map[string]json.RawMessage, error) {
	base := strings.TrimSpace(cfg.BaseURL)
	if base == "" {
		base = "https://api.openai.com/v1"
	}
	endpoint := strings.TrimRight(base, "/") + "/responses"
	input, instructions, err := buildResponsesInput(msgs, system)
	if err != nil {
		return "", nil, errcode.Errorf(errcode.ErrFailedToBuildResponsesInput, err)
	}
	reqBody := responsesRequestBody{
		Model:           cfg.RequestModel(),
		Input:           input,
		MaxOutputTokens: maxTokens,
		Instructions:    instructions,
		Temperature:     cfg.Temperature,
		TopP:            cfg.TopP,
		Stream:          stream,
	}
	if cfg.ResponseFormat == "json_object" {
		reqBody.Text = &responsesTextFormat{Format: responsesTextFormatType{Type: "json_object"}}
	}
	if tools := responsesToolDefs(toolDefs); len(tools) > 0 {
		reqBody.Tools = tools
		if cfg.ToolChoice != "" {
			reqBody.ToolChoice = cfg.ToolChoice
		}
	}
	if effort := strings.TrimSpace(cfg.ReasoningEffort); effort != "" && config.ValidReasoningEffort(effort) {
		reqBody.Reasoning = &responsesReasoningConfig{Effort: effort}
	}
	body, err := mergeExtraBody(reqBody, cfg.ExtraBody)
	if err != nil {
		return "", nil, err
	}
	return endpoint, body, nil
}

func responsesRequestHeaders(cfg config.ModelConfig) map[string]string {
	return map[string]string{"Authorization": "Bearer " + cfg.APIKey}
}

func callResponses(ctx context.Context, cfg config.ModelConfig, system string,
	msgs []openai.ChatCompletionMessageParamUnion, toolDefs []openai.ChatCompletionToolUnionParam,
	maxTokens int64) (*openai.ChatCompletion, error) {
	endpoint, body, err := buildResponsesRequest(cfg, system, msgs, toolDefs, maxTokens, false)
	if err != nil {
		return nil, err
	}
	rawResp, err := doRawJSON(ctx, cfg, endpoint, body, responsesRequestHeaders(cfg))
	if err != nil {
		return nil, err
	}
	return parseResponsesResponse(rawResp, cfg)
}

// responsesOutputItem 是 Responses output 数组元素的共享解析结构。
type responsesOutputItem struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	Content   []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	Summary []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"summary"`
}

// responsesResponsePayload 是完整 Responses 响应对象，流式 completed 事件复用同一结构。
type responsesResponsePayload struct {
	Output            []responsesOutputItem `json:"output"`
	Status            string                `json:"status"`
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
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// parseResponsesResponse 解析非流式 Responses 响应。
func parseResponsesResponse(rawResp []byte, cfg config.ModelConfig) (*openai.ChatCompletion, error) {
	var parsed responsesResponsePayload
	if err := json.Unmarshal(rawResp, &parsed); err != nil {
		return nil, errcode.Errorf(errcode.ErrFailedToParseResponsesResponse, err)
	}
	return responsesCompletionFromPayload(cfg, parsed)
}

// responsesCompletionFromPayload 把 Responses 响应对象归一化为 ChatCompletion。
func responsesCompletionFromPayload(cfg config.ModelConfig, parsed responsesResponsePayload) (*openai.ChatCompletion, error) {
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
				"function": map[string]any{"name": item.Name, "arguments": item.Arguments},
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

// responsesStreamTool 累积流式 function_call 的 id/name/arguments 分片。
type responsesStreamTool struct {
	id     string
	callID string
	name   string
	args   strings.Builder
}

// callResponsesStream 发起 Responses SSE 流式请求：逐块上报文本/推理摘要增量，
// 以 completed/incomplete 事件中的完整 response 为准归一化（与解析非流式响应一致）。
func callResponsesStream(ctx context.Context, cfg config.ModelConfig, system string,
	msgs []openai.ChatCompletionMessageParamUnion, toolDefs []openai.ChatCompletionToolUnionParam,
	maxTokens int64, onText, onReasoning func(string)) (*openai.ChatCompletion, string, error) {
	endpoint, body, err := buildResponsesRequest(cfg, system, msgs, toolDefs, maxTokens, true)
	if err != nil {
		return nil, "", err
	}
	resp, err := doRawRequest(ctx, cfg, endpoint, body, responsesRequestHeaders(cfg), "text/event-stream")
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	// 部分兼容端点忽略 stream 标志直接返回 JSON：识别后按非流式响应解析。
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "json") {
		payload, err := readLimitedBody(resp.Body)
		if err != nil {
			return nil, "", err
		}
		comp, err := parseResponsesResponse(payload, cfg)
		if err != nil {
			return nil, "", err
		}
		return comp, extractReasoningMessage(comp.RawJSON()), nil
	}

	tools := make(map[int]*responsesStreamTool)
	seenTextItems := make(map[int]bool)
	seenReasoningItems := make(map[int]bool)
	var text, reasoning strings.Builder
	var completed *responsesResponsePayload

	ensureTool := func(idx int) *responsesStreamTool {
		t := tools[idx]
		if t == nil {
			t = &responsesStreamTool{}
			tools[idx] = t
		}
		return t
	}
	err = readSSEEvents(resp.Body, func(event string, data []byte) error {
		var ev struct {
			Type        string               `json:"type"`
			OutputIndex int                  `json:"output_index"`
			Item        *responsesOutputItem `json:"item"`
			Delta       string               `json:"delta"`
			Arguments   string               `json:"arguments"`
			Response    json.RawMessage      `json:"response"`
			Error       *struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		if err := json.Unmarshal(data, &ev); err != nil {
			return errcode.Errorf(errcode.ErrFailedToParseResponsesStreamEvent, err)
		}
		typ := ev.Type
		if typ == "" {
			typ = event
		}
		switch typ {
		case "response.output_text.delta":
			if ev.Delta != "" {
				seenTextItems[ev.OutputIndex] = true
				text.WriteString(ev.Delta)
				if onText != nil {
					onText(ev.Delta)
				}
			}
		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
			if ev.Delta != "" {
				seenReasoningItems[ev.OutputIndex] = true
				reasoning.WriteString(ev.Delta)
				if onReasoning != nil {
					onReasoning(ev.Delta)
				}
			}
		case "response.output_item.added":
			if item := ev.Item; item != nil && item.Type == "function_call" {
				t := ensureTool(ev.OutputIndex)
				t.id = item.ID
				t.callID = item.CallID
				t.name = item.Name
				if item.Arguments != "" {
					t.args.WriteString(item.Arguments)
				}
			}
		case "response.function_call_arguments.delta":
			t := ensureTool(ev.OutputIndex)
			t.args.WriteString(ev.Delta)
		case "response.function_call_arguments.done":
			t := ensureTool(ev.OutputIndex)
			if ev.Arguments != "" {
				t.args.Reset()
				t.args.WriteString(ev.Arguments)
			} else if ev.Delta != "" {
				t.args.WriteString(ev.Delta)
			}
		case "response.output_item.done":
			item := ev.Item
			if item == nil {
				return nil
			}
			switch item.Type {
			case "function_call":
				t := ensureTool(ev.OutputIndex)
				if item.ID != "" {
					t.id = item.ID
				}
				if item.CallID != "" {
					t.callID = item.CallID
				}
				if item.Name != "" {
					t.name = item.Name
				}
				if item.Arguments != "" {
					t.args.Reset()
					t.args.WriteString(item.Arguments)
				}
			case "message":
				if !seenTextItems[ev.OutputIndex] {
					for _, c := range item.Content {
						if c.Type == "output_text" || c.Type == "text" {
							if c.Text != "" {
								text.WriteString(c.Text)
								if onText != nil {
									onText(c.Text)
								}
							}
						}
					}
					seenTextItems[ev.OutputIndex] = true
				}
			case "reasoning":
				if !seenReasoningItems[ev.OutputIndex] {
					for _, s := range item.Summary {
						if s.Text != "" {
							reasoning.WriteString(s.Text)
							if onReasoning != nil {
								onReasoning(s.Text)
							}
						}
					}
					seenReasoningItems[ev.OutputIndex] = true
				}
			}
		case "response.completed", "response.incomplete":
			var payload responsesResponsePayload
			if err := json.Unmarshal(ev.Response, &payload); err != nil {
				return errcode.Errorf(errcode.ErrFailedToParseResponsesCompletionEvent, err)
			}
			if payload.Error != nil && (payload.Error.Code != "" || payload.Error.Message != "") {
				return fmt.Errorf("responses stream error: %s: %s", payload.Error.Code, payload.Error.Message)
			}
			completed = &payload
			return errRawStreamDone
		case "response.failed":
			var payload responsesResponsePayload
			_ = json.Unmarshal(ev.Response, &payload)
			code, msg := ev.Code, ev.Message
			if payload.Error != nil {
				if payload.Error.Code != "" {
					code = payload.Error.Code
				}
				if payload.Error.Message != "" {
					msg = payload.Error.Message
				}
			}
			if code == "" && msg == "" {
				return fmt.Errorf("responses stream failed: %s", strings.TrimSpace(string(data)))
			}
			return fmt.Errorf("responses stream error: %s: %s", code, msg)
		case "error":
			code, msg := ev.Code, ev.Message
			if ev.Error != nil {
				if ev.Error.Code != "" {
					code = ev.Error.Code
				}
				if ev.Error.Message != "" {
					msg = ev.Error.Message
				}
			}
			if code == "" && msg == "" {
				return fmt.Errorf("responses stream error: %s", strings.TrimSpace(string(data)))
			}
			return fmt.Errorf("responses stream error: %s: %s", code, msg)
		}
		return nil
	})
	if err != nil && !errors.Is(err, errRawStreamDone) {
		return nil, "", err
	}
	if completed != nil {
		comp, err := responsesCompletionFromPayload(cfg, *completed)
		if err != nil {
			return nil, "", err
		}
		return comp, extractReasoningMessage(comp.RawJSON()), nil
	}

	// 未收到终态事件但已有增量：按累积内容兜底组装，避免整轮内容丢失。
	indexes := make([]int, 0, len(tools))
	for idx := range tools {
		indexes = append(indexes, idx)
	}
	sort.Ints(indexes)
	var toolCalls []any
	for _, idx := range indexes {
		t := tools[idx]
		id := t.callID
		if id == "" {
			id = t.id
		}
		toolCalls = append(toolCalls, map[string]any{
			"id": id, "type": "function",
			"function": map[string]any{"name": t.name, "arguments": t.args.String()},
		})
	}
	if text.Len() == 0 && reasoning.Len() == 0 && len(toolCalls) == 0 {
		return nil, "", fmt.Errorf("responses stream ended without completion")
	}
	finish := "stop"
	if len(toolCalls) > 0 {
		finish = "tool_calls"
	}
	message := map[string]any{"role": "assistant", "content": text.String()}
	if reasoning.Len() > 0 {
		message["reasoning_content"] = reasoning.String()
	}
	if len(toolCalls) > 0 {
		message["tool_calls"] = toolCalls
	}
	comp, err := chatCompletionFromMap(map[string]any{
		"id": "responses", "object": "chat.completion", "created": time.Now().Unix(),
		"model": cfg.RequestModel(),
		"choices": []any{map[string]any{
			"index": 0, "finish_reason": finish, "message": message,
		}},
		"usage": map[string]any{
			"prompt_tokens": 0, "completion_tokens": 0, "total_tokens": 0,
			"prompt_tokens_details": map[string]any{"cached_tokens": 0},
		},
	})
	if err != nil {
		return nil, "", err
	}
	return comp, reasoning.String(), nil
}
