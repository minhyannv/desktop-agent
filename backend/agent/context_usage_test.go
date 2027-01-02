package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"desktop-agent/backend/compact"
	"desktop-agent/backend/config"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

func testOverheadToolDef(name string) openai.ChatCompletionToolUnionParam {
	return openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
		Name:        name,
		Description: openai.String("demo tool"),
		Parameters:  shared.FunctionParameters(map[string]any{"type": "object"}),
	})
}

// TestContextOverheadBytesCountsSystemAndTools 断言固定开销包含 system prompt 与
// 工具定义的 JSON 字节数，工具定义为空时不重复计入。
func TestContextOverheadBytesCountsSystemAndTools(t *testing.T) {
	sysOnly := contextOverheadBytes("system prompt", nil)
	if sysOnly <= len("system prompt") {
		t.Fatalf("system 开销=%d，应大于纯文本长度", sysOnly)
	}
	defs := []openai.ChatCompletionToolUnionParam{testOverheadToolDef("demo")}
	withTools := contextOverheadBytes("system prompt", defs)
	if withTools <= sysOnly {
		t.Fatalf("带工具开销=%d，应大于仅有 system 的 %d", withTools, sysOnly)
	}
	if got := contextOverheadBytes("system prompt", []openai.ChatCompletionToolUnionParam{}); got != sysOnly {
		t.Errorf("空工具切片开销=%d, want %d", got, sysOnly)
	}
}

// TestContextUsageIncludesFixedOverhead 断言 ContextUsage 把固定开销计入 Tokens，
// Percent 统一按上下文窗口计算；接近窗口 80% 时 NearLimit 为 true。
func TestContextUsageIncludesFixedOverhead(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatCompletionJSON("ok"))
	}))
	defer srv.Close()

	ag, cfg, _ := buildRunTestAgentWith(t, srv.URL)
	if err := cfg.SetModels([]config.ModelConfig{
		{Name: "test", BaseURL: srv.URL, APIKey: "test", ContextWindow: 32768},
	}, "test"); err != nil {
		t.Fatal(err)
	}
	ag.ApplyConfig()

	defs := []openai.ChatCompletionToolUnionParam{testOverheadToolDef("demo")}
	system := strings.Repeat("s", 4000)
	ag.setFixedContextOverhead(system, defs)
	ag.msgsAppend(openai.UserMessage("hello"))

	fixed := contextOverheadBytes(system, defs)
	used := compact.EstimateSize(ag.msgsSnapshot()) + fixed
	got := ag.ContextUsage()
	if want := (used + 3) / 4; got.Tokens != want {
		t.Errorf("Tokens=%d, want %d（历史 %d 字节 + 固定 %d 字节）", got.Tokens, want,
			compact.EstimateSize(ag.msgsSnapshot()), fixed)
	}
	if want := got.Tokens * 100 / 32768; got.Percent != want {
		t.Errorf("Percent=%d, want %d（按上下文窗口 32768 计算）", got.Percent, want)
	}
	if got.ContextWindow != 32768 {
		t.Errorf("ContextWindow=%d, want 32768", got.ContextWindow)
	}
	if got.NearLimit {
		t.Errorf("当前占比 %d%% 不应 NearLimit", got.Percent)
	}

	// 固定开销本身超过窗口 80%：Percent 应反映真实占用并进入 NearLimit。
	ag.fixedContextBytes.Store(int64(32768*4*80/100 + 4))
	got = ag.ContextUsage()
	if got.Percent < 80 || !got.NearLimit {
		t.Errorf("固定开销超窗口 80%% 后 Percent=%d NearLimit=%v, want >=80 且 true", got.Percent, got.NearLimit)
	}
}

