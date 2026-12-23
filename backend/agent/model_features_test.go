package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"desktop-agent/backend/config"
	"desktop-agent/backend/session"

	"github.com/openai/openai-go/v3"
)

func TestModelIDUsedInRequest(t *testing.T) {
	var gotModel string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotModel = body.Model
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatCompletionJSON("ok"))
	}))
	defer srv.Close()
	ag, cfg, _ := buildRunTestAgentWith(t, srv.URL)
	if err := cfg.SetModels([]config.ModelConfig{{
		Name: "display-name", ModelID: "api-model-id", BaseURL: srv.URL, APIKey: "k",
	}}, "display-name"); err != nil {
		t.Fatal(err)
	}
	ag.ApplyConfig()
	ag.llm.disableStreamingFor("display-name")
	ag.bindSession(session.NewSessionID(), nil, nil)
	ag.Run(context.Background(), "hi")
	if gotModel != "api-model-id" {
		t.Errorf("request model = %q, want api-model-id", gotModel)
	}
}

func TestModelFallbackOnFailure(t *testing.T) {
	var primaryHits, backupHits atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryHits.Add(1)
		http.Error(w, `{"error":"bad key"}`, http.StatusUnauthorized)
	}))
	defer primary.Close()
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backupHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatCompletionJSON("from-backup"))
	}))
	defer backup.Close()
	ag, cfg, _ := buildRunTestAgentWith(t, primary.URL)
	if err := cfg.SetModels([]config.ModelConfig{
		{Name: "primary", BaseURL: primary.URL, APIKey: "bad"},
		{Name: "backup", BaseURL: backup.URL, APIKey: "good"},
	}, "primary"); err != nil {
		t.Fatal(err)
	}
	if err := cfg.SetModelRouting("", "", []string{"backup"}); err != nil {
		t.Fatal(err)
	}
	ag.ApplyConfig()
	ag.llm.disableStreamingFor("primary")
	ag.llm.disableStreamingFor("backup")
	ag.bindSession(session.NewSessionID(), nil, nil)
	ag.Run(context.Background(), "hi")
	turns := ag.HistoryTurns()
	if len(turns) != 1 || turns[0].Result != "done" || turns[0].Final != "from-backup" {
		t.Fatalf("fallback turn = %+v", turns)
	}
	if primaryHits.Load() == 0 || backupHits.Load() == 0 {
		t.Errorf("hits primary=%d backup=%d", primaryHits.Load(), backupHits.Load())
	}
	health := cfg.ModelHealth()
	found := false
	for _, h := range health {
		if h.Name == "primary" {
			found = true
			if h.Failures == 0 || h.LastError == "" {
				t.Errorf("primary health not recorded: %+v", h)
			}
		}
	}
	if !found {
		t.Error("primary missing from health")
	}
}

func TestRawAnthropicAdapter(t *testing.T) {
	var path, apiKey, version, model string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		apiKey = r.Header.Get("x-api-key")
		version = r.Header.Get("anthropic-version")
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		model = body.Model
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"content":[{"type":"thinking","thinking":"think"},{"type":"text","text":"hello"},{"type":"tool_use","id":"tool_1","name":"bash","input":{"command":"ls"}}],"stop_reason":"tool_use","usage":{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":2}}`)
	}))
	defer srv.Close()
	cfg := config.ModelConfig{Name: "claude", ModelID: "claude-x", BaseURL: srv.URL, APIKey: "secret", APIKind: config.APIKindAnthropic}
	resp, err := callRawModel(context.Background(), cfg, "sys",
		[]openai.ChatCompletionMessageParamUnion{openai.UserMessage("hi")}, nil, 100)
	if err != nil {
		t.Fatal(err)
	}
	if path != "/messages" || apiKey != "secret" || version == "" || model != "claude-x" {
		t.Errorf("request path=%q key=%q version=%q model=%q", path, apiKey, version, model)
	}
	if len(resp.Choices) != 1 || resp.Choices[0].Message.Content != "hello" || resp.Choices[0].FinishReason != "tool_calls" {
		t.Errorf("resp = %+v", resp.Choices)
	}
	if len(resp.Choices[0].Message.ToolCalls) != 1 || resp.Choices[0].Message.ToolCalls[0].Function.Name != "bash" {
		t.Errorf("tool calls = %+v", resp.Choices[0].Message.ToolCalls)
	}
	if resp.Usage.PromptTokens != 10 || resp.Usage.CompletionTokens != 5 || resp.Usage.PromptTokensDetails.CachedTokens != 2 {
		t.Errorf("usage = %+v", resp.Usage)
	}
	if extractReasoningMessage(resp.RawJSON()) != "think" {
		t.Errorf("reasoning not preserved: %q", extractReasoningMessage(resp.RawJSON()))
	}
}

