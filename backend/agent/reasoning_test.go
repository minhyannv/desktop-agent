package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"

	"desktop-agent/backend/config"
	"desktop-agent/backend/session"
)

func TestExtractReasoningHelpers(t *testing.T) {
	deltaCases := []struct {
		name string
		raw  string
		want string
	}{
		{"reasoning_content", `{"choices":[{"delta":{"reasoning_content":"先分析"}}]}`, "先分析"},
		{"reasoning", `{"choices":[{"delta":{"reasoning":"推理"}}]}`, "推理"},
		{"thinking", `{"choices":[{"delta":{"thinking":"思考"}}]}`, "思考"},
		{"object reasoning", `{"choices":[{"delta":{"reasoning":{"content":"对象思考"}}}]}`, "对象思考"},
		{"同时出现优先 reasoning_content", `{"choices":[{"delta":{"reasoning_content":"A","reasoning":"B"}}]}`, "A"},
		{"无思考字段", `{"choices":[{"delta":{"content":"正文"}}]}`, ""},
		{"非法 JSON", `{broken`, ""},
	}
	for _, tc := range deltaCases {
		if got := extractReasoningDelta(tc.raw); got != tc.want {
			t.Errorf("%s: extractReasoningDelta = %q, want %q", tc.name, got, tc.want)
		}
	}
	msg := `{"choices":[{"message":{"role":"assistant","content":"答案","reasoning_content":"完整思考"}}]}`
	if got := extractReasoningMessage(msg); got != "完整思考" {
		t.Errorf("extractReasoningMessage = %q", got)
	}
}

func TestStreamCompletionEmitsReasoningDeltas(t *testing.T) {
	const sse = `data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"先想"},"finish_reason":null}]}

data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"reasoning_content":"再想"},"finish_reason":null}]}

data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"content":"答案"},"finish_reason":"stop"}]}

data: [DONE]

`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, sse)
	}))
	defer srv.Close()
	client := openai.NewClient(
		option.WithBaseURL(srv.URL), option.WithAPIKey("test"), option.WithUnsafeAllowHTTP(),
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
	if reasoning != "先想再想" {
		t.Errorf("reasoning = %q, want 先想再想", reasoning)
	}
	if len(resp.Choices) != 1 || resp.Choices[0].Message.Content != "答案" {
		t.Errorf("正文响应不符: %+v", resp.Choices)
	}
	var reasoningEvents, textEvents []string
	for _, ev := range events {
		switch ev.Kind {
		case EventReasoningDelta:
			if ev.StreamID != "s1" {
				t.Errorf("reasoning 事件 StreamID = %q", ev.StreamID)
			}
			reasoningEvents = append(reasoningEvents, ev.Text)
		case EventTextDelta:
			textEvents = append(textEvents, ev.Text)
		}
	}
	if strings.Join(reasoningEvents, "|") != "先想|再想" {
		t.Errorf("reasoning 增量事件 = %v", reasoningEvents)
	}
	if strings.Join(textEvents, "") != "答案" {
		t.Errorf("文本增量事件 = %v", textEvents)
	}
}

