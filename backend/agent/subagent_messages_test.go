package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"

	"desktop-agent/backend/hooks"
	"desktop-agent/backend/tools"
)

// 子代理一轮内的工具调用必须按顺序各回填一条 ToolMessage；
// 非 function 调用不回填（多回填会让下一轮请求出现孤儿 tool_use，被 API 400 拒绝）。
// 这条用例锁的是发给模型的 messages 结构，事件序列由 subagent_events_test.go 守护。
func TestSpawnSubagentToolMessageBackfill(t *testing.T) {
	type request struct {
		Messages []struct {
			Role       string `json:"role"`
			Content    string `json:"content"`
			ToolCallID string `json:"tool_call_id"`
		} `json:"messages"`
	}

	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(body))
		n := len(bodies)
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			fmt.Fprint(w, `{"id":"c1","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"tc1","type":"function","function":{"name":"noop","arguments":"{}"}},{"id":"tc2","type":"custom","function":{"name":"noop","arguments":"{}"}}]}}],"usage":{}}`)
		} else {
			fmt.Fprint(w, `{"id":"c2","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"done"}}],"usage":{}}`)
		}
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

	if got := ag.spawnSubagent(context.Background(), "做点事"); got != "done" {
		t.Fatalf("最终摘要 = %q, want done", got)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 {
		t.Fatalf("LLM 请求次数 = %d, want 2", len(bodies))
	}
	var req request
	if err := json.Unmarshal([]byte(bodies[1]), &req); err != nil {
		t.Fatalf("解析第二次请求失败: %v\n%s", err, bodies[1])
	}
	var toolIDs, toolContents []string
	for _, m := range req.Messages {
		if m.Role == "tool" {
			toolIDs = append(toolIDs, m.ToolCallID)
			toolContents = append(toolContents, m.Content)
		}
	}
	if len(toolIDs) != 1 {
		t.Fatalf("tool 消息数 = %d, want 1（非 function 不回填）: %s", len(toolIDs), bodies[1])
	}
	if toolIDs[0] != "tc1" {
		t.Errorf("tool_call_id = %q, want tc1", toolIDs[0])
	}
	if toolContents[0] != "Unknown: noop" {
		t.Errorf("tool 内容 = %q, want %q", toolContents[0], "Unknown: noop")
	}
}
