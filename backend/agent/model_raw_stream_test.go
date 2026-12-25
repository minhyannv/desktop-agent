package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"desktop-agent/backend/config"
	"desktop-agent/backend/recovery"

	"github.com/openai/openai-go/v3"
)

func streamTestServer(t *testing.T, contentType, body string, onReq func(reqBody map[string]any)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if onReq != nil {
			var m map[string]any
			if err := json.Unmarshal(raw, &m); err == nil {
				onReq(m)
			}
		}
		w.Header().Set("Content-Type", contentType)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// Anthropic SSE：thinking + redacted_thinking + text + 分片 tool_use，
// 流式结果必须与非流式同构（含 signature 私有字段与缓存 usage 口径）。
func TestAnthropicStreamAccumulatesThinkingTextToolsAndUsage(t *testing.T) {
	const sse = `event: message_start
data: {"type":"message_start","message":{"usage":{"input_tokens":10,"cache_read_input_tokens":4,"cache_creation_input_tokens":2}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"先想"}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-1"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: content_block_start
data: {"type":"content_block_start","index":1,"content_block":{"type":"redacted_thinking","data":"blob"}}

event: content_block_stop
data: {"type":"content_block_stop","index":1}

event: content_block_start
data: {"type":"content_block_start","index":2,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":2,"delta":{"type":"text_delta","text":"答"}}

event: content_block_delta
data: {"type":"content_block_delta","index":2,"delta":{"type":"text_delta","text":"案"}}

event: content_block_start
data: {"type":"content_block_start","index":3,"content_block":{"type":"tool_use","id":"toolu_1","name":"weather","input":{}}}

event: content_block_delta
data: {"type":"content_block_delta","index":3,"delta":{"type":"input_json_delta","partial_json":"{\"ci"}}

event: content_block_delta
data: {"type":"content_block_delta","index":3,"delta":{"type":"input_json_delta","partial_json":"ty\":\"北京\"}"}}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":7}}

event: message_stop
data: {"type":"message_stop"}

`
	var gotBody map[string]any
	srv := streamTestServer(t, "text/event-stream", sse, func(m map[string]any) { gotBody = m })
	cfg := config.ModelConfig{Name: "claude", ModelID: "claude-x", BaseURL: srv.URL, APIKey: "k", APIKind: config.APIKindAnthropic}

	var textDeltas, reasoningDeltas []string
	resp, reasoning, err := callRawModelStreaming(context.Background(), cfg, "sys",
		[]openai.ChatCompletionMessageParamUnion{openai.UserMessage("hi")}, nil, 512,
		func(s string) { textDeltas = append(textDeltas, s) },
		func(s string) { reasoningDeltas = append(reasoningDeltas, s) })
	if err != nil {
		t.Fatalf("callRawModelStreaming: %v", err)
	}
	if stream, _ := gotBody["stream"].(bool); !stream {
		t.Errorf("request stream = %v, want true", gotBody["stream"])
	}
	if strings.Join(textDeltas, "") != "答案" {
		t.Errorf("text deltas = %v", textDeltas)
	}
	if strings.Join(reasoningDeltas, "") != "先想" || reasoning != "先想" {
		t.Errorf("reasoning deltas = %v reasoning = %q", reasoningDeltas, reasoning)
	}
	if len(resp.Choices) != 1 {
		t.Fatalf("choices = %+v", resp.Choices)
	}
	msg := resp.Choices[0].Message
	if msg.Content != "答案" || resp.Choices[0].FinishReason != "tool_calls" {
		t.Errorf("content/finish = %q / %q", msg.Content, resp.Choices[0].FinishReason)
	}
	if len(msg.ToolCalls) != 1 || msg.ToolCalls[0].ID != "toolu_1" || msg.ToolCalls[0].Function.Name != "weather" {
		t.Fatalf("tool calls = %+v", msg.ToolCalls)
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(msg.ToolCalls[0].Function.Arguments), &args); err != nil || args["city"] != "北京" {
		t.Errorf("tool arguments = %q err=%v", msg.ToolCalls[0].Function.Arguments, err)
	}
	if resp.Usage.PromptTokens != 16 || resp.Usage.CompletionTokens != 7 ||
		resp.Usage.TotalTokens != 23 || resp.Usage.PromptTokensDetails.CachedTokens != 6 {
		t.Errorf("usage = %+v", resp.Usage)
	}
	var rawMsg map[string]any
	if err := json.Unmarshal([]byte(msg.RawJSON()), &rawMsg); err != nil {
		t.Fatalf("message raw JSON: %v", err)
	}
	blocks, _ := rawMsg[anthropicThinkingField].([]any)
	if len(blocks) != 2 {
		t.Fatalf("thinking blocks = %v", rawMsg[anthropicThinkingField])
	}
	b0, _ := blocks[0].(map[string]any)
	b1, _ := blocks[1].(map[string]any)
	if b0["type"] != "thinking" || b0["thinking"] != "先想" || b0["signature"] != "sig-1" {
		t.Errorf("thinking block = %v", b0)
	}
	if b1["type"] != "redacted_thinking" || b1["data"] != "blob" {
		t.Errorf("redacted thinking block = %v", b1)
	}
}

// Responses SSE：推理摘要与正文增量上报，completed 事件的完整 response 归一化
// 必须与非流式一致（含分片 function_call arguments 与 usage）。
func TestResponsesStreamEmitsDeltasAndCompletes(t *testing.T) {
	const sse = `event: response.output_item.added
data: {"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"weather","arguments":""}}

event: response.reasoning_summary_text.delta
data: {"type":"response.reasoning_summary_text.delta","output_index":0,"delta":"先想"}

event: response.output_text.delta
data: {"type":"response.output_text.delta","output_index":0,"delta":"答"}

event: response.output_text.delta
data: {"type":"response.output_text.delta","output_index":0,"delta":"案"}

event: response.function_call_arguments.delta
data: {"type":"response.function_call_arguments.delta","output_index":1,"delta":"{\"city\":"}

event: response.function_call_arguments.delta
data: {"type":"response.function_call_arguments.delta","output_index":1,"delta":"\"北京\"}"}

event: response.completed
data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"reasoning","summary":[{"type":"summary_text","text":"先想"}]},{"type":"message","content":[{"type":"output_text","text":"答案"}]},{"type":"function_call","id":"fc_1","call_id":"call_1","name":"weather","arguments":"{\"city\":\"北京\"}"}],"usage":{"input_tokens":10,"output_tokens":5,"input_tokens_details":{"cached_tokens":3}}}}

`
	var gotBody map[string]any
	srv := streamTestServer(t, "text/event-stream", sse, func(m map[string]any) { gotBody = m })
	cfg := config.ModelConfig{Name: "resp", ModelID: "gpt-x", BaseURL: srv.URL, APIKey: "k", APIKind: config.APIKindResponses}

	var textDeltas, reasoningDeltas []string
	resp, reasoning, err := callRawModelStreaming(context.Background(), cfg, "sys",
		[]openai.ChatCompletionMessageParamUnion{openai.UserMessage("hi")}, nil, 512,
		func(s string) { textDeltas = append(textDeltas, s) },
		func(s string) { reasoningDeltas = append(reasoningDeltas, s) })
	if err != nil {
		t.Fatalf("callRawModelStreaming: %v", err)
	}
	if stream, _ := gotBody["stream"].(bool); !stream {
		t.Errorf("request stream = %v, want true", gotBody["stream"])
	}
	if strings.Join(textDeltas, "") != "答案" {
		t.Errorf("text deltas = %v", textDeltas)
	}
	if strings.Join(reasoningDeltas, "") != "先想" || reasoning != "先想" {
		t.Errorf("reasoning deltas = %v reasoning = %q", reasoningDeltas, reasoning)
	}
	if len(resp.Choices) != 1 {
		t.Fatalf("choices = %+v", resp.Choices)
	}
	msg := resp.Choices[0].Message
	if msg.Content != "答案" || resp.Choices[0].FinishReason != "tool_calls" {
		t.Errorf("content/finish = %q / %q", msg.Content, resp.Choices[0].FinishReason)
	}
	if len(msg.ToolCalls) != 1 || msg.ToolCalls[0].ID != "call_1" || msg.ToolCalls[0].Function.Name != "weather" {
		t.Fatalf("tool calls = %+v", msg.ToolCalls)
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(msg.ToolCalls[0].Function.Arguments), &args); err != nil || args["city"] != "北京" {
		t.Errorf("tool arguments = %q err=%v", msg.ToolCalls[0].Function.Arguments, err)
	}
	if resp.Usage.PromptTokens != 10 || resp.Usage.CompletionTokens != 5 || resp.Usage.PromptTokensDetails.CachedTokens != 3 {
		t.Errorf("usage = %+v", resp.Usage)
	}
}

// 原生端点返回「不支持流式」时必须当次回退非流式并永久记住该模型不支持流式。
func TestNativeStreamFallbackOnUnsupported(t *testing.T) {
	for _, tc := range []struct {
		kind     string
		okResp   string
		wantPath string
	}{
		{config.APIKindAnthropic, rawContractAnthropicOKResp, "/messages"},
		{config.APIKindResponses, rawContractResponsesOKResp, "/responses"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			var mu sync.Mutex
			var bodies []map[string]any
			var paths []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				var m map[string]any
				_ = json.Unmarshal(raw, &m)
				mu.Lock()
				bodies = append(bodies, m)
				paths = append(paths, r.URL.Path)
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				if stream, _ := m["stream"].(bool); stream {
					w.WriteHeader(http.StatusNotImplemented)
					_, _ = io.WriteString(w, `{"error":"stream not supported"}`)
					return
				}
				_, _ = io.WriteString(w, tc.okResp)
			}))
			defer srv.Close()

			cfgMgr := config.LoadConfigFrom(filepath.Join(t.TempDir(), "config.json"))
			mc := config.ModelConfig{
				Name: "m-" + tc.kind, ModelID: "model-id", BaseURL: srv.URL, APIKey: "k",
				APIKind: tc.kind, Stream: rawContractBoolPtr(true), MaxTokens: rawContractIntPtr(512),
			}
			if err := cfgMgr.SetModels([]config.ModelConfig{mc}, mc.Name); err != nil {
				t.Fatal(err)
			}
			ag := NewAgent(Params{Cfg: cfgMgr})
			var events []AgentEvent
			ag.SetOnEvent(func(ev AgentEvent) { events = append(events, ev) })
			st := &turnState{model: mc.Name, modelConfig: mc, client: NewModelClient(mc)}
			cand := modelCandidate{cfg: mc, client: NewModelClient(mc)}

			resp, err := ag.callLLMWithCandidate(context.Background(), st, cand, "sys",
				[]openai.ChatCompletionMessageParamUnion{openai.UserMessage("hi")}, nil)
			if err != nil {
				t.Fatalf("callLLMWithCandidate: %v", err)
			}
			if resp.Choices[0].Message.Content != "ok" {
				t.Errorf("content = %q", resp.Choices[0].Message.Content)
			}
			mu.Lock()
			gotBodies := append([]map[string]any(nil), bodies...)
			gotPaths := append([]string(nil), paths...)
			mu.Unlock()
			if len(gotBodies) != 2 {
				t.Fatalf("requests = %d, want 2 (stream + non-stream fallback)", len(gotBodies))
			}
			if stream, _ := gotBodies[0]["stream"].(bool); !stream {
				t.Errorf("first request missing stream=true: %v", gotBodies[0])
			}
			if _, hasStream := gotBodies[1]["stream"]; hasStream {
				t.Errorf("fallback request must omit stream: %v", gotBodies[1])
			}
			if gotPaths[0] != tc.wantPath || gotPaths[1] != tc.wantPath {
				t.Errorf("paths = %v, want %s", gotPaths, tc.wantPath)
			}
			if !ag.llm.streamDisabledFor(mc.Name) {
				t.Error("streamUnsupported should permanently disable streaming for this model")
			}
			var committed string
			for _, ev := range events {
				if ev.Kind == EventTextCommit {
					committed = ev.Text
				}
			}
			if committed != "ok" {
				t.Errorf("commit event = %q, want ok", committed)
			}
		})
	}
}

