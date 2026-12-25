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
	"desktop-agent/backend/recovery"

	"github.com/openai/openai-go/v3"
)

const maxRawResponseBytes = 16 << 20

// anthropicThinkingField 是 assistant 消息参数上的私有扩展字段，保存 Anthropic
// 响应带回的 thinking block（含 signature），供下一轮 buildAnthropicMessages 原样回放。
const anthropicThinkingField = "anthropic_thinking_blocks"

// callRawModel 分发 anthropic / responses 协议的原生非流式适配器。
// 主对话、子代理与压缩摘要共用此入口；原生协议即使配置了 stream 也走非流式请求，
// 因此消息/工具参数的转换与校验在各调用路径间完全一致。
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

// unsupportedPartNotice 把未适配的消息分片类型转成模型与用户都能感知的说明文本，
// 避免未知 type 被静默吞掉后模型凭空猜测上下文。
func unsupportedPartNotice(partType string) string {
	if strings.TrimSpace(partType) == "" {
		partType = "unknown"
	}
	return "[不支持的消息分片类型已省略: " + partType + "]"
}

// inspectUserPart 用 SDK 强类型字段提取 user 分片的类型、文本与图片 URL；
// 对 param.Override / SetJSON 等非指针变体则序列化后解码进强类型 struct，不做裸类型断言。
func inspectUserPart(p openai.ChatCompletionContentPartUnionParam) (typ, text, imageURL string) {
	if _, overridden := p.Overrides(); !overridden {
		switch {
		case p.OfText != nil:
			return "text", p.OfText.Text, ""
		case p.OfImageURL != nil:
			return "image_url", "", p.OfImageURL.ImageURL.URL
		case p.OfInputAudio != nil:
			return "input_audio", "", ""
		case p.OfFile != nil:
			return "file", "", ""
		}
	}
	data, err := json.Marshal(p)
	if err != nil {
		return "unknown", "", ""
	}
	var meta struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ImageURL struct {
			URL string `json:"url"`
		} `json:"image_url"`
	}
	if err := json.Unmarshal(data, &meta); err != nil {
		return "unknown", "", ""
	}
	if meta.Type == "" {
		meta.Type = "unknown"
	}
	return meta.Type, meta.Text, meta.ImageURL.URL
}

func textPartsJoined(parts []openai.ChatCompletionContentPartTextParam) string {
	texts := make([]string, 0, len(parts))
	for _, p := range parts {
		if p.Text != "" {
			texts = append(texts, p.Text)
		}
	}
	return strings.Join(texts, "\n")
}

// assistantContentText 拼接 assistant 正文文本（保留多段文本按换行连接的历史口径）。
// refusal 分片显式跳过；无法识别的分片类型转为说明文本，不静默丢弃。
func assistantContentText(a *openai.ChatCompletionAssistantMessageParam) string {
	if a == nil {
		return ""
	}
	if s := a.Content.OfString; s.Valid() {
		return s.Value
	}
	var pieces []string
	for _, part := range a.Content.OfArrayOfContentParts {
		if _, overridden := part.Overrides(); !overridden {
			switch {
			case part.OfText != nil:
				if part.OfText.Text != "" {
					pieces = append(pieces, part.OfText.Text)
				}
				continue
			case part.OfRefusal != nil:
				continue
			}
		}
		data, err := json.Marshal(part)
		if err != nil {
			continue
		}
		var meta struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if err := json.Unmarshal(data, &meta); err != nil {
			continue
		}
		switch meta.Type {
		case "text":
			if meta.Text != "" {
				pieces = append(pieces, meta.Text)
			}
		case "refusal":
			continue
		default:
			pieces = append(pieces, unsupportedPartNotice(meta.Type))
		}
	}
	return strings.Join(pieces, "\n")
}

// toolCallFields 提取工具调用的 id、名称与 arguments。
// custom 工具调用的 input 是自由文本而非 JSON 对象，统一按 "{}" 构造以维持 tool_use/tool_result 配对。
func toolCallFields(tc openai.ChatCompletionMessageToolCallUnionParam) (id, name, args string, ok bool) {
	if _, overridden := tc.Overrides(); !overridden {
		switch {
		case tc.OfFunction != nil:
			return tc.OfFunction.ID, tc.OfFunction.Function.Name, tc.OfFunction.Function.Arguments, true
		case tc.OfCustom != nil:
			return tc.OfCustom.ID, tc.OfCustom.Custom.Name, "{}", true
		}
	}
	data, err := json.Marshal(tc)
	if err != nil {
		return "", "", "", false
	}
	var rawTC struct {
		ID       string `json:"id"`
		Type     string `json:"type"`
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	}
	if err := json.Unmarshal(data, &rawTC); err != nil || (rawTC.ID == "" && rawTC.Function.Name == "") {
		return "", "", "", false
	}
	if rawTC.Type == "custom" {
		return rawTC.ID, rawTC.Function.Name, "{}", true
	}
	return rawTC.ID, rawTC.Function.Name, rawTC.Function.Arguments, true
}

