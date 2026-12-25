package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"desktop-agent/backend/config"
	"desktop-agent/backend/session"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/packages/param"
)

// ---- 测试辅助（统一 rawContract 前缀，避免与同包其他测试文件重名） ----

type rawContractCapture struct {
	srv     *httptest.Server
	mu      sync.Mutex
	paths   []string
	bodies  [][]byte
	headers []http.Header
	hits    atomic.Int32
}

func rawContractNewServer(t *testing.T, respJSON string) *rawContractCapture {
	t.Helper()
	return rawContractNewRawServer(t, "application/json", respJSON)
}

func rawContractNewSSEServer(t *testing.T, sse string) *rawContractCapture {
	t.Helper()
	return rawContractNewRawServer(t, "text/event-stream", sse)
}

func rawContractNewRawServer(t *testing.T, contentType, body string) *rawContractCapture {
	t.Helper()
	c := &rawContractCapture{}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.hits.Add(1)
		bodyBytes, _ := io.ReadAll(r.Body)
		c.mu.Lock()
		c.paths = append(c.paths, r.URL.Path)
		c.bodies = append(c.bodies, bodyBytes)
		c.headers = append(c.headers, r.Header.Clone())
		c.mu.Unlock()
		w.Header().Set("Content-Type", contentType)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(c.srv.Close)
	return c
}

func (c *rawContractCapture) lastBody(t *testing.T) map[string]any {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.bodies) == 0 {
		t.Fatal("server received no request")
	}
	var m map[string]any
	if err := json.Unmarshal(c.bodies[len(c.bodies)-1], &m); err != nil {
		t.Fatalf("request body is not valid JSON object: %v\nraw=%s", err, string(c.bodies[len(c.bodies)-1]))
	}
	return m
}

func rawContractMap(t *testing.T, v any) map[string]any {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("expected JSON object, got %T (%v)", v, v)
	}
	return m
}

func rawContractSlice(t *testing.T, v any) []any {
	t.Helper()
	s, ok := v.([]any)
	if !ok {
		t.Fatalf("expected JSON array, got %T (%v)", v, v)
	}
	return s
}

func rawContractString(t *testing.T, m map[string]any, key string) string {
	t.Helper()
	s, ok := m[key].(string)
	if !ok {
		t.Fatalf("expected string field %q, got %T (%v)", key, m[key], m[key])
	}
	return s
}

func rawContractToolCall(id, name, args string) openai.ChatCompletionMessageToolCallUnionParam {
	return openai.ChatCompletionMessageToolCallUnionParam{
		OfFunction: &openai.ChatCompletionMessageFunctionToolCallParam{
			ID: id,
			Function: openai.ChatCompletionMessageFunctionToolCallFunctionParam{
				Name:      name,
				Arguments: args,
			},
		},
	}
}

func rawContractAssistantMsg(content string, calls ...openai.ChatCompletionMessageToolCallUnionParam) openai.ChatCompletionMessageParamUnion {
	a := &openai.ChatCompletionAssistantMessageParam{ToolCalls: calls}
	if content != "" {
		a.Content.OfString = openai.String(content)
	}
	return openai.ChatCompletionMessageParamUnion{OfAssistant: a}
}

func rawContractFunctionTool(name, desc string, params map[string]any) openai.ChatCompletionToolUnionParam {
	fn := openai.FunctionDefinitionParam{Name: name, Parameters: params}
	if desc != "" {
		fn.Description = openai.String(desc)
	}
	return openai.ChatCompletionFunctionTool(fn)
}

func rawContractFloatPtr(v float64) *float64 { return &v }
func rawContractIntPtr(v int) *int           { return &v }
func rawContractBoolPtr(v bool) *bool        { return &v }

func rawContractUnknownPart(rawJSON string) openai.ChatCompletionContentPartUnionParam {
	var p openai.ChatCompletionContentPartUnionParam
	param.SetJSON([]byte(rawJSON), &p)
	return p
}

const rawContractAnthropicOKResp = `{"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":3,"output_tokens":2}}`
const rawContractResponsesOKResp = `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":3,"output_tokens":2}}`

// ---- Anthropic 契约测试 ----

