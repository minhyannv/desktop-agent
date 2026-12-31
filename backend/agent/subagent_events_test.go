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
	"testing"
	"time"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"

	"desktop-agent/backend/config"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/tools"
	"desktop-agent/backend/workspace"
)

// TestSpawnSubagentEmitsProgressEvents 断言子代理每轮、每工具都发事件且共用同一 RunID，结束时收敛 sub_end。
func TestSpawnSubagentEmitsProgressEvents(t *testing.T) {
	call := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		call++
		w.Header().Set("Content-Type", "application/json")
		if call == 1 {
			// 第一次：调用一个不存在的工具（输出 Unknown，仍走完整工具事件对）
			fmt.Fprintf(w, `{"id":"c1","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"tc1","type":"function","function":{"name":"noop","arguments":"{}"}}]}}],"usage":{}}`)
		} else {
			fmt.Fprintf(w, `{"id":"c2","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"子任务完成"}}],"usage":{}}`)
		}
		_ = body
	}))
	defer srv.Close()

	client := openai.NewClient(
		option.WithBaseURL(srv.URL),
		option.WithAPIKey("test"),
		option.WithUnsafeAllowHTTP(),
	)
	ag := &Agent{
		llm:      ModelSelector{client: client, model: "m"},
		hooks:    hooks.NewHookSystem(),
		subTools: tools.NewToolRegistry(),
	}
	var events []AgentEvent
	ag.SetOnEvent(func(ev AgentEvent) { events = append(events, ev) })

	result := ag.spawnSubagent(context.Background(), "做点事")
	if !strings.Contains(result, "子任务完成") {
		t.Fatalf("结果 = %q，应含最终摘要", result)
	}

	var runID string
	for _, ev := range events {
		if ev.Kind == EventSubStart {
			runID = ev.RunID
		}
	}
	if runID == "" {
		t.Fatalf("未收到 sub_start: %+v", events)
	}
	// 所有 sub_* 事件必须共用同一 RunID
	for _, ev := range events {
		if strings.HasPrefix(string(ev.Kind), "sub_") && ev.RunID != runID {
			t.Errorf("事件 %s 的 RunID=%q，want %q", ev.Kind, ev.RunID, runID)
		}
	}
	kinds := make([]AgentEventKind, 0, len(events))
	for _, ev := range events {
		kinds = append(kinds, ev.Kind)
	}
	want := []AgentEventKind{
		EventSubStart, EventSubTurn, EventSubToolStart, EventSubToolEnd, EventSubTurn, EventSubEnd,
	}
	if fmt.Sprint(kinds) != fmt.Sprint(want) {
		t.Errorf("事件序列 = %v, want %v", kinds, want)
	}
	for _, ev := range events {
		if ev.Kind == EventSubEnd && ev.Status != "completed" {
			t.Errorf("sub_end 状态 = %q, want completed", ev.Status)
		}
	}
}

// TestSpawnSubagentToolFailureStatus 断言工具失败以 error 状态直达 sub_tool_end，Unknown 工具同理，
// 与主循环同口径。
func TestSpawnSubagentToolFailureStatus(t *testing.T) {
	call := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call++
		w.Header().Set("Content-Type", "application/json")
		if call == 1 {
			// 第 1 次请求：调用会失败的内置工具（write_file 越界路径 → ToolStatusError）
			fmt.Fprintf(w, `{"id":"c1","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"tc1","type":"function","function":{"name":"write_file","arguments":"{\"path\":\"../evil.txt\",\"content\":\"x\"}"}}]}}],"usage":{}}`)
		} else if call == 2 {
			// 第 2 次请求：调用不存在的工具（Unknown → error）
			fmt.Fprintf(w, `{"id":"c2","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"tc2","type":"function","function":{"name":"no_such_tool","arguments":"{}"}}]}}],"usage":{}}`)
		} else {
			fmt.Fprintf(w, `{"id":"c3","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"done"}}],"usage":{}}`)
		}
	}))
	defer srv.Close()

	client := openai.NewClient(
		option.WithBaseURL(srv.URL),
		option.WithAPIKey("test"),
		option.WithUnsafeAllowHTTP(),
	)
	ag := &Agent{
		llm:      ModelSelector{client: client, model: "m"},
		hooks:    hooks.NewHookSystem(),
		subTools: tools.NewToolRegistry(),
	}
	// 注册一个真实内置工具，让 write_file 走真实执行失败路径
	ag.subTools.Register(tools.NewWriteFileTool(workspace.NewRoot(t.TempDir(), workspace.Options{})))

	var failed int
	ag.SetOnEvent(func(ev AgentEvent) {
		if ev.Kind == EventSubToolEnd && ev.Status == "error" {
			failed++
		}
	})

	ag.spawnSubagentWithDef(context.Background(), &SubagentDef{Type: "test", Tools: []string{"write_file", "no_such_tool"}}, "制造失败")

	if failed != 2 {
		t.Errorf("应有 2 次 sub_tool_end status=error（工具失败 + Unknown），got %d", failed)
	}
}

