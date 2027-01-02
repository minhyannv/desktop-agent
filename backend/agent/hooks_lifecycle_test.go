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
	"sync/atomic"
	"testing"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"

	"desktop-agent/backend/hooks"
	"desktop-agent/backend/tools"
)

type capturedRequest struct {
	Messages []struct {
		Role       string `json:"role"`
		Content    string `json:"content"`
		ToolCallID string `json:"tool_call_id"`
	} `json:"messages"`
}

// requestRecorder 记录每次 LLM 请求体并返回预设响应。
type requestRecorder struct {
	mu     sync.Mutex
	bodies []string
}

func (r *requestRecorder) record(body []byte) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bodies = append(r.bodies, string(body))
	return len(r.bodies)
}

func (r *requestRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.bodies...)
}

func parseCaptured(t *testing.T, body string) capturedRequest {
	t.Helper()
	var req capturedRequest
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		t.Fatalf("解析请求失败: %v\n%s", err, body)
	}
	return req
}

func findMessage(req capturedRequest, role string, last bool) (int, string) {
	idx := -1
	var content string
	for i, m := range req.Messages {
		if m.Role == role {
			idx, content = i, m.Content
			if !last {
				break
			}
		}
	}
	return idx, content
}

// hook 附加上下文以 system-reminder 进入模型请求，但不写入持久化历史。
func TestHookContextInjectedIntoRequestAsSystemReminder(t *testing.T) {
	rec := &requestRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		rec.record(body)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatCompletionJSON("ok"))
	}))
	defer srv.Close()

	ag, _, h := buildRunTestAgentWith(t, srv.URL)
	h.RegisterSessionStart(func(ev hooks.SessionStartEvent) string {
		if ev.Source == "clear" {
			return "session-start <system-reminder> context"
		}
		return ""
	})
	h.RegisterUserPromptSubmitResult(func(prompt string) hooks.UserPromptSubmitResult {
		return hooks.UserPromptSubmitResult{AdditionalContext: []string{"prompt context"}}
	})
	ag.NewSession()
	ag.Run(context.Background(), "hello")

	bodies := rec.snapshot()
	if len(bodies) != 1 {
		t.Fatalf("LLM 请求次数=%d, want 1", len(bodies))
	}
	req := parseCaptured(t, bodies[0])
	_, userMsg := findMessage(req, "user", true)
	for _, want := range []string{"prompt context", "session-start &lt;system-reminder> context", "hello"} {
		if !strings.Contains(userMsg, want) {
			t.Errorf("请求 user 消息缺少 %q:\n%s", want, userMsg)
		}
	}
	if strings.Count(userMsg, "<system-reminder>") < 2 {
		t.Errorf("hook 上下文应以 system-reminder 包装:\n%s", userMsg)
	}
	// 持久化历史里只有原始用户输入，不包含注入的上下文。
	msgs := ag.msgsSnapshot()
	if len(msgs) == 0 || msgs[0].OfUser == nil || msgs[0].OfUser.Content.OfString.Value != "hello" {
		t.Errorf("持久化历史被注入上下文污染: %+v", msgs)
	}
}

// PostToolUse 可替换工具输出并附加反馈/上下文；PreToolUse 的附加上下文一并进入 tool result。
func TestPostToolUseReplacesOutputAndAttachesContext(t *testing.T) {
	rec := &requestRecorder{}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		rec.record(body)
		w.Header().Set("Content-Type", "application/json")
		switch calls.Add(1) {
		case 1:
			fmt.Fprint(w, toolCallCompletionJSON("call_1", "echo", `{"x":1}`))
		default:
			fmt.Fprint(w, chatCompletionJSON("done"))
		}
	}))
	defer srv.Close()

	ag, _, h := buildRunTestAgentWith(t, srv.URL)
	ag.tools.Register(echoTool{})
	h.RegisterPreToolUse(func(tc *hooks.ToolCallCtx) string {
		tc.AdditionalContext = append(tc.AdditionalContext, "pre context")
		return ""
	})
	h.RegisterPostToolUseResult(func(tc *hooks.ToolCallCtx, output string) hooks.PostToolUseResult {
		return hooks.PostToolUseResult{
			Output:            "replaced output",
			OutputUpdated:     true,
			Feedback:          []string{"post feedback"},
			AdditionalContext: []string{"post context"},
		}
	})
	ag.Run(context.Background(), "run echo")

	bodies := rec.snapshot()
	if len(bodies) != 2 {
		t.Fatalf("LLM 请求次数=%d, want 2", len(bodies))
	}
	req := parseCaptured(t, bodies[1])
	_, toolMsg := findMessage(req, "tool", true)
	if !strings.HasPrefix(toolMsg, "replaced output") {
		t.Errorf("tool result 未使用 PostToolUse 替换输出: %q", toolMsg)
	}
	for _, want := range []string{"pre context", "post feedback", "post context"} {
		if !strings.Contains(toolMsg, want) {
			t.Errorf("tool result 缺少 %q: %q", want, toolMsg)
		}
	}
	if strings.Contains(toolMsg, `{"x":1}`) {
		t.Errorf("tool result 仍包含原始输出: %q", toolMsg)
	}
}