func TestRawContractAnthropicSystemMergeToolsAndExtraBody(t *testing.T) {
	capSrv := rawContractNewServer(t, rawContractAnthropicOKResp)
	cfg := config.ModelConfig{
		Name: "claude", ModelID: "claude-contract", BaseURL: capSrv.srv.URL,
		APIKey: "secret", APIKind: config.APIKindAnthropic,
		Temperature:     rawContractFloatPtr(0.4),
		TopP:            rawContractFloatPtr(0.8),
		Stop:            []string{"END"},
		ReasoningBudget: rawContractIntPtr(2048),
		ToolChoice:      "required",
		ExtraBody: map[string]any{
			"top_p":    0.65, // ExtraBody 同名键覆盖采样参数
			"metadata": map[string]any{"user_id": "u-1"},
			"   ":      "空白键不应发送",
		},
	}
	msgs := []openai.ChatCompletionMessageParamUnion{
		openai.SystemMessage("sys-one"),
		openai.UserMessage("u1"),
		openai.UserMessage("u2"),
		openai.DeveloperMessage("dev-two"),
		rawContractAssistantMsg("我来查",
			rawContractToolCall("tool_1", "weather", `{"city":"北京"}`),
			rawContractToolCall("tool_2", "weather", "  "),
		),
		openai.ToolMessage("晴", "tool_1"),
		openai.ToolMessage("多云", "tool_2"),
		openai.AssistantMessage("都查到了"),
	}
	tools := []openai.ChatCompletionToolUnionParam{
		rawContractFunctionTool("weather", "查询天气", map[string]any{
			"type":       "object",
			"properties": map[string]any{"city": map[string]any{"type": "string"}},
		}),
		rawContractFunctionTool("no_params", "", nil),
	}
	resp, err := callRawModel(context.Background(), cfg, "caller-sys", msgs, tools, 4096)
	if err != nil {
		t.Fatalf("callRawModel: %v", err)
	}
	if resp.Choices[0].Message.Content != "ok" {
		t.Fatalf("unexpected resp content: %q", resp.Choices[0].Message.Content)
	}

	c := rawContractCaptureState(capSrv)
	if c.path != "/messages" || c.headers.Get("x-api-key") != "secret" || c.headers.Get("anthropic-version") != "2023-06-01" {
		t.Fatalf("path=%q key=%q version=%q", c.path, c.headers.Get("x-api-key"), c.headers.Get("anthropic-version"))
	}
	body := capSrv.lastBody(t)
	if rawContractString(t, body, "system") != "caller-sys\n\nsys-one\n\ndev-two" {
		t.Errorf("system = %q", body["system"])
	}
	if body["model"] != "claude-contract" || body["max_tokens"] != float64(4096) {
		t.Errorf("model/max_tokens = %v / %v", body["model"], body["max_tokens"])
	}
	if body["temperature"] != 0.4 || body["top_p"] != 0.65 {
		t.Errorf("temperature/top_p = %v / %v", body["temperature"], body["top_p"])
	}
	if _, ok := body["   "]; ok {
		t.Errorf("whitespace ExtraBody key leaked: %v", body)
	}
	if rawContractString(t, rawContractMap(t, body["metadata"]), "user_id") != "u-1" {
		t.Errorf("ExtraBody metadata lost: %v", body["metadata"])
	}
	think := rawContractMap(t, body["thinking"])
	if think["type"] != "enabled" || think["budget_tokens"] != float64(2048) {
		t.Errorf("thinking = %v", think)
	}
	if rawContractString(t, rawContractMap(t, body["tool_choice"]), "type") != "any" {
		t.Errorf("tool_choice required should map to any: %v", body["tool_choice"])
	}

	toolsOut := rawContractSlice(t, body["tools"])
	if len(toolsOut) != 2 {
		t.Fatalf("tools len = %d", len(toolsOut))
	}
	tool0 := rawContractMap(t, toolsOut[0])
	if tool0["name"] != "weather" || tool0["description"] != "查询天气" {
		t.Errorf("tool0 = %v", tool0)
	}
	schema0 := rawContractMap(t, tool0["input_schema"])
	props := rawContractMap(t, schema0["properties"])
	if _, ok := props["city"]; !ok {
		t.Errorf("input_schema properties lost: %v", schema0)
	}
	schema1 := rawContractMap(t, rawContractMap(t, toolsOut[1])["input_schema"])
	if schema1["type"] != "object" {
		t.Errorf("default input_schema = %v", schema1)
	}
	if _, ok := schema1["properties"]; !ok {
		t.Errorf("default input_schema missing properties: %v", schema1)
	}

	msgsOut := rawContractSlice(t, body["messages"])
	if len(msgsOut) != 4 {
		t.Fatalf("messages len = %d, want 4: %v", len(msgsOut), msgsOut)
	}
	// [0] 相邻 user 合并（developer/system 只进 system，不打断 user 合并）
	m0 := rawContractMap(t, msgsOut[0])
	if m0["role"] != "user" {
		t.Fatalf("m0 role = %v", m0["role"])
	}
	uBlocks := rawContractSlice(t, m0["content"])
	if len(uBlocks) != 2 || rawContractString(t, rawContractMap(t, uBlocks[0]), "text") != "u1" ||
		rawContractString(t, rawContractMap(t, uBlocks[1]), "text") != "u2" {
		t.Errorf("merged user blocks = %v", uBlocks)
	}
	// [1] assistant 文本 + 两个 tool_use；空参数解析为 {} 而非 _raw
	m1 := rawContractMap(t, msgsOut[1])
	if m1["role"] != "assistant" {
		t.Fatalf("m1 role = %v", m1["role"])
	}
	aBlocks := rawContractSlice(t, m1["content"])
	if len(aBlocks) != 3 {
		t.Fatalf("assistant blocks = %v", aBlocks)
	}
	tu0 := rawContractMap(t, aBlocks[1])
	tu1 := rawContractMap(t, aBlocks[2])
	if tu0["type"] != "tool_use" || tu0["id"] != "tool_1" || tu0["name"] != "weather" {
		t.Errorf("tool_use[0] = %v", tu0)
	}
	in0 := rawContractMap(t, tu0["input"])
	if in0["city"] != "北京" {
		t.Errorf("tool_use[0] input = %v", in0)
	}
	if tu1["type"] != "tool_use" || tu1["id"] != "tool_2" {
		t.Errorf("tool_use[1] = %v", tu1)
	}
	in1 := rawContractMap(t, tu1["input"])
	if len(in1) != 0 {
		t.Errorf("blank arguments should become {}, got %v", in1)
	}
	if _, hasRaw := in1["_raw"]; hasRaw {
		t.Errorf("forbidden _raw key present: %v", in1)
	}
	// [2] 多个并行 tool_result 合入同一个 user 消息，且位于 assistant tool_use 之后
	m2 := rawContractMap(t, msgsOut[2])
	if m2["role"] != "user" {
		t.Fatalf("m2 role = %v", m2["role"])
	}
	trBlocks := rawContractSlice(t, m2["content"])
	if len(trBlocks) != 2 {
		t.Fatalf("expected 2 tool_result blocks merged in one user message, got %v", trBlocks)
	}
	tr0 := rawContractMap(t, trBlocks[0])
	tr1 := rawContractMap(t, trBlocks[1])
	if tr0["type"] != "tool_result" || tr0["tool_use_id"] != "tool_1" || tr0["content"] != "晴" {
		t.Errorf("tool_result[0] = %v", tr0)
	}
	if tr1["type"] != "tool_result" || tr1["tool_use_id"] != "tool_2" || tr1["content"] != "多云" {
		t.Errorf("tool_result[1] = %v", tr1)
	}
	m3 := rawContractMap(t, msgsOut[3])
	if m3["role"] != "assistant" {
		t.Errorf("m3 role = %v", m3["role"])
	}
}

