package agent

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
)

// TestCommitStreamText 断言 commitStreamText 只在输出完整定稿时上报全文。
// nil、空 choices、finish_reason=length 的截断输出与空文本都不进入前端 final。
func TestCommitStreamText(t *testing.T) {
	ag := &Agent{}
	st := &turnState{}
	var events []AgentEvent
	ag.SetOnEvent(func(ev AgentEvent) { events = append(events, ev) })

	ag.commitStreamText(st, "s1", nil)
	ag.commitStreamText(st, "s1", &openai.ChatCompletion{})
	ag.commitStreamText(st, "s1", &openai.ChatCompletion{Choices: []openai.ChatCompletionChoice{{
		FinishReason: "length",
		Message:      openai.ChatCompletionMessage{Content: "被截断的半截文本"},
	}}})
	ag.commitStreamText(st, "s1", &openai.ChatCompletion{Choices: []openai.ChatCompletionChoice{{
		FinishReason: "stop",
		Message:      openai.ChatCompletionMessage{Content: ""},
	}}})
	if len(events) != 0 {
		t.Fatalf("不该为无效/截断/空输出定稿，收到 %d 个事件", len(events))
	}

	ag.commitStreamText(st, "s1", &openai.ChatCompletion{Choices: []openai.ChatCompletionChoice{{
		FinishReason: "stop",
		Message:      openai.ChatCompletionMessage{Content: "完整回复"},
	}}})
	if len(events) != 1 {
		t.Fatalf("应发出 1 个定稿事件，收到 %d", len(events))
	}
	if events[0].Kind != EventTextCommit || events[0].StreamID != "s1" || events[0].Text != "完整回复" {
		t.Errorf("定稿事件 = %+v", events[0])
	}
}

// TestStreamCompletionAccumulatesDeltasAndToolCalls 断言流式逐块上报文本增量，
// 并把分片到达的 tool_calls 参数拼回完整 JSON，返回与非流式等价的响应。
func TestStreamCompletionAccumulatesDeltasAndToolCalls(t *testing.T) {
	const sse = `data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"你好"},"finish_reason":null}]}

data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"pa"}}]},"finish_reason":null}]}

data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"th\":\"a\"}"}}]},"finish_reason":null}]}

data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}

data: [DONE]

`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, sse)
	}))
	defer srv.Close()

	client := openai.NewClient(
		option.WithBaseURL(srv.URL),
		option.WithAPIKey("test"),
		option.WithUnsafeAllowHTTP(),
	)
	ag := &Agent{}
	var events []AgentEvent
	ag.SetOnEvent(func(ev AgentEvent) { events = append(events, ev) })

	params := openai.ChatCompletionNewParams{
		Model:    openai.ChatModel("m"),
		Messages: []openai.ChatCompletionMessageParamUnion{openai.UserMessage("hi")},
	}
	resp, reasoning, err := ag.streamCompletion(context.Background(), client, params, nil, "s1")
	if err != nil {
		t.Fatalf("streamCompletion: %v", err)
	}
	if reasoning != "" {
		t.Errorf("无思考字段时 reasoning = %q, want 空", reasoning)
	}
	if len(events) != 1 || events[0].Kind != EventTextDelta || events[0].Text != "你好" || events[0].StreamID != "s1" {
		t.Fatalf("文本增量事件 = %+v", events)
	}
	if len(resp.Choices) != 1 {
		t.Fatalf("choices = %d, want 1", len(resp.Choices))
	}
	msg := resp.Choices[0].Message
	if len(msg.ToolCalls) != 1 {
		t.Fatalf("tool_calls = %d, want 1（分片必须被累积）", len(msg.ToolCalls))
	}
	if msg.ToolCalls[0].Function.Name != "read_file" {
		t.Errorf("工具名 = %q, want read_file", msg.ToolCalls[0].Function.Name)
	}
	if got := msg.ToolCalls[0].Function.Arguments; !strings.Contains(got, `"path":"a"`) {
		t.Errorf("分片参数未正确拼接 = %q", got)
	}
}
