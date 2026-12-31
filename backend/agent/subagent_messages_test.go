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

	"desktop-agent/backend/hooks"
	"desktop-agent/backend/tools"
)

// TestSpawnSubagentToolMessageBackfill 断言子代理工具调用按顺序各回填一条 ToolMessage，非 function 调用不回填。
// 非 function 若多回填会产生孤儿 tool_use 并被 API 拒绝。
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
		llm:      ModelSelector{client: client, model: "m"},
		hooks:    hooks.NewHookSystem(),
		subTools: tools.NewToolRegistry(),
	}

	if got := ag.spawnSubagentWithDef(context.Background(), &SubagentDef{Type: "test", Tools: []string{"noop"}}, "做点事"); got != "done" {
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
	if len(toolIDs) != 2 {
		t.Fatalf("tool 消息数 = %d, want 2（每个 tool_call 都有配对 result）: %s", len(toolIDs), bodies[1])
	}
	if toolIDs[0] != "tc1" || toolContents[0] != "Unknown: noop" {
		t.Errorf("tc1 回填 = (%q, %q), want (tc1, Unknown: noop)", toolIDs[0], toolContents[0])
	}
	if toolIDs[1] != "tc2" || !strings.Contains(toolContents[1], "unsupported tool_call type") {
		t.Errorf("非 function 调用应回填错误 result 保证配对，got (%q, %q)", toolIDs[1], toolContents[1])
	}
}