// TestSpawnSubagentCancellationCheckpoints 断言循环顶部与工具间隙检查 ctx，取消后不再发起下一轮 LLM。
func TestSpawnSubagentCancellationCheckpoints(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"c1","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"tc1","type":"function","function":{"name":"noop","arguments":"{}"}}]}}],"usage":{}}`)
	}))
	defer srv.Close()

	client := openai.NewClient(
		option.WithBaseURL(srv.URL),
		option.WithAPIKey("test"),
		option.WithUnsafeAllowHTTP(),
	)
	h := hooks.NewHookSystem()
	ag := &Agent{
		llm:      ModelSelector{client: client, model: "m"},
		hooks:    h,
		subTools: tools.NewToolRegistry(),
	}
	ctx, cancel := context.WithCancel(context.Background())
	ag.setTurnCtx(ctx)

	var events []AgentEvent
	ag.SetOnEvent(func(ev AgentEvent) { events = append(events, ev) })

	// 第一次 LLM 返回工具调用后立刻取消：工具间隙检查应触发，不再发第二次请求。
	// 用 hooks 在第一次 PreToolUse 时取消，模拟"Stop 落在工具执行前"。
	h.RegisterPreToolUse(func(*hooks.ToolCallCtx) string {
		cancel()
		return ""
	})

	result := ag.spawnSubagentWithDef(ctx, &SubagentDef{Type: "test", Tools: []string{"noop"}}, "做点事")
	if !strings.Contains(result, "cancelled") {
		t.Errorf("取消后结果 = %q，应含 cancelled", result)
	}
	if calls != 1 {
		t.Errorf("取消后 LLM 调用次数 = %d, want 1（不得继续下一轮）", calls)
	}
	var end *AgentEvent
	for i := range events {
		if events[i].Kind == EventSubEnd {
			end = &events[i]
		}
	}
	if end == nil || end.Status != "cancelled" {
		t.Errorf("sub_end 应为 cancelled, got %+v", end)
	}
}

// TestSpawnSubagentReportsMaxTurns 断言跑满 30 轮时报告 max_turns，不把中途说明当成已完成结果。
func TestSpawnSubagentReportsMaxTurns(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"c1","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","content":"我先看看","tool_calls":[{"id":"tc1","type":"function","function":{"name":"noop","arguments":"{}"}}]}}],"usage":{}}`)
	}))
	defer srv.Close()

	client := openai.NewClient(option.WithBaseURL(srv.URL), option.WithAPIKey("test"), option.WithUnsafeAllowHTTP())
	ag := &Agent{llm: ModelSelector{client: client, model: "m"}, hooks: hooks.NewHookSystem(), subTools: tools.NewToolRegistry()}
	var events []AgentEvent
	ag.SetOnEvent(func(ev AgentEvent) { events = append(events, ev) })

	result := ag.spawnSubagent(context.Background(), "一直调用工具")
	if !strings.Contains(result, "30-turn limit") && !strings.Contains(result, "30 turns") {
		t.Errorf("撞顶结果应显式说明未完成: %q", result)
	}
	var end *AgentEvent
	for i := range events {
		if events[i].Kind == EventSubEnd {
			end = &events[i]
		}
	}
	if end == nil || end.Status != "max_turns" {
		t.Errorf("sub_end 应为 max_turns, got %+v", end)
	}
}

// 具名子代理可覆盖轮次上限：撞顶文案、进度事件与请求次数都遵循配置值。
func TestSpawnSubagentConfigurableMaxTurns(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"c1","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","content":"我先看看","tool_calls":[{"id":"tc1","type":"function","function":{"name":"noop","arguments":"{}"}}]}}],"usage":{}}`)
	}))
	defer srv.Close()

	client := openai.NewClient(option.WithBaseURL(srv.URL), option.WithAPIKey("test"), option.WithUnsafeAllowHTTP())
	ag := &Agent{llm: ModelSelector{client: client, model: "m"}, hooks: hooks.NewHookSystem(), subTools: tools.NewToolRegistry()}
	var events []AgentEvent
	ag.SetOnEvent(func(ev AgentEvent) { events = append(events, ev) })

	result := ag.spawnSubagentWithDef(context.Background(), &SubagentDef{Type: "quick", MaxTurns: 2}, "两步就停")
	if calls != 2 {
		t.Errorf("LLM 调用次数 = %d, want 2", calls)
	}
	if !strings.Contains(result, "2-turn limit") {
		t.Errorf("撞顶结果应说明配置的轮次上限: %q", result)
	}
	var turns []string
	for _, ev := range events {
		if ev.Kind == EventSubTurn {
			turns = append(turns, ev.Detail)
		}
	}
	if len(turns) != 2 || !strings.Contains(turns[0], "第 1/2 轮") || !strings.Contains(turns[1], "第 2/2 轮") {
		t.Errorf("sub_turn 进度应显示 1/2、2/2: %v", turns)
	}
	var end *AgentEvent
	for i := range events {
		if events[i].Kind == EventSubEnd {
			end = &events[i]
		}
	}
	if end == nil || end.Status != "max_turns" {
		t.Errorf("sub_end 应为 max_turns, got %+v", end)
	}
}

