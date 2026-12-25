package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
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
// 子代理、压缩摘要与非流式回退共用此入口，保持既有行为与消息/工具转换一致。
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

// callRawModelStreaming 分发 anthropic / responses 协议的原生 SSE 流式适配器。
// onText / onReasoning 接收增量文本（可为 nil）；返回与非流式等价的 ChatCompletion
// 以及累积的思考文本。请求体与消息转换复用非流式路径的构造逻辑。
func callRawModelStreaming(ctx context.Context, cfg config.ModelConfig, system string,
	msgs []openai.ChatCompletionMessageParamUnion, toolDefs []openai.ChatCompletionToolUnionParam,
	maxTokens int64, onText, onReasoning func(string)) (*openai.ChatCompletion, string, error) {
	switch strings.ToLower(strings.TrimSpace(cfg.APIKind)) {
	case config.APIKindAnthropic:
		return callAnthropicStream(ctx, cfg, system, msgs, toolDefs, maxTokens, onText, onReasoning)
	case config.APIKindResponses:
		return callResponsesStream(ctx, cfg, system, msgs, toolDefs, maxTokens, onText, onReasoning)
	default:
		return nil, "", fmt.Errorf("unsupported raw API kind %q", cfg.APIKind)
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

// buildAnthropicRequest 构造 Anthropic Messages 请求（流式与非流式共用）。
// system/cache 断点与消息转换只维护这一份，避免两条路径行为漂移。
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
		return "", nil, fmt.Errorf("构造 Anthropic 消息失败：%w", err)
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
			return fmt.Errorf("解析 anthropic 流事件失败：%w", err)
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
					return nil, "", fmt.Errorf("解析 Anthropic 流式工具参数失败：%w", uerr)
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
		return "", nil, fmt.Errorf("构造 Responses 输入失败：%w", err)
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
		return nil, fmt.Errorf("解析 responses 响应失败：%w", err)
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
			return fmt.Errorf("解析 responses 流事件失败：%w", err)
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
				return fmt.Errorf("解析 responses 完成事件失败：%w", err)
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

// errRawStreamDone 是 SSE 事件处理回调的提前停止信号：
// 收到 message_stop / response.completed 后无需等待连接 EOF。
var errRawStreamDone = errors.New("raw stream done")

// doRawRequest 发送原生协议 POST 请求并返回成功响应；非 2xx 读取错误正文并返回
// *recovery.HTTPError，供恢复阶梯按状态码判定瞬态/流式不支持。
func doRawRequest(ctx context.Context, cfg config.ModelConfig, endpoint string, body map[string]json.RawMessage, headers map[string]string, accept string) (*http.Response, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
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
	if resp.StatusCode >= 400 {
		payload, rerr := io.ReadAll(io.LimitReader(resp.Body, maxRawResponseBytes+1))
		resp.Body.Close()
		if rerr != nil {
			return nil, rerr
		}
		if len(payload) > maxRawResponseBytes {
			payload = payload[:maxRawResponseBytes]
		}
		return nil, &recovery.HTTPError{Code: resp.StatusCode, Body: strings.TrimSpace(string(payload))}
	}
	return resp, nil
}

// readLimitedBody 读取有上限的响应正文，超限报错。
func readLimitedBody(r io.Reader) ([]byte, error) {
	payload, err := io.ReadAll(io.LimitReader(r, maxRawResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(payload) > maxRawResponseBytes {
		return nil, fmt.Errorf("API 响应超过大小上限")
	}
	return payload, nil
}

func doRawJSON(ctx context.Context, cfg config.ModelConfig, endpoint string, body map[string]json.RawMessage, headers map[string]string) ([]byte, error) {
	resp, err := doRawRequest(ctx, cfg, endpoint, body, headers, "")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return readLimitedBody(resp.Body)
}

// readSSEEvents 解析 text/event-stream：按 SSE 规范累积多行 data/event，
// 空行触发回调；不做固定行长限制（bufio.Reader 读行），总字节数设上限。
func readSSEEvents(r io.Reader, handle func(event string, data []byte) error) error {
	br := bufio.NewReader(r)
	var event string
	var dataLines []string
	total := 0
	dispatch := func() error {
		if len(dataLines) == 0 {
			event = ""
			return nil
		}
		data := strings.Join(dataLines, "\n")
		ev := event
		event = ""
		dataLines = dataLines[:0]
		trimmed := strings.TrimSpace(data)
		if trimmed == "" || trimmed == "[DONE]" {
			return nil
		}
		return handle(ev, []byte(data))
	}
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			total += len(line)
			if total > maxRawResponseBytes {
				return fmt.Errorf("API 流式响应超过大小上限")
			}
			line = bytes.TrimRight(line, "\r\n")
			if len(line) == 0 {
				if derr := dispatch(); derr != nil {
					return derr
				}
			} else if line[0] != ':' {
				field, value, found := bytes.Cut(line, []byte(":"))
				if !found {
					field = line
				} else if len(value) > 0 && value[0] == ' ' {
					value = value[1:]
				}
				switch string(field) {
				case "event":
					event = string(value)
				case "data":
					dataLines = append(dataLines, string(value))
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				if derr := dispatch(); derr != nil {
					return derr
				}
				return nil
			}
			return err
		}
	}
}
