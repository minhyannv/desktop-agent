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
	"strings"

	"desktop-agent/backend/config"
	"desktop-agent/backend/errcode"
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
		return nil, errcode.Errorf(errcode.ErrArgumentsAreNotAValidJsonObject, err)
	}
	if obj == nil {
		return nil, errcode.Errorf(errcode.ErrArgumentsMustBeAJsonObjectNotNull)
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
			return nil, errcode.Errorf(errcode.ErrFailedToSerializeExtrabodyField, k, err)
		}
		fields[k] = raw
	}
	return fields, nil
}

// buildAnthropicRequest 构造 Anthropic Messages 请求（流式与非流式共用）。
// system/cache 断点与消息转换只维护这一份，避免两条路径行为漂移。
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
		return nil, errcode.Errorf(errcode.ErrApiResponseExceedsTheSizeLimit)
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
				return errcode.Errorf(errcode.ErrApiStreamingResponseExceedsTheSizeLimit)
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