type rawContractCaptureInfo struct {
	path    string
	headers http.Header
}

func rawContractCaptureState(c *rawContractCapture) rawContractCaptureInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.paths) == 0 {
		return rawContractCaptureInfo{}
	}
	return rawContractCaptureInfo{path: c.paths[len(c.paths)-1], headers: c.headers[len(c.headers)-1]}
}

func TestRawContractAnthropicImagesAndUnknownParts(t *testing.T) {
	capSrv := rawContractNewServer(t, rawContractAnthropicOKResp)
	cfg := config.ModelConfig{Name: "claude", BaseURL: capSrv.srv.URL, APIKind: config.APIKindAnthropic}

	overridePart := param.Override[openai.ChatCompletionContentPartUnionParam](map[string]any{
		"type":      "video_url",
		"video_url": map[string]any{"url": "https://example.com/v.mp4"},
	})
	parts := []openai.ChatCompletionContentPartUnionParam{
		openai.TextContentPart("看图与附件"),
		openai.ImageContentPart(openai.ChatCompletionContentPartImageImageURLParam{URL: "data:image/jpeg;base64,QUJD"}),
		openai.ImageContentPart(openai.ChatCompletionContentPartImageImageURLParam{URL: "https://example.com/p.png"}),
		overridePart,
		rawContractUnknownPart(`{"type":"document","document":{}}`),
		openai.InputAudioContentPart(openai.ChatCompletionContentPartInputAudioInputAudioParam{Data: "AAAA", Format: "wav"}),
	}
	_, err := callRawModel(context.Background(), cfg, "", []openai.ChatCompletionMessageParamUnion{openai.UserMessage(parts)}, nil, 512)
	if err != nil {
		t.Fatalf("callRawModel: %v", err)
	}
	body := capSrv.lastBody(t)
	msgsOut := rawContractSlice(t, body["messages"])
	if len(msgsOut) != 1 {
		t.Fatalf("messages = %v", msgsOut)
	}
	blocks := rawContractSlice(t, rawContractMap(t, msgsOut[0])["content"])
	if len(blocks) != 6 {
		t.Fatalf("blocks len = %d, want 6: %v", len(blocks), blocks)
	}
	b0 := rawContractMap(t, blocks[0])
	if b0["type"] != "text" || b0["text"] != "看图与附件" {
		t.Errorf("b0 = %v", b0)
	}
	b1 := rawContractMap(t, blocks[1])
	s1 := rawContractMap(t, b1["source"])
	if b1["type"] != "image" || s1["type"] != "base64" || s1["media_type"] != "image/jpeg" || s1["data"] != "QUJD" {
		t.Errorf("base64 image block = %v", b1)
	}
	if _, ok := s1["url"]; ok {
		t.Errorf("base64 source should not carry url: %v", s1)
	}
	b2 := rawContractMap(t, blocks[2])
	s2 := rawContractMap(t, b2["source"])
	if b2["type"] != "image" || s2["type"] != "url" || s2["url"] != "https://example.com/p.png" {
		t.Errorf("url image block = %v", b2)
	}
	if _, ok := s2["data"]; ok {
		t.Errorf("url source should not carry data: %v", s2)
	}
	wantNotices := []string{
		"[不支持的消息分片类型已省略: video_url]",
		"[不支持的消息分片类型已省略: document]",
		"[不支持的消息分片类型已省略: input_audio]",
	}
	for i, want := range wantNotices {
		blk := rawContractMap(t, blocks[3+i])
		if blk["type"] != "text" || blk["text"] != want {
			t.Errorf("unknown part block[%d] = %v, want text %q", i, blk, want)
		}
	}
}

