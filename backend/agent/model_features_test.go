package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"desktop-agent/backend/config"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/session"
	"desktop-agent/backend/tools"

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
	health := ag.health.Snapshot(cfg.LLMInfo().Models)
	found := false
	for _, h := range health {
		if h.Name == "primary" {
			found = true
			// 401 属于非瞬态错误：应触发回退但不计入冷却/健康失败计数。
			if h.Failures != 0 || h.Unavailable || h.LastError != "" {
				t.Errorf("permanent error should not cool model health: %+v", h)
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
		fmt.Fprint(w, `{"content":[{"type":"thinking","thinking":"think","signature":"sig-1"},{"type":"text","text":"hello"},{"type":"tool_use","id":"tool_1","name":"bash","input":{"command":"ls"}}],"stop_reason":"tool_use","usage":{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":2,"cache_creation_input_tokens":3}}`)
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
	if resp.Usage.PromptTokens != 15 || resp.Usage.CompletionTokens != 5 || resp.Usage.PromptTokensDetails.CachedTokens != 5 {
		t.Errorf("usage = %+v", resp.Usage)
	}
	if extractReasoningMessage(resp.RawJSON()) != "think" {
		t.Errorf("reasoning not preserved: %q", extractReasoningMessage(resp.RawJSON()))
	}
}

func TestAnthropicThinkingSignatureReplay(t *testing.T) {
	cfg := config.ModelConfig{Name: "claude", ModelID: "claude-x", BaseURL: "http://example.invalid", APIKey: "secret", APIKind: config.APIKindAnthropic}
	resp, err := chatCompletionFromMap(map[string]any{
		"id": "anthropic", "object": "chat.completion", "created": 0,
		"model": cfg.RequestModel(),
		"choices": []any{map[string]any{
			"index": 0, "finish_reason": "stop",
			"message": map[string]any{
				"role": "assistant", "content": "answer",
				"reasoning_content": "think",
				anthropicThinkingField: []any{map[string]any{
					"type": "thinking", "thinking": "think", "signature": "sig-1",
				}},
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	msg := resp.Choices[0].Message
	assistant := assistantMessageParam(msg)
	// 模拟会话持久化往返：thinking blocks 必须随 session.jsonl 一并保存并恢复。
	store := session.NewStore(t.TempDir())
	sid := "s-thinking"
	if err := store.Save(sid, []openai.ChatCompletionMessageParamUnion{
		openai.UserMessage("hi"),
		assistant,
	}, nil); err != nil {
		t.Fatal(err)
	}
	persisted, _ := store.Load(sid)
	if len(persisted) != 2 {
		t.Fatalf("persisted = %+v", persisted)
	}
	converted, _ := convertAnthropicMessages(persisted)
	if len(converted) != 2 {
		t.Fatalf("converted = %+v", converted)
	}
	blocks, _ := converted[1].(map[string]any)["content"].([]any)
	if len(blocks) != 2 {
		t.Fatalf("blocks = %+v", blocks)
	}
	thinking, _ := blocks[0].(map[string]any)
	if thinking["type"] != "thinking" || thinking["thinking"] != "think" || thinking["signature"] != "sig-1" {
		t.Errorf("thinking block = %+v", thinking)
	}
	if text, _ := blocks[1].(map[string]any); text["type"] != "text" || text["text"] != "answer" {
		t.Errorf("text block = %+v", blocks[1])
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

func TestModelHTTPClientReusesTransportByProxy(t *testing.T) {
	cfg := config.ModelConfig{ProxyURL: "http://127.0.0.1:18080", TimeoutSeconds: 5}
	c1 := NewModelHTTPClient(cfg)
	c2 := NewModelHTTPClient(config.ModelConfig{ProxyURL: cfg.ProxyURL, TimeoutSeconds: 10})
	if c1.Transport == nil || c1.Transport != c2.Transport {
		t.Fatal("相同代理应复用底层 Transport")
	}
	if c1.Timeout != 5*time.Second || c2.Timeout != 10*time.Second {
		t.Errorf("Timeout = %v / %v", c1.Timeout, c2.Timeout)
	}
	def := NewModelHTTPClient(config.ModelConfig{})
	if def.Timeout != config.DefaultModelTimeoutSeconds*time.Second {
		t.Errorf("未配置超时应使用默认值 %d 秒，got %v", config.DefaultModelTimeoutSeconds, def.Timeout)
	}
	c3 := NewModelHTTPClient(config.ModelConfig{ProxyURL: "http://127.0.0.1:18081"})
	if c3.Transport == c1.Transport {
		t.Error("不同代理不应共享 Transport")
	}
	client1 := NewModelClient(config.ModelConfig{BaseURL: "https://example.com/v1", APIKey: "k", ProxyURL: cfg.ProxyURL})
	client2 := NewModelClient(config.ModelConfig{BaseURL: "https://example.com/v1", APIKey: "k", ProxyURL: cfg.ProxyURL})
	if len(client1.Options) == 0 || len(client2.Options) == 0 || &client1.Options[0] != &client2.Options[0] {
		t.Error("相同连接配置应复用缓存的 OpenAI 客户端")
	}
	client3 := NewModelClient(config.ModelConfig{BaseURL: "https://example.com/v1", APIKey: "other", ProxyURL: cfg.ProxyURL})
	if len(client3.Options) > 0 && len(client1.Options) > 0 && &client3.Options[0] == &client1.Options[0] {
		t.Error("不同 API Key 不应复用客户端")
	}
}

func TestModelLimiterDynamicLimitKeepsActiveCount(t *testing.T) {
	l := newModelLimiter()
	r1, err := l.acquire(context.Background(), "m", 2)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := l.acquire(context.Background(), "m", 2)
	if err != nil {
		t.Fatal(err)
	}
	// 调低上限到 1 时，已有 2 个在途请求必须等它们都结束，不能重建信号量放行新请求。
	acquired := make(chan func(), 1)
	go func() {
		r, err := l.acquire(context.Background(), "m", 1)
		if err == nil {
			acquired <- r
		}
	}()
	select {
	case <-acquired:
		t.Fatal("降低 limit 后在途请求未释放就放行了新请求")
	case <-time.After(30 * time.Millisecond):
	}
	r1()
	select {
	case <-acquired:
		t.Fatal("active=1 时 limit=1 仍应等待")
	case <-time.After(30 * time.Millisecond):
	}
	r2()
	select {
	case r := <-acquired:
		r()
	case <-time.After(time.Second):
		t.Fatal("释放后在途请求归零应放行等待者")
	}
	// limit<=0 表示不限并发，且释放为空操作。
	unlimited, err := l.acquire(context.Background(), "m", 0)
	if err != nil {
		t.Fatal(err)
	}
	unlimited()
}

func TestModelSelectorRetriesStreamingAfterEndpointChange(t *testing.T) {
	ag, cfg, _ := buildRunTestAgentWith(t, "http://127.0.0.1:1")
	name := cfg.LLMInfo().Active.Name
	ag.llm.disableStreamingFor(name)
	if !ag.llm.streamDisabledFor(name) {
		t.Fatal("streaming disable not recorded")
	}
	// 同样的配置同步（例如切换会话/保存路由）不应清掉判定。
	ag.ApplyConfig()
	if !ag.llm.streamDisabledFor(name) {
		t.Fatal("unchanged config should keep stream fallback")
	}
	// 修正端点地址后应重新尝试流式。
	m := cfg.LLMInfo().Active
	m.BaseURL = "http://127.0.0.1:2"
	if err := cfg.SetModels([]config.ModelConfig{m}, m.Name); err != nil {
		t.Fatal(err)
	}
	ag.ApplyConfig()
	if ag.llm.streamDisabledFor(name) {
		t.Fatal("changed endpoint should retry streaming")
	}
}

// 非激活模型（回退/子代理/会话覆盖）端点配置变化后同样重置流式降级，未变更模型保留判定。
func TestModelSelectorResetsStreamFlagForNonActiveModel(t *testing.T) {
	ag, cfg, _ := buildRunTestAgentWith(t, "http://127.0.0.1:1")
	info := cfg.LLMInfo()
	primary := info.Active
	backup := primary
	backup.Name = "backup"
	backup.BaseURL = "http://127.0.0.1:2"
	if err := cfg.SetModels([]config.ModelConfig{primary, backup}, primary.Name); err != nil {
		t.Fatal(err)
	}
	ag.ApplyConfig()
	ag.llm.disableStreamingFor(primary.Name)
	ag.llm.disableStreamingFor("backup")

	backup.BaseURL = "http://127.0.0.1:3"
	if err := cfg.SetModels([]config.ModelConfig{primary, backup}, primary.Name); err != nil {
		t.Fatal(err)
	}
	ag.ApplyConfig()
	if ag.llm.streamDisabledFor("backup") {
		t.Error("非激活模型端点配置变化应重置流式降级判定")
	}
	if !ag.llm.streamDisabledFor(primary.Name) {
		t.Error("未变更的激活模型应保留流式降级判定")
	}
}

func TestCompactTargetRawProtocolUsesNativeAdapter(t *testing.T) {
	var path, system string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		var body struct {
			System string `json:"system"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		system = body.System
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"content":[{"type":"text","text":"summary"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
	}))
	defer srv.Close()
	cfg := config.ModelConfig{
		Name: "claude", BaseURL: srv.URL, APIKey: "secret",
		APIKind: config.APIKindAnthropic,
	}
	st := &turnState{model: cfg.Name, modelConfig: cfg, client: NewModelClient(cfg)}
	ag := &Agent{}
	call, model, opts := ag.compactTarget(st)
	resp, err := call(context.Background(), model,
		[]openai.ChatCompletionMessageParamUnion{openai.UserMessage("summarize")}, 2000, opts...)
	if err != nil {
		t.Fatalf("compact caller: %v", err)
	}
	if path != "/messages" {
		t.Fatalf("raw model compact hit %q, want /messages", path)
	}
	if len(resp.Choices) == 0 || resp.Choices[0].Message.Content != "summary" {
		t.Fatalf("resp = %+v", resp)
	}
	if system != "" {
		t.Fatalf("compact should not inject unrelated system prompt: %q", system)
	}
}

func TestSubagentRawProtocolSystemPromptNotDuplicated(t *testing.T) {
	var mu sync.Mutex
	var systems []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			System string `json:"system"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		systems = append(systems, body.System)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"content":[{"type":"text","text":"done"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
	}))
	defer srv.Close()
	cfg := config.LoadConfigFrom(filepath.Join(t.TempDir(), "config.json"))
	if err := cfg.SetModels([]config.ModelConfig{{
		Name: "claude", BaseURL: srv.URL, APIKey: "secret", APIKind: config.APIKindAnthropic,
	}}, "claude"); err != nil {
		t.Fatal(err)
	}
	ag := NewAgent(Params{Cfg: cfg, Hooks: hooks.NewHookSystem(), Tools: tools.NewToolRegistry()})
	ag.bindSession("s-test", nil, nil)
	out := ag.spawnSubagent(context.Background(), "hello")
	if out != "done" {
		t.Fatalf("subagent result = %q", out)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(systems) != 1 || strings.Count(systems[0], "You are a") != 1 {
		t.Fatalf("system prompt duplicated or missing: %q", systems)
	}
}

// 默认子代理配置在运行时生效：自定义提示拼在内置身份说明之前，工具白名单与轮次上限生效，
// 模型为空时回退路由 SubagentModel，未配置时使用默认工具集与默认提示。
func TestDefaultSubagentConfigRuntime(t *testing.T) {
	cfg := config.LoadConfigFrom(t.TempDir() + "/config.json")
	if err := cfg.SetModelsAndRouting([]config.ModelConfig{
		{Name: "active", BaseURL: "https://x/v1", APIKey: "k"},
		{Name: "sub", BaseURL: "https://x/v1", APIKey: "k"},
	}, "active", "", "", nil); err != nil {
		t.Fatal(err)
	}
	ag := NewAgent(Params{Cfg: cfg})
	base := ag.defaultSubagentDef()
	if base == nil || len(base.Tools) != len(config.DefaultSubagentTools()) {
		t.Fatalf("未配置时默认子代理应使用默认工具集: %+v", base)
	}
	for i, want := range config.DefaultSubagentTools() {
		if base.Tools[i] != want {
			t.Fatalf("默认工具集不符: %+v", base.Tools)
		}
	}
	if err := cfg.SaveDefaultSubagent(config.SubagentDef{
		Name:        config.DefaultSubagentName,
		Description: "团队默认",
		Prompt:      "你是团队默认子代理。",
		Tools:       []string{"read_file"},
		MaxTurns:    7,
	}); err != nil {
		t.Fatal(err)
	}
	ag.RefreshContext()
	def := ag.defaultSubagentDef()
	if def == nil || def.Type != config.DefaultSubagentName || def.Prompt != "你是团队默认子代理。" ||
		def.MaxTurns != 7 || len(def.Tools) != 1 || def.Tools[0] != "read_file" {
		t.Fatalf("defaultSubagentDef = %+v", def)
	}
	if got := effectiveSubagentMaxTurns(def); got != 7 {
		t.Errorf("默认子代理轮次上限 = %d, want 7", got)
	}
	ag0 := NewAgent(Params{Cfg: config.LoadConfigFrom(t.TempDir() + "/config0.json")})
	if p0 := ag0.subagentSystemPrompt(); !strings.Contains(p0, config.DefaultSubagentPrompt) {
		t.Errorf("未配置默认提示时应使用内置通用提示:\n%s", p0)
	}
	prompt := ag.subagentSystemPrompt()
	if !strings.HasPrefix(prompt, "你是团队默认子代理。") || strings.Contains(prompt, "You are a capable AI assistant") {
		t.Errorf("默认提示应作为基础提示本身（不再拼接另一段固定身份说明）:\n%s", prompt)
	}
	_, name, _, err := ag.resolveSubagentLLM(nil)
	if err != nil || name != "active" {
		t.Errorf("未配置默认模型应回退默认模型: name=%q err=%v", name, err)
	}
	// 会话级模型覆盖不影响未指定模型的子代理（默认与自定义均跟随设置默认模型）。
	if err := cfg.SetSessionModel("s-test", "sub"); err != nil {
		t.Fatalf("SetSessionModel: %v", err)
	}
	ag.bindSession("s-test", nil, nil)
	if _, name, _, err := ag.resolveSubagentLLM(nil); err != nil || name != "active" {
		t.Errorf("默认子代理应跟随设置默认模型而非会话覆盖: name=%q err=%v", name, err)
	}
	if _, name, _, err := ag.resolveSubagentLLM(&SubagentDef{Type: "reviewer"}); err != nil || name != "active" {
		t.Errorf("自定义子代理未指定模型应跟随设置默认模型: name=%q err=%v", name, err)
	}
	if err := cfg.SaveDefaultSubagent(config.SubagentDef{
		Name:     config.DefaultSubagentName,
		Prompt:   "你是团队默认子代理。",
		Tools:    []string{"read_file"},
		MaxTurns: 7,
		Model:    "sub",
	}); err != nil {
		t.Fatal(err)
	}
	ag.RefreshContext()
	_, name, _, err = ag.resolveSubagentLLM(&SubagentDef{Type: config.DefaultSubagentName})
	if err != nil || name != "sub" {
		t.Errorf("默认子代理模型应使用路由 SubagentModel: name=%q err=%v", name, err)
	}
}
