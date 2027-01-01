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
	"desktop-agent/backend/recovery"

	"github.com/openai/openai-go/v3"
)

// ---- Anthropic Messages 强类型请求结构 ----

type anthropicRequestBody struct {
	Model         string                 `json:"model"`
	MaxTokens     int64                  `json:"max_tokens"`
	Messages      []anthropicMessage     `json:"messages"`
	System        string                 `json:"system,omitempty"`
	Temperature   *float64               `json:"temperature,omitempty"`
	TopP          *float64               `json:"top_p,omitempty"`
	StopSequences []string               `json:"stop_sequences,omitempty"`
	Tools         []anthropicToolDef     `json:"tools,omitempty"`
	ToolChoice    *anthropicToolChoice   `json:"tool_choice,omitempty"`
	Thinking      *anthropicThinkingSpec `json:"thinking,omitempty"`
	Stream        bool                   `json:"stream,omitempty"`
}

// anthropicUsage 用指针区分「字段缺失」与「字段为 0」，
// 供流式事件的增量 usage 合并不覆盖已有计数。
type anthropicUsage struct {
	InputTokens              *int64 `json:"input_tokens"`
	OutputTokens             *int64 `json:"output_tokens"`
	CacheReadInputTokens     *int64 `json:"cache_read_input_tokens"`
	CacheCreationInputTokens *int64 `json:"cache_creation_input_tokens"`
}

type anthropicToolChoice struct {
	Type string `json:"type"`
}

type anthropicThinkingSpec struct {
	Type         string `json:"type"`
	BudgetTokens int    `json:"budget_tokens"`
}

type anthropicToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"input_schema"`
}

type anthropicMessage struct {
	Role    string `json:"role"`
	Content []any  `json:"content"` // 元素为下列 anthropic*Block 结构体，不拼装 map
}

type anthropicTextBlock struct {
	Type string `json:"type"` // text
	Text string `json:"text"`
}

type anthropicImageSource struct {
	Type      string `json:"type"` // base64 / url
	MediaType string `json:"media_type,omitempty"`
	Data      string `json:"data,omitempty"`
	URL       string `json:"url,omitempty"`
}

type anthropicImageBlock struct {
	Type   string               `json:"type"` // image
	Source anthropicImageSource `json:"source"`
}

type anthropicThinkingBlock struct {
	Type      string `json:"type"` // thinking
	Thinking  string `json:"thinking"`
	Signature string `json:"signature"`
}

type anthropicRedactedThinkingBlock struct {
	Type string `json:"type"` // redacted_thinking
	Data string `json:"data"`
}

type anthropicToolUseBlock struct {
	Type  string         `json:"type"` // tool_use
	ID    string         `json:"id"`
	Name  string         `json:"name"`
	Input map[string]any `json:"input"`
}

type anthropicToolResultBlock struct {
	Type      string `json:"type"` // tool_result
	ToolUseID string `json:"tool_use_id"`
	Content   string `json:"content"`
	// 不臆造 is_error：OpenAI ToolMessage 不携带结构化错误标记，错误信息已在 content 文本中。
}

func anthropicToolDefs(toolDefs []openai.ChatCompletionToolUnionParam) []anthropicToolDef {
	out := make([]anthropicToolDef, 0, len(toolDefs))
	for _, def := range toolDefs {
		if def.OfFunction == nil {
			continue
		}
		fn := def.OfFunction.Function
		if fn.Name == "" {
			continue
		}
		schema := map[string]any{"type": "object", "properties": map[string]any{}}
		if fn.Parameters != nil {
			schema = fn.Parameters
		}
		out = append(out, anthropicToolDef{
			Name:        fn.Name,
			Description: fn.Description.Or(""),
			InputSchema: schema,
		})
	}
	return out
}

func anthropicUserBlocks(u *openai.ChatCompletionUserMessageParam) []any {
	if u == nil {
		return nil
	}
	if s := u.Content.OfString; s.Valid() {
		if s.Value == "" {
			return nil
		}
		return []any{anthropicTextBlock{Type: "text", Text: s.Value}}
	}
	blocks := make([]any, 0, len(u.Content.OfArrayOfContentParts))
	for _, p := range u.Content.OfArrayOfContentParts {
		typ, text, imageURL := inspectUserPart(p)
		switch typ {
		case "text":
			if text != "" {
				blocks = append(blocks, anthropicTextBlock{Type: "text", Text: text})
			}
		case "image_url":
			if imageURL == "" {
				continue
			}
			if mediaType, data, ok := parseDataURL(imageURL); ok {
				blocks = append(blocks, anthropicImageBlock{
					Type:   "image",
					Source: anthropicImageSource{Type: "base64", MediaType: mediaType, Data: data},
				})
			} else {
				blocks = append(blocks, anthropicImageBlock{
					Type:   "image",
					Source: anthropicImageSource{Type: "url", URL: imageURL},
				})
			}
		default:
			// 未知或未支持的分片类型（如音频、文件、视频）转成显式文本说明块。
			blocks = append(blocks, anthropicTextBlock{Type: "text", Text: unsupportedPartNotice(typ)})
		}
	}
	return blocks
}

// anthropicThinkingReplayBlocks 从私有扩展字段 anthropic_thinking_blocks 解码思考块并回放，
// 只读取该私有字段、不遍历 ExtraFields 生成 content block，因此私有扩展字段绝不会泄漏为未知 content block。
func anthropicThinkingReplayBlocks(a *openai.ChatCompletionAssistantMessageParam) []any {
	if a == nil {
		return nil
	}
	// json.Marshal(assistant) 会合并 SetExtraFields（含 session 持久化恢复后写入的 ExtraFields）。
	data, err := json.Marshal(a)
	if err != nil {
		return nil
	}
	var carrier struct {
		// tag 值须与 anthropicThinkingField 常量保持一致
		Blocks []anthropicThinkingInput `json:"anthropic_thinking_blocks"`
	}
	if err := json.Unmarshal(data, &carrier); err != nil || len(carrier.Blocks) == 0 {
		return nil
	}
	var blocks []any
	for _, b := range carrier.Blocks {
		if b.Type == "redacted_thinking" {
			if b.Data == "" {
				continue
			}
			blocks = append(blocks, anthropicRedactedThinkingBlock{Type: "redacted_thinking", Data: b.Data})
			continue
		}
		if b.Type != "thinking" {
			continue
		}
		if b.Thinking == "" && b.Signature == "" {
			continue
		}
		blocks = append(blocks, anthropicThinkingBlock{Type: "thinking", Thinking: b.Thinking, Signature: b.Signature})
	}
	return blocks
}

type anthropicThinkingInput struct {
	Type      string `json:"type"`
	Thinking  string `json:"thinking"`
	Signature string `json:"signature"`
	Data      string `json:"data"`
}

// buildAnthropicMessages 是 Anthropic 消息构造的唯一强类型实现，返回错误给上层请求函数。
func buildAnthropicMessages(msgs []openai.ChatCompletionMessageParamUnion) ([]anthropicMessage, []string, error) {
	out := make([]anthropicMessage, 0, len(msgs))
	var system []string
	appendMsg := func(role string, blocks []any) {
		if len(blocks) == 0 {
			return
		}
		// 相邻同 role 合并：连续 tool 消息转成 tool_result 后合入同一个 user 消息，
		// 保证多个并行工具结果紧跟在 assistant tool_use 之后且符合 Anthropic 角色交替约束。
		if n := len(out); n > 0 && out[n-1].Role == role {
			out[n-1].Content = append(out[n-1].Content, blocks...)
			return
		}
		out = append(out, anthropicMessage{Role: role, Content: blocks})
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
				system = append(system, t)
			}
		case m.OfDeveloper != nil:
			t := ""
			if s := m.OfDeveloper.Content.OfString; s.Valid() {
				t = s.Value
			} else {
				t = textPartsJoined(m.OfDeveloper.Content.OfArrayOfContentParts)
			}
			if t != "" {
				system = append(system, t)
			}
		case m.OfUser != nil:
			appendMsg("user", anthropicUserBlocks(m.OfUser))
		case m.OfAssistant != nil:
			blocks := anthropicThinkingReplayBlocks(m.OfAssistant)
			if t := assistantContentText(m.OfAssistant); t != "" {
				blocks = append(blocks, anthropicTextBlock{Type: "text", Text: t})
			}
			for _, tc := range m.OfAssistant.ToolCalls {
				id, name, argsStr, ok := toolCallFields(tc)
				if !ok {
					continue
				}
				input, err := parseToolArgumentsObject(argsStr)
				if err != nil {
					return nil, system, errcode.Errorf(errcode.ErrInvalidArgumentsForToolCallIdName, id, name, err)
				}
				blocks = append(blocks, anthropicToolUseBlock{Type: "tool_use", ID: id, Name: name, Input: input})
			}
			appendMsg("assistant", blocks)
		case m.OfTool != nil:
			text := ""
			if s := m.OfTool.Content.OfString; s.Valid() {
				text = s.Value
			} else {
				text = textPartsJoined(m.OfTool.Content.OfArrayOfContentParts)
			}
			appendMsg("user", []any{anthropicToolResultBlock{
				Type: "tool_result", ToolUseID: m.OfTool.ToolCallID, Content: text,
			}})
		}
	}
	return out, system, nil
}

// convertAnthropicMessages 保留原有返回形状供既有包内测试断言使用；
// 实际请求走 buildAnthropicMessages 以向上传播参数转换错误。
func convertAnthropicMessages(msgs []openai.ChatCompletionMessageParamUnion) ([]any, []string) {
	typed, system, err := buildAnthropicMessages(msgs)
	if err != nil {
		return nil, system
	}
	data, err := json.Marshal(typed)
	if err != nil {
		return nil, system
	}
	var out []any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, system
	}
	return out, system
}

func buildAnthropicRequest(cfg config.ModelConfig, system string,
	msgs []openai.ChatCompletionMessageParamUnion, toolDefs []openai.ChatCompletionToolUnionParam,
	maxTokens int64, stream bool) (string, map[string]json.RawMessage, error) {
	base := strings.TrimSpace(cfg.BaseURL)
	if base == "" {
		base = "https://api.anthropic.com/v1"
	}
	endpoint := strings.TrimRight(base, "/") + "/messages"
	converted, systemParts, err := buildAnthropicMessages(msgs)
	if err != nil {
		return "", nil, errcode.Errorf(errcode.ErrFailedToBuildAnthropicMessage, err)
	}
	if strings.TrimSpace(system) != "" {
		systemParts = append([]string{system}, systemParts...)
	}
	reqBody := anthropicRequestBody{
		Model:         cfg.RequestModel(),
		MaxTokens:     maxTokens,
		Messages:      converted,
		Temperature:   cfg.Temperature,
		TopP:          cfg.TopP,
		StopSequences: cfg.Stop,
		Stream:        stream,
	}
	if len(systemParts) > 0 {
		reqBody.System = strings.Join(systemParts, "\n\n")
	}
	if tools := anthropicToolDefs(toolDefs); len(tools) > 0 {
		reqBody.Tools = tools
		switch cfg.ToolChoice {
		case "auto":
			reqBody.ToolChoice = &anthropicToolChoice{Type: "auto"}
		case "required":
			reqBody.ToolChoice = &anthropicToolChoice{Type: "any"}
		case "none":
			reqBody.ToolChoice = &anthropicToolChoice{Type: "none"}
		}
	}
	if cfg.ReasoningBudget != nil && *cfg.ReasoningBudget > 0 {
		budget := int64(*cfg.ReasoningBudget)
		// Anthropic 强制要求 max_tokens > thinking.budget_tokens：预算高于配置/默认 maxTokens 时
		// 自动抬高输出上限并留出正文余量，避免默认 maxTokens=8192 下填大预算必被 400 拒绝。
		// （temperature/top_p 透传与 ExtraBody 覆盖为契约测试锁定的设计，不在此改写。）
		if reqBody.MaxTokens <= budget {
			reqBody.MaxTokens = budget + 1024
		}
		reqBody.Thinking = &anthropicThinkingSpec{Type: "enabled", BudgetTokens: *cfg.ReasoningBudget}
	}
	body, err := mergeExtraBody(reqBody, cfg.ExtraBody)
	if err != nil {
		return "", nil, err
	}
	return endpoint, body, nil
}

func anthropicRequestHeaders(cfg config.ModelConfig) map[string]string {
	return map[string]string{
		"x-api-key":         cfg.APIKey,
		"anthropic-version": "2023-06-01",
	}
}

func callAnthropic(ctx context.Context, cfg config.ModelConfig, system string,
	msgs []openai.ChatCompletionMessageParamUnion, toolDefs []openai.ChatCompletionToolUnionParam,
	maxTokens int64) (*openai.ChatCompletion, error) {
	endpoint, body, err := buildAnthropicRequest(cfg, system, msgs, toolDefs, maxTokens, false)
	if err != nil {
		return nil, err
	}
	rawResp, err := doRawJSON(ctx, cfg, endpoint, body, anthropicRequestHeaders(cfg))
	if err != nil {
		return nil, err
	}
	return parseAnthropicResponse(rawResp, cfg)
}

// parseAnthropicResponse 解析非流式 Anthropic 响应并归一化为 ChatCompletion。
func parseAnthropicResponse(rawResp []byte, cfg config.ModelConfig) (*openai.ChatCompletion, error) {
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
		StopReason string         `json:"stop_reason"`
		Usage      anthropicUsage `json:"usage"`
	}
	if err := json.Unmarshal(rawResp, &parsed); err != nil {
		return nil, errcode.Errorf(errcode.ErrFailedToParseAnthropicResponse, err)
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
	return anthropicCompletion(cfg, text.String(), thinking.String(), thinkingBlocks, toolCalls,
		parsed.StopReason, parsed.Usage.signatureValues()), nil
}

// anthropicUsageValues 是解引用后的 usage 计数快照。
type anthropicUsageValues struct {
	input, output, cacheRead, cacheCreate int64
}

func (u anthropicUsage) signatureValues() anthropicUsageValues {
	deref := func(p *int64) int64 {
		if p == nil {
			return 0
		}
		return *p
	}
	return anthropicUsageValues{
		input:       deref(u.InputTokens),
		output:      deref(u.OutputTokens),
		cacheRead:   deref(u.CacheReadInputTokens),
		cacheCreate: deref(u.CacheCreationInputTokens),
	}
}

// mergeAnthropicUsage 把事件里的 usage 非空字段合并进累积值。
func mergeAnthropicUsage(dst *anthropicUsage, src *anthropicUsage) {
	if src == nil {
		return
	}
	set := func(target **int64, source *int64) {
		if source == nil {
			return
		}
		v := *source
		*target = &v
	}
	set(&dst.InputTokens, src.InputTokens)
	set(&dst.OutputTokens, src.OutputTokens)
	set(&dst.CacheReadInputTokens, src.CacheReadInputTokens)
	set(&dst.CacheCreationInputTokens, src.CacheCreationInputTokens)
}

// anthropicCompletion 把解析结果组装成与 OpenAI 口径一致的 ChatCompletion。
func anthropicCompletion(cfg config.ModelConfig, text, thinking string,
	thinkingBlocks, toolCalls []any, stopReason string, usage anthropicUsageValues) *openai.ChatCompletion {
	finish := "stop"
	switch stopReason {
	case "max_tokens":
		finish = "length"
	case "tool_use":
		finish = "tool_calls"
	}
	message := map[string]any{"role": "assistant", "content": text}
	if thinking != "" {
		message["reasoning_content"] = thinking
	}
	if len(thinkingBlocks) > 0 {
		message[anthropicThinkingField] = thinkingBlocks
	}
	if len(toolCalls) > 0 {
		message["tool_calls"] = toolCalls
	}
	// Anthropic 的 input_tokens 不含缓存读取/写入，而归一化后的 prompt_tokens
	// 与 OpenAI 口径一致，应包含总输入（未缓存 + 缓存读取 + 缓存写入）。
	promptTokens := usage.input + usage.cacheRead + usage.cacheCreate
	cachedTokens := usage.cacheRead + usage.cacheCreate
	resp, _ := chatCompletionFromMap(map[string]any{
		"id": "anthropic", "object": "chat.completion", "created": time.Now().Unix(),
		"model": cfg.RequestModel(),
		"choices": []any{map[string]any{
			"index": 0, "finish_reason": finish, "message": message,
		}},
		"usage": map[string]any{
			"prompt_tokens": promptTokens, "completion_tokens": usage.output,
			"total_tokens":          promptTokens + usage.output,
			"prompt_tokens_details": map[string]any{"cached_tokens": cachedTokens},
		},
	})
	return resp
}

// anthropicStreamError 把 Anthropic 流内 error 事件映射为带状态码的
// *recovery.HTTPError，让 429/5xx 走既有重试机制而不是直接失败。
func anthropicStreamError(errType, msg string) error {
	code := 0
	switch errType {
	case "invalid_request_error":
		code = 400
	case "authentication_error":
		code = 401
	case "permission_error":
		code = 403
	case "not_found_error":
		code = 404
	case "request_too_large":
		code = 413
	case "rate_limit_error":
		code = 429
	case "api_error":
		code = 500
	case "overloaded_error":
		code = 529
	}
	if code != 0 {
		return &recovery.HTTPError{Code: code, Body: strings.TrimSpace(errType + ": " + msg)}
	}
	return fmt.Errorf("anthropic stream error: %s: %s", errType, msg)
}

// anthropicStreamBlock 累积单个 content block 的增量内容。
type anthropicStreamBlock struct {
	typ       string
	text      strings.Builder
	thinking  strings.Builder
	signature strings.Builder
	data      string
	id        string
	name      string
	input     any
	partial   strings.Builder
}

// callAnthropicStream 发起 Anthropic SSE 流式请求：逐块上报 text/thinking 增量，
// 结束时组装与非流式等价的 ChatCompletion（保留 thinking blocks/signature 与 usage 缓存字段）。
func callAnthropicStream(ctx context.Context, cfg config.ModelConfig, system string,
	msgs []openai.ChatCompletionMessageParamUnion, toolDefs []openai.ChatCompletionToolUnionParam,
	maxTokens int64, onText, onReasoning func(string)) (*openai.ChatCompletion, string, error) {
	endpoint, body, err := buildAnthropicRequest(cfg, system, msgs, toolDefs, maxTokens, true)
	if err != nil {
		return nil, "", err
	}
	resp, err := doRawRequest(ctx, cfg, endpoint, body, anthropicRequestHeaders(cfg), "text/event-stream")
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
		comp, err := parseAnthropicResponse(payload, cfg)
		if err != nil {
			return nil, "", err
		}
		return comp, extractReasoningMessage(comp.RawJSON()), nil
	}

	blocks := make(map[int]*anthropicStreamBlock)
	var stopReason string
	var usage anthropicUsage
	err = readSSEEvents(resp.Body, func(event string, data []byte) error {
		var ev struct {
			Type    string `json:"type"`
			Index   *int   `json:"index"`
			Message *struct {
				Usage anthropicUsage `json:"usage"`
			} `json:"message"`
			ContentBlock *struct {
				Type      string `json:"type"`
				Text      string `json:"text"`
				Thinking  string `json:"thinking"`
				Signature string `json:"signature"`
				Data      string `json:"data"`
				ID        string `json:"id"`
				Name      string `json:"name"`
				Input     any    `json:"input"`
			} `json:"content_block"`
			Delta *struct {
				Type        string `json:"type"`
				Text        string `json:"text"`
				Thinking    string `json:"thinking"`
				Signature   string `json:"signature"`
				PartialJSON string `json:"partial_json"`
				StopReason  string `json:"stop_reason"`
			} `json:"delta"`
			Usage *anthropicUsage `json:"usage"`
			Error *struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(data, &ev); err != nil {
			return errcode.Errorf(errcode.ErrFailedToParseAnthropicStreamEvent, err)
		}
		typ := ev.Type
		if typ == "" {
			typ = event
		}
		block := func(idx int) *anthropicStreamBlock {
			b := blocks[idx]
			if b == nil {
				b = &anthropicStreamBlock{}
				blocks[idx] = b
			}
			return b
		}
		switch typ {
		case "message_start":
			if ev.Message != nil {
				mergeAnthropicUsage(&usage, &ev.Message.Usage)
			}
		case "content_block_start":
			idx := 0
			if ev.Index != nil {
				idx = *ev.Index
			}
			b := block(idx)
			if cb := ev.ContentBlock; cb != nil {
				b.typ = cb.Type
				if cb.Text != "" {
					b.text.WriteString(cb.Text)
				}
				if cb.Thinking != "" {
					b.thinking.WriteString(cb.Thinking)
				}
				if cb.Signature != "" {
					b.signature.WriteString(cb.Signature)
				}
				b.data = cb.Data
				b.id = cb.ID
				b.name = cb.Name
				b.input = cb.Input
			}
		case "content_block_delta":
			idx := 0
			if ev.Index != nil {
				idx = *ev.Index
			}
			b := block(idx)
			if ev.Delta == nil {
				return nil
			}
			switch ev.Delta.Type {
			case "text_delta":
				if b.typ == "" {
					b.typ = "text"
				}
				b.text.WriteString(ev.Delta.Text)
				if ev.Delta.Text != "" && onText != nil {
					onText(ev.Delta.Text)
				}
			case "thinking_delta":
				if b.typ == "" {
					b.typ = "thinking"
				}
				b.thinking.WriteString(ev.Delta.Thinking)
				if ev.Delta.Thinking != "" && onReasoning != nil {
					onReasoning(ev.Delta.Thinking)
				}
			case "signature_delta":
				if b.typ == "" {
					b.typ = "thinking"
				}
				b.signature.WriteString(ev.Delta.Signature)
			case "input_json_delta":
				if b.typ == "" {
					b.typ = "tool_use"
				}
				b.partial.WriteString(ev.Delta.PartialJSON)
			}
		case "message_delta":
			if ev.Delta != nil && ev.Delta.StopReason != "" {
				stopReason = ev.Delta.StopReason
			}
			mergeAnthropicUsage(&usage, ev.Usage)
		case "message_stop":
			return errRawStreamDone
		case "error":
			if ev.Error != nil && (ev.Error.Type != "" || ev.Error.Message != "") {
				return anthropicStreamError(ev.Error.Type, ev.Error.Message)
			}
			return fmt.Errorf("anthropic stream error: %s", strings.TrimSpace(string(data)))
		}
		return nil
	})
	if err != nil && !errors.Is(err, errRawStreamDone) {
		return nil, "", err
	}

	indexes := make([]int, 0, len(blocks))
	for idx := range blocks {
		indexes = append(indexes, idx)
	}
	sort.Ints(indexes)
	var text, thinking strings.Builder
	var thinkingBlocks, toolCalls []any
	for _, idx := range indexes {
		b := blocks[idx]
		switch b.typ {
		case "text":
			text.WriteString(b.text.String())
		case "thinking":
			thinking.WriteString(b.thinking.String())
			thinkingBlocks = append(thinkingBlocks, map[string]any{
				"type": "thinking", "thinking": b.thinking.String(), "signature": b.signature.String(),
			})
		case "redacted_thinking":
			if b.data != "" {
				thinkingBlocks = append(thinkingBlocks, map[string]any{
					"type": "redacted_thinking", "data": b.data,
				})
			}
		case "tool_use":
			var input any
			if b.partial.Len() > 0 {
				if uerr := json.Unmarshal([]byte(b.partial.String()), &input); uerr != nil {
					return nil, "", errcode.Errorf(errcode.ErrFailedToParseAnthropicStreamingToolArguments, uerr)
				}
			} else {
				input = b.input
			}
			if input == nil {
				input = map[string]any{}
			}
			args, _ := json.Marshal(input)
			toolCalls = append(toolCalls, map[string]any{
				"id": b.id, "type": "function",
				"function": map[string]any{"name": b.name, "arguments": string(args)},
			})
		}
	}
	comp := anthropicCompletion(cfg, text.String(), thinking.String(), thinkingBlocks, toolCalls,
		stopReason, usage.signatureValues())
	return comp, thinking.String(), nil
}
