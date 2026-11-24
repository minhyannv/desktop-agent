package agent

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"

	"desktop-agent/backend/hooks"
	"desktop-agent/backend/tools"
)

// subagent 每轮/每工具都发事件，且全部带同一个 RunID；结束时收敛 sub_end。
// 这里用 httptest 让第一次请求返回工具调用、第二次返回纯文本，覆盖完整时序。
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
		client:   client,
		model:    "m",
		hooks:    hooks.NewHookSystem(),
		subTools: tools.NewToolRegistry(),
	}
	var events []AgentEvent
	ag.SetOnEvent(func(ev AgentEvent) { events = append(events, ev) })

	result := ag.spawnSubagent("做点事")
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

// 取消检查点：循环顶部与工具间隙检查 ctx，Stop 后不得继续下一轮 LLM。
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
	ag := &Agent{
		client:   client,
		model:    "m",
		hooks:    hooks.NewHookSystem(),
		subTools: tools.NewToolRegistry(),
	}
	ctx, cancel := context.WithCancel(context.Background())
	ag.setTurnCtx(ctx)

	var events []AgentEvent
	ag.SetOnEvent(func(ev AgentEvent) { events = append(events, ev) })

	// 第一次 LLM 返回工具调用后立刻取消：工具间隙检查应触发，不再发第二次请求。
	// 用 hooks 在第一次 PreToolUse 时取消，模拟"Stop 落在工具执行前"。
	ag.hooks.RegisterPreToolUse(func(*hooks.ToolCallCtx) string {
		cancel()
		return ""
	})

	result := ag.spawnSubagent("做点事")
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