// PreCompact 阻止手动压缩时跳过压缩并把原因反馈给模型。
func TestPreCompactBlocksManualCompact(t *testing.T) {
	rec := &requestRecorder{}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		rec.record(body)
		w.Header().Set("Content-Type", "application/json")
		switch calls.Add(1) {
		case 1:
			fmt.Fprint(w, toolCallCompletionJSON("c1", "compact", "{}"))
		default:
			fmt.Fprint(w, chatCompletionJSON("done"))
		}
	}))
	defer srv.Close()

	ag, _, h := buildRunTestAgentWith(t, srv.URL)
	var gotTrigger string
	h.RegisterPreCompact(func(ev hooks.PreCompactEvent) hooks.PreCompactResult {
		gotTrigger = ev.Trigger
		return hooks.PreCompactResult{BlockReason: "keep all details"}
	})
	ag.Run(context.Background(), "please compact")

	if gotTrigger != "manual" {
		t.Errorf("手动 compact 的 PreCompact trigger=%q, want manual", gotTrigger)
	}
	bodies := rec.snapshot()
	if len(bodies) != 2 {
		t.Fatalf("LLM 请求次数=%d, want 2", len(bodies))
	}
	req := parseCaptured(t, bodies[1])
	_, toolMsg := findMessage(req, "tool", true)
	if !strings.Contains(toolMsg, "PreCompact") || !strings.Contains(toolMsg, "keep all details") {
		t.Errorf("阻止原因未反馈到 tool result: %q", toolMsg)
	}
	turns := ag.HistoryTurns()
	if len(turns) != 1 || !strings.Contains(strings.Join(turns[0].NoticeTexts(), "|"), "PreCompact") {
		t.Errorf("回合摘要未记录 PreCompact 阻止: %+v", turns)
	}
	if strings.Contains(req.Messages[0].Content, "[Compacted]") {
		t.Error("被阻止的压缩不应改写历史")
	}
}

// 允许压缩时 PreCompact 指令传给摘要请求；压缩完成后触发 SessionStart(compact) 并注入后续请求。
func TestPreCompactInstructionsAndCompactSessionStart(t *testing.T) {
	rec := &requestRecorder{}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		n := rec.record(body)
		w.Header().Set("Content-Type", "application/json")
		switch calls.Add(1) {
		case 1:
			fmt.Fprint(w, toolCallCompletionJSON("c1", "compact", "{}"))
		case 2:
			fmt.Fprint(w, chatCompletionJSON("compacted summary"))
		default:
			fmt.Fprint(w, chatCompletionJSON("done"))
		}
		_ = n
	}))
	defer srv.Close()

	ag, _, h := buildRunTestAgentWith(t, srv.URL)
	// 手动压缩只压缩保留区（最近 6 条）之外的前缀：先预置足够长的历史，
	// 否则无事可压时不会调用摘要模型（如实回填未生效）。
	for i := 0; i < 6; i++ {
		ag.msgsAppend(
			openai.UserMessage(fmt.Sprintf("earlier user %d", i)),
			openai.AssistantMessage(fmt.Sprintf("earlier answer %d", i)),
		)
	}
	h.RegisterPreCompact(func(ev hooks.PreCompactEvent) hooks.PreCompactResult {
		if ev.Trigger != "manual" {
			return hooks.PreCompactResult{}
		}
		return hooks.PreCompactResult{Instructions: "focus on API decisions"}
	})
	var startSources []string
	h.RegisterSessionStart(func(ev hooks.SessionStartEvent) string {
		startSources = append(startSources, ev.Source)
		if ev.Source == "compact" {
			return "post-compact context"
		}
		return ""
	})
	ag.Run(context.Background(), "please compact")

	bodies := rec.snapshot()
	if len(bodies) != 3 {
		t.Fatalf("LLM 请求次数=%d, want 3 (compact summary + 两轮对话)", len(bodies))
	}
	if !strings.Contains(bodies[1], "focus on API decisions") {
		t.Errorf("摘要请求未携带 PreCompact 指令: %s", bodies[1])
	}
	foundCompactStart := false
	for _, s := range startSources {
		if s == "compact" {
			foundCompactStart = true
		}
	}
	if !foundCompactStart {
		t.Errorf("压缩后未触发 SessionStart(compact): %v", startSources)
	}
	if !strings.Contains(bodies[2], "post-compact context") {
		t.Errorf("压缩后的 SessionStart 上下文未注入后续请求: %s", bodies[2])
	}
}