// TestRunPersistsReasoningAndEmitsCommit 断言非流式响应的思考字段会定稿上报并随回合摘要落盘。
func TestRunPersistsReasoningAndEmitsCommit(t *testing.T) {
	const body = `{"id":"c1","object":"chat.completion","created":1,"model":"m",` +
		`"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant",` +
		`"content":"最终答案","reasoning_content":"先分析问题"}}],"usage":{}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, body)
	}))
	defer srv.Close()

	ag := buildRunTestAgent(t, srv.URL)
	ag.bindSession(session.NewSessionID(), nil, nil)
	var events []AgentEvent
	ag.SetOnEvent(func(ev AgentEvent) { events = append(events, ev) })
	ag.Run(context.Background(), "问题")

	var commitText string
	for _, ev := range events {
		if ev.Kind == EventReasoningCommit {
			commitText = ev.Text
		}
	}
	if commitText != "先分析问题" {
		t.Errorf("ReasoningCommit = %q, want 先分析问题", commitText)
	}
	turns := ag.HistoryTurns()
	if len(turns) != 1 || len(turns[0].Items) != 2 || turns[0].Items[0].Kind != session.TurnItemKindUser ||
		turns[0].Items[1].Kind != session.TurnItemKindThinking || turns[0].Items[1].Text != "先分析问题" ||
		turns[0].Final != "最终答案" {
		t.Errorf("回合摘要未按时间线保存思考/正文: %+v", turns)
	}
}

// TestRunPersistsThinkingBeforeEachToolRound 断言多轮工具调用时，每轮思考按发生顺序
// 排在对应工具之前，而不是统一堆在最终回复区（避免工具调用展示在思考前面）。
func TestRunPersistsThinkingBeforeEachToolRound(t *testing.T) {
	call := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call++
		w.Header().Set("Content-Type", "application/json")
		if call == 1 {
			fmt.Fprint(w, `{"id":"c1","object":"chat.completion","created":1,"model":"m",`+
				`"choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant",`+
				`"reasoning_content":"先想第一步","tool_calls":[{"id":"tc1","type":"function",`+
				`"function":{"name":"noop","arguments":"{}"}}]}}],"usage":{}}`)
			return
		}
		fmt.Fprint(w, `{"id":"c2","object":"chat.completion","created":1,"model":"m",`+
			`"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant",`+
			`"reasoning_content":"看到结果再想","content":"完成"}}],"usage":{}}`)
	}))
	defer srv.Close()

	ag := buildRunTestAgent(t, srv.URL)
	ag.bindSession(session.NewSessionID(), nil, nil)
	ag.Run(context.Background(), "查一下")

	turns := ag.HistoryTurns()
	if len(turns) != 1 {
		t.Fatalf("回合数 = %d", len(turns))
	}
	items := turns[0].Items
	if len(items) != 4 {
		t.Fatalf("时间线长度 = %d, items=%+v", len(items), items)
	}
	if items[0].Kind != session.TurnItemKindUser ||
		items[1].Kind != session.TurnItemKindThinking || items[1].Text != "先想第一步" ||
		items[2].Kind != session.TurnItemKindTool ||
		items[3].Kind != session.TurnItemKindThinking || items[3].Text != "看到结果再想" {
		t.Errorf("思考应按轮次排在对应工具前后: %+v", items)
	}
	if turns[0].Final != "完成" {
		t.Errorf("最终回复 = %q", turns[0].Final)
	}
}

func captureRequestBody(t *testing.T, srv **httptest.Server, got *map[string]any) {
	t.Helper()
	*srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(data, &m)
		*got = m
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatCompletionJSON("完成"))
	}))
}

// TestModelParamsIncludedInRequest 断言温度/top_p/max_tokens/惩罚/seed/思考强度写入请求体。
func TestModelParamsIncludedInRequest(t *testing.T) {
	var srv *httptest.Server
	var reqBody map[string]any
	captureRequestBody(t, &srv, &reqBody)
	defer srv.Close()

	ag, cfg, _ := buildRunTestAgentWith(t, srv.URL)
	modelCfg := cfg.LLMInfo().Models[0]
	temp, topP, freq, pres := 0.7, 0.9, 0.1, 0.2
	maxTokens := 2048
	seed := int64(42)
	modelCfg.Temperature, modelCfg.TopP, modelCfg.MaxTokens = &temp, &topP, &maxTokens
	modelCfg.FrequencyPenalty, modelCfg.PresencePenalty, modelCfg.Seed = &freq, &pres, &seed
	modelCfg.ReasoningEffort = "high"
	if err := cfg.SetModels([]config.ModelConfig{modelCfg}, modelCfg.Name); err != nil {
		t.Fatal(err)
	}
	ag.bindSession(session.NewSessionID(), nil, nil)
	ag.Run(context.Background(), "问题")

	if reqBody["temperature"] != 0.7 || reqBody["top_p"] != 0.9 ||
		reqBody["frequency_penalty"] != 0.1 || reqBody["presence_penalty"] != 0.2 ||
		reqBody["seed"] != float64(42) || reqBody["max_tokens"] != float64(2048) {
		t.Errorf("采样参数未写入请求: %+v", reqBody)
	}
	if reqBody["reasoning_effort"] != "high" {
		t.Errorf("reasoning_effort = %v, want high", reqBody["reasoning_effort"])
	}
	ctk, _ := reqBody["chat_template_kwargs"].(map[string]any)
	if ctk == nil || ctk["enable_thinking"] != true {
		t.Errorf("chat_template_kwargs = %+v, want enable_thinking=true", reqBody["chat_template_kwargs"])
	}
}

// TestModelParamsOmittedByDefaultAndReasoningNone 断言留空参数不发送，思考选择 none 时关闭。
func TestModelParamsOmittedByDefaultAndReasoningNone(t *testing.T) {
	var mu sync.Mutex
	bodies := map[string]map[string]any{}
	newServer := func(key string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			data, _ := io.ReadAll(r.Body)
			var m map[string]any
			_ = json.Unmarshal(data, &m)
			mu.Lock()
			bodies[key] = m
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, chatCompletionJSON("完成"))
		}))
	}
	srvDefault := newServer("default")
	defer srvDefault.Close()
	agDefault := buildRunTestAgent(t, srvDefault.URL)
	agDefault.bindSession(session.NewSessionID(), nil, nil)
	agDefault.Run(context.Background(), "问题")

	srvNone := newServer("none")
	defer srvNone.Close()
	agNone, cfgNone, _ := buildRunTestAgentWith(t, srvNone.URL)
	modelCfg := cfgNone.LLMInfo().Models[0]
	modelCfg.ReasoningEffort = "none"
	if err := cfgNone.SetModels([]config.ModelConfig{modelCfg}, modelCfg.Name); err != nil {
		t.Fatal(err)
	}
	agNone.bindSession(session.NewSessionID(), nil, nil)
	agNone.Run(context.Background(), "问题")

	mu.Lock()
	defer mu.Unlock()
	for _, key := range []string{"temperature", "top_p", "frequency_penalty", "presence_penalty", "seed", "reasoning_effort", "chat_template_kwargs"} {
		if _, ok := bodies["default"][key]; ok {
			t.Errorf("默认留空不应发送 %q: %+v", key, bodies["default"])
		}
	}
	if bodies["none"]["reasoning_effort"] != "none" {
		t.Errorf("none 应发送 reasoning_effort=none: %+v", bodies["none"])
	}
	ctk, _ := bodies["none"]["chat_template_kwargs"].(map[string]any)
	if ctk == nil || ctk["enable_thinking"] != false {
		t.Errorf("none 应发送 enable_thinking=false: %+v", bodies["none"]["chat_template_kwargs"])
	}
}