// TestContextUsageDefaultLimitWithoutWindow 断言未声明 contextWindow 时按默认窗口 65536 计算，
// 且固定开销同样计入。
func TestContextUsageDefaultLimitWithoutWindow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatCompletionJSON("ok"))
	}))
	defer srv.Close()

	ag := buildRunTestAgent(t, srv.URL)
	defaultLimit := int(int64(config.DefaultModelContextWindow) * 4 * contextWindowCompactPercent / 100)
	if got := ag.contextLimitBytes(); got != defaultLimit {
		t.Fatalf("未配置 contextWindow 的阈值=%d, want %d", got, defaultLimit)
	}
	ag.setFixedContextOverhead("system", nil)
	ag.msgsAppend(openai.UserMessage("hello"))
	fixed := contextOverheadBytes("system", nil)
	used := compact.EstimateSize(ag.msgsSnapshot()) + fixed
	got := ag.ContextUsage()
	if want := (used + 3) / 4; got.Tokens != want {
		t.Errorf("Tokens=%d, want %d", got.Tokens, want)
	}
	if want := got.Tokens * 100 / config.DefaultModelContextWindow; got.Percent != want {
		t.Errorf("Percent=%d, want %d", got.Percent, want)
	}
	if got.ContextWindow != config.DefaultModelContextWindow {
		t.Errorf("ContextWindow=%d, want %d", got.ContextWindow, config.DefaultModelContextWindow)
	}
}

// TestRunSetsFixedContextOverhead 断言回合开始时组装出的 system prompt 与工具定义被计入固定开销。
func TestRunSetsFixedContextOverhead(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatCompletionJSON("done"))
	}))
	defer srv.Close()

	ag := buildRunTestAgent(t, srv.URL)
	before := ag.fixedContextBytes.Load()
	if before <= 0 {
		t.Fatalf("Start 后固定开销=%d, want >0", before)
	}
	ag.Run(context.Background(), "hi")
	if after := ag.fixedContextBytes.Load(); after <= 0 {
		t.Errorf("Run 后固定开销=%d, want >0", after)
	}
	usage := ag.ContextUsage()
	if usage.Tokens <= compact.EstimateSize(ag.msgsSnapshot())/4 {
		t.Errorf("Run 后 ContextUsage.Tokens=%d 未包含固定开销", usage.Tokens)
	}
	var archived int
	for _, meta := range ag.sessions.LoadIndex() {
		if meta.ID == ag.currentSessionID() {
			archived = meta.ContextTokens
		}
	}
	if archived != usage.Tokens {
		t.Errorf("会话索引 ContextTokens=%d, want %d", archived, usage.Tokens)
	}
}

// newCompactTestState 构造 compressPipeline 需要的回合状态（模型配置与客户端取自 Agent 快照）。
func newCompactTestState(ag *Agent) *turnState {
	info := ag.currentLLMInfo()
	st := &turnState{status: turnDone}
	st.model = info.Model
	st.modelConfig = info.Active
	st.client = NewModelClient(info.Active)
	return st
}

// TestCompressSkipsL4WhenOverheadAloneExceedsLimit 断言固定开销本身已超过阈值时不做自动压缩：
// 压缩只能缩减历史，动不了 system prompt 与工具定义，反复摘要只会白白丢弃对话。
func TestCompressSkipsL4WhenOverheadAloneExceedsLimit(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatCompletionJSON("summary"))
	}))
	defer srv.Close()

	ag, cfg, _ := buildRunTestAgentWith(t, srv.URL)
	if err := cfg.SetModels([]config.ModelConfig{
		{Name: "test", BaseURL: srv.URL, APIKey: "test", ContextWindow: 4096},
	}, "test"); err != nil {
		t.Fatal(err)
	}
	ag.ApplyConfig()
	ag.fixedContextBytes.Store(int64(ag.contextLimitBytes() + 1))

	ag.msgsAppend(openai.UserMessage("hello"))
	var compactStarted atomic.Int32
	ag.SetOnEvent(func(ev AgentEvent) {
		if ev.Kind == EventCompactStart {
			compactStarted.Add(1)
		}
	})
	st := newCompactTestState(ag)
	out := ag.compressPipeline(st, ag.msgsSnapshot())
	if compactStarted.Load() != 0 {
		t.Errorf("固定开销超阈值仍触发压缩（CompactStart=%d）", compactStarted.Load())
	}
	if calls.Load() != 0 {
		t.Errorf("固定开销超阈值仍调用摘要模型 %d 次", calls.Load())
	}
	if len(out) != 1 {
		t.Errorf("历史长度=%d, want 1（不压缩时应保留原历史）", len(out))
	}
}

