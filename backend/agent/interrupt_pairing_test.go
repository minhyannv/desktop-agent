package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"desktop-agent/backend/tools"
	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

type cancelCtxTool struct {
	name string
	run  *atomic.Int32
	exec func()
}

func (t *cancelCtxTool) Name() string        { return t.name }
func (t *cancelCtxTool) Description() string { return "test tool" }
func (t *cancelCtxTool) Definition() openai.ChatCompletionToolUnionParam {
	return openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
		Name: t.name, Parameters: shared.FunctionParameters{"type": "object"},
	})
}
func (t *cancelCtxTool) Execute(args string) (string, tools.ToolStatus) {
	return t.ExecuteWithContext(context.Background(), args)
}
func (t *cancelCtxTool) ExecuteWithContext(ctx context.Context, args string) (string, tools.ToolStatus) {
	t.run.Add(1)
	if t.exec != nil {
		t.exec()
	}
	return "done-" + t.name, tools.ToolStatusSuccess
}

// 并行工具批次被 Stop 中断后：已启动工具步骤保留，所有已发出的 tool_calls 都有配对 tool 结果入史
// （不被 trimDanglingToolUse 抹掉已发生副作用），且不再发起下一轮 LLM 请求。
func TestInterruptedParallelBatchKeepsPairingAndSteps(t *testing.T) {
	var reqCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if reqCount.Add(1) == 1 {
			body := map[string]any{
				"id": "c1", "object": "chat.completion", "created": 1, "model": "m",
				"choices": []any{map[string]any{
					"index": 0, "finish_reason": "tool_calls",
					"message": map[string]any{
						"role": "assistant", "content": "",
						"tool_calls": []any{
							map[string]any{"id": "call_1", "type": "function", "function": map[string]any{"name": "first_tool", "arguments": "{}"}},
							map[string]any{"id": "call_2", "type": "function", "function": map[string]any{"name": "second_tool", "arguments": "{}"}},
						},
					},
				}},
			}
			b, _ := json.Marshal(body)
			_, _ = w.Write(b)
			return
		}
		fmt.Fprint(w, chatCompletionJSON("不应再请求"))
	}))
	defer srv.Close()

	ag := buildRunTestAgent(t, srv.URL)
	var cancelEvents atomic.Int32
	ag.SetOnEvent(func(ev AgentEvent) {
		if ev.Kind == EventTurnCancel {
			cancelEvents.Add(1)
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var firstRuns, secondRuns atomic.Int32
	ag.RegisterTool(&cancelCtxTool{name: "first_tool", run: &firstRuns, exec: cancel})
	ag.RegisterTool(&cancelCtxTool{name: "second_tool", run: &secondRuns, exec: nil})

	ag.Run(ctx, "开始")

	turns := ag.HistoryTurns()
	if len(turns) != 1 || turns[0].Result != "cancelled" {
		t.Fatalf("回合应以 cancelled 落档，got %+v", turns)
	}
	actions := map[string]bool{}
	for _, st := range turns[0].ToolSteps() {
		actions[st.Action] = true
	}
	if firstRuns.Load() > 0 && !actions["first_tool"] {
		t.Fatalf("已执行 first_tool 的步骤未保留: steps=%+v", turns[0].ToolSteps())
	}

	msgs := ag.msgsSnapshot()
	pairedAssistant := 0
	sawAssistantTools := false
	for i, m := range msgs {
		if m.OfAssistant != nil && len(m.OfAssistant.ToolCalls) > 0 {
			sawAssistantTools = true
			pairedAssistant += len(m.OfAssistant.ToolCalls)
			j, cnt := i+1, 0
			for j < len(msgs) && msgs[j].OfTool != nil {
				cnt++
				j++
			}
			if cnt != len(m.OfAssistant.ToolCalls) {
				t.Fatalf("assistant 有 %d 个 tool_calls 但只有 %d 个紧跟 tool 结果（孤儿 tool_use）", len(m.OfAssistant.ToolCalls), cnt)
			}
		}
	}
	if !sawAssistantTools || pairedAssistant != 2 {
		t.Fatalf("已发起的 tool_calls 记录必须保留在消息流中供上下文追踪副作用，got assistantCalls=%d", pairedAssistant)
	}
	if reqCount.Load() != 1 {
		t.Fatalf("取消后不应再向 LLM 发下一轮请求，reqCount=%d", reqCount.Load())
	}
	if n := cancelEvents.Load(); n != 1 {
		t.Errorf("并行批次取消应补发一次 EventTurnCancel，got %d", n)
	}
}

// 单工具（走顺序分发路径）执行期间触发 Stop：结果与步骤入史、回合以 cancelled 结束且不再请求 LLM。
func TestInterruptedSingleToolSequentialKeepsResult(t *testing.T) {
	var reqCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if reqCount.Add(1) == 1 {
			fmt.Fprint(w, `{"id":"c1","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","content":"","tool_calls":[{"id":"only_1","type":"function","function":{"name":"solo_tool","arguments":"{}"}}]}}]}`)
			return
		}
		fmt.Fprint(w, chatCompletionJSON("不应再请求"))
	}))
	defer srv.Close()

	ag := buildRunTestAgent(t, srv.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var runs atomic.Int32
	ag.RegisterTool(&cancelCtxTool{name: "solo_tool", run: &runs, exec: cancel})

	ag.Run(ctx, "开始")
	turns := ag.HistoryTurns()
	if len(turns) != 1 || turns[0].Result != "cancelled" || len(turns[0].ToolSteps()) != 1 || turns[0].ToolSteps()[0].Output == "" {
		t.Fatalf("顺序工具取消后结果与步骤应完整落档: %+v", turns)
	}
	if reqCount.Load() != 1 || runs.Load() != 1 {
		t.Fatalf("取消后不应继续执行或请求 LLM: req=%d runs=%d", reqCount.Load(), runs.Load())
	}
}

// 顺序路径中断时补齐剩余取消占位结果的纯函数契约：每个剩余 tool_call 对应一条非空 ToolMessage。
func TestAppendCancelledToolResultsFillsEveryRemainingCall(t *testing.T) {
	base := openai.ToolMessage("already-done", "t0")
	rest := make([]openai.ChatCompletionMessageToolCallUnion, 3)
	for i := range rest {
		rest[i].ID = fmt.Sprintf("t%d", i+1)
	}
	out := appendCancelledToolResults([]openai.ChatCompletionMessageParamUnion{base}, rest)
	if len(out) != 4 {
		t.Fatalf("结果总数应=1 已有+3 补齐=4，got %d", len(out))
	}
	seen := map[string]bool{}
	for _, m := range out {
		if m.OfTool == nil || m.OfTool.Content.OfString.Value == "" {
			t.Fatalf("每个回填项必须是带非空文本的 tool 消息: %+v", m)
		}
		seen[m.OfTool.ToolCallID] = true
	}
	for _, id := range []string{"t0", "t1", "t2", "t3"} {
		if !seen[id] {
			t.Fatalf("缺少 %s 的配对结果", id)
		}
	}
}