// Anthropic 流内 error 事件映射为 HTTPError：429/5xx 类错误可被恢复阶梯重试。
func TestAnthropicStreamErrorEvent(t *testing.T) {
	const sse = "event: error\n" +
		`data: {"type":"error","error":{"type":"overloaded_error","message":"busy"}}` + "\n\n"
	srv := streamTestServer(t, "text/event-stream", sse, nil)
	cfg := config.ModelConfig{Name: "claude", ModelID: "claude-x", BaseURL: srv.URL, APIKey: "k", APIKind: config.APIKindAnthropic}
	_, _, err := callRawModelStreaming(context.Background(), cfg, "sys",
		[]openai.ChatCompletionMessageParamUnion{openai.UserMessage("hi")}, nil, 512, nil, nil)
	if err == nil {
		t.Fatal("expected stream error")
	}
	var httpErr *recovery.HTTPError
	if !errors.As(err, &httpErr) || httpErr.Code != 529 {
		t.Fatalf("err = %v, want HTTPError 529", err)
	}
	if !strings.Contains(err.Error(), "overloaded_error") || !strings.Contains(err.Error(), "busy") {
		t.Errorf("err = %v", err)
	}
	if !recovery.IsTransient(err) {
		t.Error("overloaded stream error should be transient")
	}
}

// 忽略 stream 标志、200 直接返回 JSON 的兼容端点也应按非流式响应正常解析。
func TestNativeStreamJSONFallback(t *testing.T) {
	srv := streamTestServer(t, "application/json", rawContractAnthropicOKResp, nil)
	cfg := config.ModelConfig{Name: "claude", ModelID: "claude-x", BaseURL: srv.URL, APIKey: "k", APIKind: config.APIKindAnthropic}
	resp, _, err := callRawModelStreaming(context.Background(), cfg, "", []openai.ChatCompletionMessageParamUnion{openai.UserMessage("hi")}, nil, 512, nil, nil)
	if err != nil {
		t.Fatalf("callRawModelStreaming: %v", err)
	}
	if resp.Choices[0].Message.Content != "ok" {
		t.Errorf("content = %q", resp.Choices[0].Message.Content)
	}
}