// TestCompressTriggersL4WhenHistoryPlusOverheadExceedsLimit 断言压缩触发条件计入固定开销：
// 同样的历史在固定开销为 0 时不触发，计入固定开销后超过阈值即触发 L4 摘要。
func TestCompressTriggersL4WhenHistoryPlusOverheadExceedsLimit(t *testing.T) {
	buildHistory := func() []openai.ChatCompletionMessageParamUnion {
		msgs := make([]openai.ChatCompletionMessageParamUnion, 0, 8)
		for i := 0; i < 4; i++ {
			msgs = append(msgs,
				openai.UserMessage(fmt.Sprintf("u%d:%s", i, strings.Repeat("a", 2600))),
				openai.AssistantMessage(fmt.Sprintf("a%d:%s", i, strings.Repeat("b", 2600))),
			)
		}
		return msgs
	}

	// 固定开销为 0：历史未达阈值，不触发压缩。
	t.Run("no_overhead_no_compact", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, chatCompletionJSON("summary"))
		}))
		defer srv.Close()
		ag, cfg, _ := buildRunTestAgentWith(t, srv.URL)
		if err := cfg.SetModels([]config.ModelConfig{
			{Name: "test", BaseURL: srv.URL, APIKey: "test", ContextWindow: 32768},
		}, "test"); err != nil {
			t.Fatal(err)
		}
		ag.ApplyConfig()
		ag.fixedContextBytes.Store(0)
		msgs := buildHistory()
		if got, limit := compact.EstimateSize(msgs), ag.contextLimitBytes(); got > limit {
			t.Fatalf("测试夹具历史 %d 字节已超过阈值 %d，无法验证对照", got, limit)
		}
		ag.msgsReplace(msgs)
		var compactStarted atomic.Int32
		ag.SetOnEvent(func(ev AgentEvent) {
			if ev.Kind == EventCompactStart {
				compactStarted.Add(1)
			}
		})
		st := newCompactTestState(ag)
		out := ag.compressPipeline(st, ag.msgsSnapshot())
		if compactStarted.Load() != 0 || calls.Load() != 0 {
			t.Errorf("固定开销为 0 且历史未超限却触发压缩（CompactStart=%d, calls=%d）", compactStarted.Load(), calls.Load())
		}
		if len(out) != len(msgs) {
			t.Errorf("未压缩却改写历史：len=%d, want %d", len(out), len(msgs))
		}
	})

	// 固定开销使总占用越过阈值：应触发 L4 并把前缀替换为 [Compacted] 摘要。
	t.Run("with_overhead_compacts", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, chatCompletionJSON("summary text"))
		}))
		defer srv.Close()
		ag, cfg, _ := buildRunTestAgentWith(t, srv.URL)
		if err := cfg.SetModels([]config.ModelConfig{
			{Name: "test", BaseURL: srv.URL, APIKey: "test", ContextWindow: 32768},
		}, "test"); err != nil {
			t.Fatal(err)
		}
		ag.ApplyConfig()
		msgs := buildHistory()
		limit := ag.contextLimitBytes()
		fixed := limit - compact.EstimateSize(msgs) + 1 // 让历史 + 固定开销刚好超阈值
		ag.fixedContextBytes.Store(int64(fixed))
		ag.msgsReplace(msgs)
		var compactStarted atomic.Int32
		ag.SetOnEvent(func(ev AgentEvent) {
			if ev.Kind == EventCompactStart {
				compactStarted.Add(1)
			}
		})
		st := newCompactTestState(ag)
		out := ag.compressPipeline(st, ag.msgsSnapshot())
		if compactStarted.Load() != 1 {
			t.Errorf("CompactStart=%d, want 1（固定开销应计入触发条件）", compactStarted.Load())
		}
		if calls.Load() != 1 {
			t.Errorf("摘要模型调用次数=%d, want 1", calls.Load())
		}
		if len(out) == 0 || out[0].OfUser == nil || !strings.HasPrefix(out[0].OfUser.Content.OfString.Value, "[Compacted]") {
			t.Errorf("压缩后历史首条不是 [Compacted] 摘要: %+v", out)
		}
	})
}