func TestRawResponsesAdapter(t *testing.T) {
	var path, auth, model string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		auth = r.Header.Get("Authorization")
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		model = body.Model
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"answer"}]},{"type":"function_call","call_id":"call_1","name":"read_file","arguments":"{}"}],"usage":{"input_tokens":8,"output_tokens":4,"input_tokens_details":{"cached_tokens":1}}}`)
	}))
	defer srv.Close()
	cfg := config.ModelConfig{Name: "resp", ModelID: "gpt-x", BaseURL: srv.URL, APIKey: "tok", APIKind: config.APIKindResponses}
	resp, err := callRawModel(context.Background(), cfg, "sys",
		[]openai.ChatCompletionMessageParamUnion{openai.UserMessage("hi")}, nil, 50)
	if err != nil {
		t.Fatal(err)
	}
	if path != "/responses" || auth != "Bearer tok" || model != "gpt-x" {
		t.Errorf("request path=%q auth=%q model=%q", path, auth, model)
	}
	if resp.Choices[0].Message.Content != "answer" || len(resp.Choices[0].Message.ToolCalls) != 1 {
		t.Errorf("resp = %+v", resp.Choices)
	}
	if resp.Usage.PromptTokens != 8 || resp.Usage.CompletionTokens != 4 || resp.Usage.PromptTokensDetails.CachedTokens != 1 {
		t.Errorf("usage = %+v", resp.Usage)
	}
}

func TestModelLimiterBlocksUntilRelease(t *testing.T) {
	l := newModelLimiter()
	release, err := l.acquire(context.Background(), "m", 1)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	acquired := false
	go func() {
		defer wg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		r, err := l.acquire(ctx, "m", 1)
		if err == nil {
			acquired = true
			r()
		}
	}()
	wg.Wait()
	if acquired {
		t.Error("second acquire should block while limit reached")
	}
	release()
	r, err := l.acquire(context.Background(), "m", 1)
	if err != nil {
		t.Fatal(err)
	}
	r()
}

func TestSupportsToolsFalseOmitsToolsAndPrompt(t *testing.T) {
	ag, cfg, _ := buildRunTestAgentWith(t, "http://127.0.0.1:1")
	f := false
	if err := cfg.SetModels([]config.ModelConfig{{
		Name: "no-tools", BaseURL: "http://127.0.0.1:1", APIKey: "k", SupportsTools: &f,
	}}, "no-tools"); err != nil {
		t.Fatal(err)
	}
	ag.ApplyConfig()
	ag.RefreshContext()
	if defs, _ := ag.assembleToolPool(); len(defs) != 0 {
		t.Errorf("tool defs should be empty, got %d", len(defs))
	}
	if strings.Contains(ag.systemPrompt(), "Available tools:") {
		t.Errorf("system prompt should not list tools:\n%s", ag.systemPrompt())
	}
}

func TestSubagentInheritsActiveModelConfig(t *testing.T) {
	temp := 0.3
	maxTok := 1234
	cfg := config.LoadConfigFrom(t.TempDir() + "/config.json")
	if err := cfg.SetModels([]config.ModelConfig{{
		Name: "active", BaseURL: "https://x/v1", APIKey: "k",
		Temperature: &temp, MaxTokens: &maxTok,
	}}, "active"); err != nil {
		t.Fatal(err)
	}
	ag := NewAgent(Params{Cfg: cfg})
	_, name, modelCfg, err := ag.resolveSubagentLLM(&SubagentDef{})
	if err != nil || name != "active" || modelCfg == nil {
		t.Fatalf("resolve = %q %+v %v", name, modelCfg, err)
	}
	if modelCfg.Temperature == nil || *modelCfg.Temperature != temp || modelCfg.MaxTokens == nil || *modelCfg.MaxTokens != maxTok {
		t.Errorf("subagent did not inherit active config: %+v", modelCfg)
	}
}