// SubagentStop 可要求子代理继续，并用 stop_hook_active 防止死循环。
func TestSubagentStopContinuesSubagent(t *testing.T) {
	rec := &requestRecorder{}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		rec.record(body)
		w.Header().Set("Content-Type", "application/json")
		if calls.Add(1) == 1 {
			fmt.Fprint(w, chatCompletionJSON("DONE"))
			return
		}
		fmt.Fprint(w, chatCompletionJSON("FINAL"))
	}))
	defer srv.Close()

	client := openai.NewClient(
		option.WithBaseURL(srv.URL),
		option.WithAPIKey("test"),
		option.WithUnsafeAllowHTTP(),
	)
	h := hooks.NewHookSystem()
	var events []hooks.SubagentStopEvent
	h.RegisterSubagentStop(func(ev hooks.SubagentStopEvent) string {
		events = append(events, ev)
		if !ev.StopHookActive {
			return "verify again"
		}
		return ""
	})
	ag := &Agent{llm: ModelSelector{client: client, model: "m"}, hooks: h, subTools: tools.NewToolRegistry()}

	result := ag.spawnSubagent(context.Background(), "do task")
	if result != "FINAL" {
		t.Fatalf("子代理结果=%q, want FINAL", result)
	}
	if len(events) != 2 {
		t.Fatalf("SubagentStop 触发次数=%d, want 2: %+v", len(events), events)
	}
	if events[0].StopHookActive || !events[1].StopHookActive {
		t.Errorf("stop_hook_active 状态不符: %+v", events)
	}
	if events[0].AgentID == "" || events[0].AgentType == "" || events[0].LastAssistantMessage != "DONE" {
		t.Errorf("SubagentStop 事件字段缺失: %+v", events[0])
	}
	bodies := rec.snapshot()
	if len(bodies) != 2 {
		t.Fatalf("子代理 LLM 请求次数=%d, want 2", len(bodies))
	}
	if !strings.Contains(bodies[1], "SubagentStop hook feedback") || !strings.Contains(bodies[1], "verify again") {
		t.Errorf("子代理续跑请求缺少反馈: %s", bodies[1])
	}
}

// 会话新建/切换/删除/结束触发 SessionStart / SessionEnd 生命周期事件。
func TestSessionLifecycleHooks(t *testing.T) {
	srv := finalAnswerServer()
	defer srv.Close()
	ag, _, h := buildRunTestAgentWith(t, srv.URL)

	var starts, ends []string
	h.RegisterSessionStart(func(ev hooks.SessionStartEvent) string {
		starts = append(starts, ev.Source+":"+ev.SessionID)
		return "ctx-" + ev.Source
	})
	h.RegisterSessionEnd(func(ev hooks.SessionEndEvent) {
		ends = append(ends, ev.Reason+":"+ev.SessionID)
	})

	oldID := ag.SessionID()
	newID := ag.NewSession()
	if newID == "" || newID == oldID {
		t.Fatalf("NewSession 未生成新会话: old=%q new=%q", oldID, newID)
	}
	if len(ends) == 0 || ends[0] != "clear:"+oldID {
		t.Errorf("新建会话应结束旧会话: %v", ends)
	}
	if len(starts) == 0 || starts[0] != "clear:"+newID {
		t.Errorf("新建会话应触发 SessionStart(clear): %v", starts)
	}
	if got := ag.requestHookContexts(nil); len(got) != 1 || got[0] != "ctx-clear" {
		t.Errorf("SessionStart 上下文未缓存: %v", got)
	}

	if err := ag.sessions.Save("other-sess", nil, nil); err != nil {
		t.Fatal(err)
	}
	ag.sessions.UpdateIndex("other-sess", "other", 0)
	if !ag.SwitchSession("other-sess") {
		t.Fatal("切换会话失败")
	}
	if ends[len(ends)-1] != "other:"+newID {
		t.Errorf("切换会话应结束旧会话: %v", ends)
	}
	if starts[len(starts)-1] != "resume:other-sess" {
		t.Errorf("切换会话应触发 SessionStart(resume): %v", starts)
	}
	if got := ag.requestHookContexts(nil); len(got) != 1 || got[0] != "ctx-resume" {
		t.Errorf("切换后上下文未更新: %v", got)
	}

	if !ag.DeleteSession("other-sess") {
		t.Fatal("删除会话失败")
	}
	if ends[len(ends)-1] != "other:other-sess" {
		t.Errorf("删除当前会话应触发 SessionEnd: %v", ends)
	}
	if !strings.HasPrefix(starts[len(starts)-1], "clear:") {
		t.Errorf("无剩余会话删除后应新建会话: %v", starts)
	}

	curID := ag.SessionID()
	ag.EndSession("prompt_input_exit")
	if ends[len(ends)-1] != "prompt_input_exit:"+curID {
		t.Errorf("EndSession 未触发对应 reason: %v", ends)
	}
}