// 具名子代理的 Model 覆盖当前主模型：每轮请求都使用 def.Model；为空时沿用主模型。
func TestSubagentModelOverride(t *testing.T) {
	var models []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		models = append(models, body.Model)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"c1","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"done"}}],"usage":{}}`)
	}))
	defer srv.Close()

	client := openai.NewClient(
		option.WithBaseURL(srv.URL),
		option.WithAPIKey("test"),
		option.WithUnsafeAllowHTTP(),
	)
	ag := &Agent{
		llm:      ModelSelector{client: client, model: "main-model"},
		hooks:    hooks.NewHookSystem(),
		subTools: tools.NewToolRegistry(),
	}
	def := &SubagentDef{Type: "demo:reviewer", Model: "  override-model  ", Prompt: "你是审查者。"}
	if got := ag.spawnSubagentWithDef(context.Background(), def, "hi"); got != "done" {
		t.Fatalf("具名子代理结果 = %q, want done", got)
	}
	if got := ag.spawnSubagentWithDef(context.Background(), &SubagentDef{Type: "demo:plain"}, "hi"); got != "done" {
		t.Fatalf("空模型子代理结果 = %q, want done", got)
	}
	if len(models) != 2 || models[0] != "override-model" || models[1] != "main-model" {
		t.Errorf("请求模型 = %v, want [override-model main-model]", models)
	}
}

func TestSubagentLimiterWaitCancelledReportsCancelled(t *testing.T) {
	cfg := config.LoadConfigFrom(filepath.Join(t.TempDir(), "config.json"))
	if err := cfg.SetModels([]config.ModelConfig{{
		Name: "main-model", BaseURL: "http://127.0.0.1:1", APIKey: "k", MaxConcurrency: 1,
	}}, "main-model"); err != nil {
		t.Fatal(err)
	}
	ag := &Agent{
		cfg:       cfg,
		llm:       ModelSelector{model: "main-model"},
		hooks:     hooks.NewHookSystem(),
		subTools:  tools.NewToolRegistry(),
		limiter:   newModelLimiter(),
		workspace: workspace.NewRoot(t.TempDir(), workspace.Options{}),
	}
	hold, err := ag.limiter.acquire(context.Background(), "main-model", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer hold()
	var events []AgentEvent
	ag.SetOnEvent(func(ev AgentEvent) { events = append(events, ev) })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	result := ag.spawnSubagentWithDef(ctx, &SubagentDef{Type: "demo:test"}, "hi")
	if result != "Subagent cancelled by user." {
		t.Fatalf("result = %q", result)
	}
	var end *AgentEvent
	for i := range events {
		if events[i].Kind == EventSubEnd {
			end = &events[i]
		}
	}
	if end == nil || end.Status != "cancelled" || end.Text != "子代理已被用户中断" {
		t.Fatalf("sub_end = %+v", end)
	}
}