func TestRawContractAnthropicThinkingRedactedAndPrivateFields(t *testing.T) {
	// 用真实响应 -> assistantMessageParam -> session 持久化往返，验证 signature 与 redacted_thinking 回放不丢。
	resp, err := chatCompletionFromMap(map[string]any{
		"id": "anthropic", "object": "chat.completion", "created": 0, "model": "claude-x",
		"choices": []any{map[string]any{
			"index": 0, "finish_reason": "stop",
			"message": map[string]any{
				"role": "assistant", "content": "最终回答",
				anthropicThinkingField: []any{
					map[string]any{"type": "thinking", "thinking": "推理过程", "signature": "sig-xyz"},
					map[string]any{"type": "redacted_thinking", "data": "encrypted-blob"},
					map[string]any{"type": "thinking", "thinking": "", "signature": ""}, // 空块跳过
				},
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	assistantParam := assistantMessageParam(resp.Choices[0].Message)
	// 同时塞入其他私有扩展字段：绝不能作为未知 content block 泄漏出去。
	assistantParam.OfAssistant.SetExtraFields(map[string]any{
		anthropicThinkingField: []any{
			map[string]any{"type": "thinking", "thinking": "推理过程", "signature": "sig-xyz"},
			map[string]any{"type": "redacted_thinking", "data": "encrypted-blob"},
		},
		"another_private_field": "secret-meta",
	})

	store := session.NewStore(t.TempDir())
	sid := "s-contract-thinking"
	if err := store.Save(sid, []openai.ChatCompletionMessageParamUnion{openai.UserMessage("问题"), assistantParam}, nil); err != nil {
		t.Fatal(err)
	}
	persisted, _ := store.Load(sid)
	if len(persisted) != 2 {
		t.Fatalf("persisted len = %d", len(persisted))
	}

	capSrv := rawContractNewServer(t, rawContractAnthropicOKResp)
	cfg := config.ModelConfig{Name: "claude", BaseURL: capSrv.srv.URL, APIKind: config.APIKindAnthropic}
	if _, err := callRawModel(context.Background(), cfg, "", persisted, nil, 1024); err != nil {
		t.Fatalf("callRawModel: %v", err)
	}
	body := capSrv.lastBody(t)
	msgsOut := rawContractSlice(t, body["messages"])
	if len(msgsOut) != 2 {
		t.Fatalf("messages = %v", msgsOut)
	}
	m1 := rawContractMap(t, msgsOut[1])
	if _, leaked := m1[anthropicThinkingField]; leaked {
		t.Errorf("private field leaked onto message object: %v", m1)
	}
	blocks := rawContractSlice(t, m1["content"])
	if len(blocks) != 3 {
		t.Fatalf("assistant replay blocks = %v, want 3", blocks)
	}
	b0 := rawContractMap(t, blocks[0])
	if b0["type"] != "thinking" || b0["thinking"] != "推理过程" || b0["signature"] != "sig-xyz" {
		t.Errorf("thinking block = %v", b0)
	}
	b1 := rawContractMap(t, blocks[1])
	if b1["type"] != "redacted_thinking" || b1["data"] != "encrypted-blob" {
		t.Errorf("redacted_thinking block = %v", b1)
	}
	b2 := rawContractMap(t, blocks[2])
	if b2["type"] != "text" || b2["text"] != "最终回答" {
		t.Errorf("text block = %v", b2)
	}
	for i, raw := range blocks {
		blk := rawContractMap(t, raw)
		if _, ok := blk["another_private_field"]; ok {
			t.Errorf("private extra key leaked into block %d: %v", i, blk)
		}
		if blk["type"] != "thinking" && blk["type"] != "redacted_thinking" && blk["type"] != "text" {
			t.Errorf("unexpected block type at %d: %v", i, blk)
		}
	}
}

func TestRawContractToolChoiceVariants(t *testing.T) {
	for _, tc := range []struct {
		choice string
		want   string
	}{
		{"auto", "auto"},
		{"required", "any"},
		{"none", "none"},
		{"", ""},
	} {
		capSrv := rawContractNewServer(t, rawContractAnthropicOKResp)
		cfg := config.ModelConfig{Name: "claude", BaseURL: capSrv.srv.URL, APIKind: config.APIKindAnthropic, ToolChoice: tc.choice}
		tools := []openai.ChatCompletionToolUnionParam{rawContractFunctionTool("f", "", nil)}
		if _, err := callRawModel(context.Background(), cfg, "", []openai.ChatCompletionMessageParamUnion{openai.UserMessage("hi")}, tools, 100); err != nil {
			t.Fatalf("choice %q: %v", tc.choice, err)
		}
		body := capSrv.lastBody(t)
		if tc.want == "" {
			if _, ok := body["tool_choice"]; ok {
				t.Errorf("choice %q should omit tool_choice, got %v", tc.choice, body["tool_choice"])
			}
			continue
		}
		got := rawContractString(t, rawContractMap(t, body["tool_choice"]), "type")
		if got != tc.want {
			t.Errorf("choice %q mapped to %q, want %q", tc.choice, got, tc.want)
		}
	}
}

func TestRawContractAnthropicInvalidArgumentsRejected(t *testing.T) {
	invalidArgs := []string{
		`{"a":`,          // 截断 JSON
		`{"a":}`,         // 语法错误
		`null`,           // null 不是对象
		`[1,2]`,          // 数组不是对象
		`123`,            // 数字不是对象
		`true`,           // 布尔不是对象
		`"plain string"`, // 字符串不是对象
	}
	for _, rawArgs := range invalidArgs {
		t.Run(fmt.Sprintf("%q", rawArgs), func(t *testing.T) {
			capSrv := rawContractNewServer(t, rawContractAnthropicOKResp)
			cfg := config.ModelConfig{Name: "claude", BaseURL: capSrv.srv.URL, APIKind: config.APIKindAnthropic}
			msgs := []openai.ChatCompletionMessageParamUnion{
				rawContractAssistantMsg("", rawContractToolCall("call_bad", "do_it", rawArgs)),
			}
			resp, err := callRawModel(context.Background(), cfg, "", msgs, nil, 100)
			if err == nil || resp != nil {
				t.Fatalf("invalid args %q must return error, got resp=%v err=%v", rawArgs, resp, err)
			}
			if !strings.Contains(err.Error(), "call_bad") || !strings.Contains(err.Error(), "do_it") {
				t.Errorf("error should identify tool call id/name: %v", err)
			}
			if strings.Contains(err.Error(), "_raw") {
				t.Errorf("error should not mention legacy _raw fallback: %v", err)
			}
			if capSrv.hits.Load() != 0 {
				t.Errorf("invalid arguments must fail before HTTP request, hits=%d", capSrv.hits.Load())
			}
			// callAnthropic 直接调用同样返回 error。
			if _, directErr := callAnthropic(context.Background(), cfg, "", msgs, nil, 100); directErr == nil {
				t.Errorf("callAnthropic should propagate arguments error")
			}
		})
	}
}

// ---- Responses 契约测试 ----

func TestRawContractResponsesFullContract(t *testing.T) {
	capSrv := rawContractNewServer(t, rawContractResponsesOKResp)
	cfg := config.ModelConfig{
		Name: "gpt", ModelID: "gpt-resp-contract", BaseURL: capSrv.srv.URL, APIKey: "tok",
		APIKind:         config.APIKindResponses,
		Temperature:     rawContractFloatPtr(0.2),
		TopP:            rawContractFloatPtr(0.9),
		ToolChoice:      "auto",
		ResponseFormat:  "json_object",
		ReasoningEffort: "high",
		ExtraBody: map[string]any{
			"parallel_tool_calls": false,
			"max_output_tokens":   123, // ExtraBody 覆盖默认 token 上限
		},
	}
	parts := []openai.ChatCompletionContentPartUnionParam{
		openai.TextContentPart("看图"),
		openai.ImageContentPart(openai.ChatCompletionContentPartImageImageURLParam{URL: "data:image/png;base64,AAAA"}),
		openai.ImageContentPart(openai.ChatCompletionContentPartImageImageURLParam{URL: "https://example.com/a.jpg"}),
		rawContractUnknownPart(`{"type":"audio"} `),
	}
	msgs := []openai.ChatCompletionMessageParamUnion{
		openai.SystemMessage("sys-inst"),
		openai.UserMessage(parts),
		openai.DeveloperMessage("dev-inst"),
		rawContractAssistantMsg("调用工具",
			rawContractToolCall("c1", "fn1", `{"a":true}`),
			rawContractToolCall("c2", "fn2", ""),
		),
		openai.ToolMessage("r1", "c1"),
		openai.ToolMessage("r2", "c2"),
	}
	tools := []openai.ChatCompletionToolUnionParam{
		rawContractFunctionTool("fn1", "函数一", map[string]any{"type": "object"}),
	}
	resp, err := callRawModel(context.Background(), cfg, "caller-inst", msgs, tools, 800)
	if err != nil {
		t.Fatalf("callRawModel responses: %v", err)
	}
	if resp.Choices[0].Message.Content != "ok" {
		t.Fatalf("resp content = %q", resp.Choices[0].Message.Content)
	}

	c := rawContractCaptureState(capSrv)
	if c.path != "/responses" || c.headers.Get("Authorization") != "Bearer tok" {
		t.Errorf("path=%q auth=%q", c.path, c.headers.Get("Authorization"))
	}
	body := capSrv.lastBody(t)
	if rawContractString(t, body, "instructions") != "caller-inst\n\nsys-inst\n\ndev-inst" {
		t.Errorf("instructions = %q", body["instructions"])
	}
	if body["model"] != "gpt-resp-contract" || body["max_output_tokens"] != float64(123) {
		t.Errorf("model/max_output_tokens = %v / %v", body["model"], body["max_output_tokens"])
	}
	if body["parallel_tool_calls"] != false || body["tool_choice"] != "auto" {
		t.Errorf("ExtraBody/tool_choice = %v / %v", body["parallel_tool_calls"], body["tool_choice"])
	}
	textCfg := rawContractMap(t, body["text"])
	if rawContractString(t, rawContractMap(t, textCfg["format"]), "type") != "json_object" {
		t.Errorf("text format = %v", body["text"])
	}
	if rawContractString(t, rawContractMap(t, body["reasoning"]), "effort") != "high" {
		t.Errorf("reasoning = %v", body["reasoning"])
	}
	toolsOut := rawContractSlice(t, body["tools"])
	tool0 := rawContractMap(t, toolsOut[0])
	if tool0["type"] != "function" || tool0["name"] != "fn1" || tool0["description"] != "函数一" {
		t.Errorf("responses tool0 = %v", tool0)
	}
	if _, ok := tool0["parameters"]; !ok {
		t.Errorf("responses tool parameters missing: %v", tool0)
	}

	input := rawContractSlice(t, body["input"])
	if len(input) != 6 {
		t.Fatalf("input len = %d, want 6: %v", len(input), input)
	}
	u0 := rawContractMap(t, input[0])
	if u0["role"] != "user" {
		t.Errorf("input[0] = %v", u0)
	}
	up := rawContractSlice(t, u0["content"])
	if len(up) != 4 {
		t.Fatalf("user parts len = %d: %v", len(up), up)
	}
	p0 := rawContractMap(t, up[0])
	if p0["type"] != "input_text" || p0["text"] != "看图" {
		t.Errorf("part0 = %v", p0)
	}
	p1 := rawContractMap(t, up[1])
	if p1["type"] != "input_image" || p1["image_url"] != "data:image/png;base64,AAAA" {
		t.Errorf("part1 (data URL image) = %v", p1)
	}
	p2 := rawContractMap(t, up[2])
	if p2["type"] != "input_image" || p2["image_url"] != "https://example.com/a.jpg" {
		t.Errorf("part2 (http URL image) = %v", p2)
	}
	p3 := rawContractMap(t, up[3])
	if p3["type"] != "input_text" || p3["text"] != "[不支持的消息分片类型已省略: audio]" {
		t.Errorf("part3 unknown notice = %v", p3)
	}

	a1 := rawContractMap(t, input[1])
	if a1["role"] != "assistant" || a1["content"] != "调用工具" {
		t.Errorf("assistant message item = %v", a1)
	}
	fc0 := rawContractMap(t, input[2])
	if fc0["type"] != "function_call" || fc0["call_id"] != "c1" || fc0["name"] != "fn1" {
		t.Errorf("function_call[0] = %v", fc0)
	}
	args0, ok := fc0["arguments"].(string)
	if !ok {
		t.Fatalf("function_call.arguments must be string, got %T", fc0["arguments"])
	}
	var argsObj map[string]any
	if err := json.Unmarshal([]byte(args0), &argsObj); err != nil || argsObj["a"] != true {
		t.Errorf("function_call arguments JSON = %q (%v)", args0, err)
	}
	fc1 := rawContractMap(t, input[3])
	if fc1["type"] != "function_call" || fc1["call_id"] != "c2" || fc1["arguments"] != "{}" {
		t.Errorf("empty args function_call should normalize to {}, got %v", fc1)
	}
	out0 := rawContractMap(t, input[4])
	if out0["type"] != "function_call_output" || out0["call_id"] != "c1" || out0["output"] != "r1" {
		t.Errorf("function_call_output[0] = %v", out0)
	}
	out1 := rawContractMap(t, input[5])
	if out1["type"] != "function_call_output" || out1["call_id"] != "c2" || out1["output"] != "r2" {
		t.Errorf("function_call_output[1] = %v", out1)
	}
}

func TestRawContractResponsesInvalidArgumentsRejected(t *testing.T) {
	for _, rawArgs := range []string{`{`, `[1]`, `null`, `"s"`, `{"x":}`} {
		capSrv := rawContractNewServer(t, rawContractResponsesOKResp)
		cfg := config.ModelConfig{Name: "gpt", BaseURL: capSrv.srv.URL, APIKind: config.APIKindResponses}
		msgs := []openai.ChatCompletionMessageParamUnion{
			rawContractAssistantMsg("", rawContractToolCall("call_bad", "fn_bad", rawArgs)),
		}
		resp, err := callRawModel(context.Background(), cfg, "", msgs, nil, 100)
		if err == nil || resp != nil {
			t.Fatalf("responses invalid args %q must return error, got resp=%v err=%v", rawArgs, resp, err)
		}
		if !strings.Contains(err.Error(), "call_bad") {
			t.Errorf("responses error should identify call id: %v", err)
		}
		if strings.Contains(err.Error(), "_raw") {
			t.Errorf("responses error must not reference _raw: %v", err)
		}
		if capSrv.hits.Load() != 0 {
			t.Errorf("responses invalid args must not send HTTP, hits=%d", capSrv.hits.Load())
		}
		// 压缩摘要路径（compactCallerFor）也复用同一转换，必须向上传播错误。
		compactFn := compactCallerFor(cfg, openai.Client{})
		if _, cErr := compactFn(context.Background(), cfg.RequestModel(), msgs, 100); cErr == nil {
			t.Errorf("compactCallerFor should propagate arguments conversion error")
		}
	}
}

// TestRawContractStreamConfiguredSharesConversion 验证原生协议开启 Stream 配置时，
// 主对话候选调用（callLLMWithCandidate）走原生 SSE 流式并发出增量/定稿事件；
// 消息/工具参数校验与压缩等非流式路径共用同一套转换逻辑。
func TestRawContractStreamConfiguredSharesConversion(t *testing.T) {
	const anthropicSSE = "event: message_start\n" +
		`data: {"type":"message_start","message":{"usage":{"input_tokens":3}}}` + "\n\n" +
		"event: content_block_start\n" +
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}` + "\n\n" +
		"event: content_block_delta\n" +
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"o"}}` + "\n\n" +
		"event: content_block_delta\n" +
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"k"}}` + "\n\n" +
		"event: message_delta\n" +
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}` + "\n\n" +
		"event: message_stop\n" +
		`data: {"type":"message_stop"}` + "\n\n"
	const responsesSSE = "event: response.output_text.delta\n" +
		`data: {"type":"response.output_text.delta","output_index":0,"delta":"o"}` + "\n\n" +
		"event: response.output_text.delta\n" +
		`data: {"type":"response.output_text.delta","output_index":0,"delta":"k"}` + "\n\n" +
		"event: response.completed\n" +
		`data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":3,"output_tokens":2}}}` + "\n\n"

	for _, kind := range []string{config.APIKindAnthropic, config.APIKindResponses} {
		sse := anthropicSSE
		wantPath := "/messages"
		if kind == config.APIKindResponses {
			sse = responsesSSE
			wantPath = "/responses"
		}
		capSrv := rawContractNewSSEServer(t, sse)
		cfgMgr := config.LoadConfigFrom(filepath.Join(t.TempDir(), "config.json"))
		mc := config.ModelConfig{
			Name: "m-" + kind, ModelID: "model-id", BaseURL: capSrv.srv.URL, APIKey: "k",
			APIKind: kind, Stream: rawContractBoolPtr(true), MaxTokens: rawContractIntPtr(512),
		}
		if err := cfgMgr.SetModels([]config.ModelConfig{mc}, mc.Name); err != nil {
			t.Fatal(err)
		}
		ag := NewAgent(Params{Cfg: cfgMgr})
		var events []AgentEvent
		ag.SetOnEvent(func(ev AgentEvent) { events = append(events, ev) })
		st := &turnState{model: mc.Name, modelConfig: mc, client: NewModelClient(mc)}
		cand := modelCandidate{cfg: mc, client: NewModelClient(mc)}

		msgs := []openai.ChatCompletionMessageParamUnion{openai.UserMessage("hi")}
		resp, err := ag.callLLMWithCandidate(context.Background(), st, cand, "sys", msgs, nil)
		if err != nil {
			t.Fatalf("kind=%s stream-configured call: %v", kind, err)
		}
		if resp.Choices[0].Message.Content != "ok" {
			t.Errorf("kind=%s content = %q", kind, resp.Choices[0].Message.Content)
		}
		c := rawContractCaptureState(capSrv)
		if c.path != wantPath {
			t.Errorf("kind=%s hit path %q, want %q", kind, c.path, wantPath)
		}
		body := capSrv.lastBody(t)
		if stream, _ := body["stream"].(bool); !stream {
			t.Errorf("kind=%s native streaming request must emit stream=true, body=%v", kind, body)
		}
		var deltas strings.Builder
		var committed string
		for _, ev := range events {
			switch ev.Kind {
			case EventTextDelta:
				deltas.WriteString(ev.Text)
			case EventTextCommit:
				committed = ev.Text
			}
		}
		if deltas.String() != "ok" || committed != "ok" {
			t.Errorf("kind=%s events deltas=%q committed=%q, want ok", kind, deltas.String(), committed)
		}

		// 同一路径下非法 arguments 同样返回错误且不发起 HTTP。
		badMsgs := []openai.ChatCompletionMessageParamUnion{
			rawContractAssistantMsg("", rawContractToolCall("call_bad", "fn", `{"broken":`)),
		}
		before := capSrv.hits.Load()
		if _, err := ag.callLLMWithCandidate(context.Background(), st, cand, "sys", badMsgs, nil); err == nil {
			t.Errorf("kind=%s stream-configured call should reject invalid tool arguments", kind)
		}
		if capSrv.hits.Load() != before {
			t.Errorf("kind=%s invalid arguments sent HTTP requests", kind)
		}
	}
}