// parseToolArgumentsObject 解析工具调用参数：空串按空对象 {} 处理；
// 非空必须是合法 JSON object（显式拒绝 null、数组与标量），绝不伪造 _raw 键破坏 input 语义。
func parseToolArgumentsObject(raw string) (map[string]any, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return map[string]any{}, nil
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
		return nil, fmt.Errorf("参数不是合法 JSON 对象：%w", err)
	}
	if obj == nil {
		return nil, fmt.Errorf("参数必须是 JSON 对象，不能是 null")
	}
	return obj, nil
}

// normalizeToolArgumentsString 供 Responses function_call.arguments（字符串字段）使用，
// 与 Anthropic input 保持同一套空串/非法 JSON/非对象校验口径。
func normalizeToolArgumentsString(raw string) (string, error) {
	if _, err := parseToolArgumentsObject(raw); err != nil {
		return "", err
	}
	if strings.TrimSpace(raw) == "" {
		return "{}", nil
	}
	return raw, nil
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
		// 未标 type 的旧格式 thinking 记录同样按 thinking 回放（含 thinking/signature）。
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
					return nil, system, fmt.Errorf("工具调用 id=%q name=%q 的 arguments 无效：%w", id, name, err)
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

// mergeExtraBody 先把强类型请求体序列化为 JSON 字段集合（内部消息/blocks 由强类型 struct 直接序列化），
// 再在顶层 envelope 合并 cfg.ExtraBody（ExtraBody 同名键覆盖默认字段，空白键忽略）。
func mergeExtraBody(typedBody any, extra map[string]any) (map[string]json.RawMessage, error) {
	data, err := json.Marshal(typedBody)
	if err != nil {
		return nil, err
	}
	fields := make(map[string]json.RawMessage)
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	for k, v := range extra {
		if strings.TrimSpace(k) == "" {
			continue
		}
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, fmt.Errorf("序列化 ExtraBody 字段 %q 失败：%w", k, err)
		}
		fields[k] = raw
	}
	return fields, nil
}

func callAnthropic(ctx context.Context, cfg config.ModelConfig, system string,
	msgs []openai.ChatCompletionMessageParamUnion, toolDefs []openai.ChatCompletionToolUnionParam,
	maxTokens int64) (*openai.ChatCompletion, error) {
	base := strings.TrimSpace(cfg.BaseURL)
	if base == "" {
		base = "https://api.anthropic.com/v1"
	}
	endpoint := strings.TrimRight(base, "/") + "/messages"
	converted, systemParts, err := buildAnthropicMessages(msgs)
	if err != nil {
		return nil, fmt.Errorf("构造 Anthropic 消息失败：%w", err)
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
		return nil, err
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
					return nil, "", fmt.Errorf("工具调用 id=%q name=%q 的 arguments 无效：%w", id, name, err)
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

func callResponses(ctx context.Context, cfg config.ModelConfig, system string,
	msgs []openai.ChatCompletionMessageParamUnion, toolDefs []openai.ChatCompletionToolUnionParam,
	maxTokens int64) (*openai.ChatCompletion, error) {
	base := strings.TrimSpace(cfg.BaseURL)
	if base == "" {
		base = "https://api.openai.com/v1"
	}
	endpoint := strings.TrimRight(base, "/") + "/responses"
	input, instructions, err := buildResponsesInput(msgs, system)
	if err != nil {
		return nil, fmt.Errorf("构造 Responses 输入失败：%w", err)
	}
	reqBody := responsesRequestBody{
		Model:           cfg.RequestModel(),
		Input:           input,
		MaxOutputTokens: maxTokens,
		Instructions:    instructions,
		Temperature:     cfg.Temperature,
		TopP:            cfg.TopP,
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
		return nil, err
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

func doRawJSON(ctx context.Context, cfg config.ModelConfig, endpoint string, body map[string]json.RawMessage, headers map[string]string) ([]byte, error) {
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
		return nil, &recovery.HTTPError{Code: resp.StatusCode, Body: strings.TrimSpace(string(payload))}
	}
	return payload, nil
}
