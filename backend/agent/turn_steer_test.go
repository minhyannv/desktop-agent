package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"

	"desktop-agent/backend/hooks"
	"desktop-agent/backend/session"
	"desktop-agent/backend/tools"
)

type steerRequestBody struct {
	Messages []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"messages"`
}

func decodeSteerRequest(t *testing.T, body []byte) steerRequestBody {
	t.Helper()
	var req steerRequestBody
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatalf("解析请求失败: %v\n%s", err, body)
	}
	return req
}

func steerRoles(req steerRequestBody) []string {
	roles := make([]string, 0, len(req.Messages))
	for _, m := range req.Messages {
		roles = append(roles, m.Role)
	}
	return roles
}

func lastUserContent(req steerRequestBody) string {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == "user" {
			return req.Messages[i].Content
		}
	}
	return ""
}

// steerTriggerTool 在工具执行期间调用 Steer，模拟用户在工具运行中补充指令。
type steerTriggerTool struct {
	ag      *Agent
	text    string
	display string // 非空时走 SteerDisplay，记录用户原始输入
	mu      sync.Mutex
	err     error
}

func (s *steerTriggerTool) Name() string { return "steer_trigger" }
func (s *steerTriggerTool) Description() string {
	return "测试用：在工具执行期间插入引导消息"
}
func (s *steerTriggerTool) Definition() openai.ChatCompletionToolUnionParam {
	return openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
		Name:        "steer_trigger",
		Description: openai.String("测试用"),
		Parameters:  shared.FunctionParameters{"type": "object", "properties": map[string]any{}},
	})
}
func (s *steerTriggerTool) Execute(string) (string, tools.ToolStatus) {
	err := s.ag.SteerDisplay(s.text, s.display)
	s.mu.Lock()
	s.err = err
	s.mu.Unlock()
	return "工具结果", tools.ToolStatusSuccess
}
func (s *steerTriggerTool) steerErr() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// TestSteerInjectedAfterToolResults 断言工具执行期间插入的引导消息在工具结果之后、
// 下一次 LLM 请求之前进入当前回合历史，并记入回合摘要。
func TestSteerInjectedAfterToolResults(t *testing.T) {
	var mu sync.Mutex
	var bodies [][]byte
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if calls.Add(1) == 1 {
			fmt.Fprint(w, toolCallCompletionJSON("call_1", "steer_trigger", "{}"))
			return
		}
		fmt.Fprint(w, chatCompletionJSON("工具后完成"))
	}))
	defer srv.Close()

	ag := buildRunTestAgent(t, srv.URL)
	tool := &steerTriggerTool{ag: ag, text: "请补充中文说明"}
	ag.tools.Register(tool)
	ag.bindSession(session.NewSessionID(), nil, nil)

	ag.Run(context.Background(), "原始需求")

	if err := tool.steerErr(); err != nil {
		t.Fatalf("工具执行期间 Steer 失败: %v", err)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("LLM 调用数 = %d, want 2", got)
	}
	mu.Lock()
	if len(bodies) != 2 {
		mu.Unlock()
		t.Fatalf("请求体数 = %d, want 2", len(bodies))
	}
	second := decodeSteerRequest(t, bodies[1])
	mu.Unlock()
	wantRoles := []string{"system", "user", "assistant", "tool", "user"}
	if got := steerRoles(second); !reflect.DeepEqual(got, wantRoles) {
		t.Errorf("第二次请求角色序列 = %v, want %v", got, wantRoles)
	}
	if got := lastUserContent(second); !strings.Contains(got, "请补充中文说明") || !strings.Contains(got, "不是新的独立问题") {
		t.Errorf("引导消息应包含原文与插话引导: %q", got)
	}

	turns := ag.HistoryTurns()
	if len(turns) != 1 {
		t.Fatalf("回合摘要数 = %d, want 1", len(turns))
	}
	if len(turns[0].UserTexts()) != 2 || turns[0].UserTexts()[0] != "原始需求" || turns[0].UserTexts()[1] != "请补充中文说明" || turns[0].Final != "工具后完成" || turns[0].Result != "done" {
		t.Errorf("回合摘要 = %+v", turns[0])
	}
	// 时间线必须反映实际生效位置：原始输入 → 工具步骤 → 运行中补充输入。
	items := turns[0].Items
	if len(items) != 3 || items[0].Kind != session.TurnItemKindUser || items[1].Kind != session.TurnItemKindTool || items[2].Kind != session.TurnItemKindUser || items[2].Text != "请补充中文说明" {
		t.Errorf("时间线顺序不符: %+v", items)
	}
}

// TakePendingSteers 只摘出仍在队列中的指定展示文本，已注入或未匹配的不影响。
func TestTakePendingSteersRemovesOnlyRequested(t *testing.T) {
	ag := &Agent{}
	ag.OpenSteering()
	if err := ag.SteerDisplay("展开A", "A"); err != nil {
		t.Fatal(err)
	}
	if err := ag.SteerDisplay("展开B", "B"); err != nil {
		t.Fatal(err)
	}
	inputs, taken := ag.TakePendingSteers([]string{"B", "不存在"})
	if len(inputs) != 1 || inputs[0] != "展开B" || len(taken) != 1 || taken[0] != "B" {
		t.Fatalf("摘出结果 inputs=%v taken=%v", inputs, taken)
	}
	left := ag.drainSteering()
	if len(left) != 1 || left[0].display != "A" {
		t.Fatalf("剩余队列 = %+v, want A", left)
	}
}

// TestSteerBeforeFinalAnswerContinuesSameTurn 断言模型给出最终文本时若已有引导消息，
// 不结束回合，而是注入引导并继续同一回合；第二段回复成为本回合最终回复。
func TestSteerBeforeFinalAnswerContinuesSameTurn(t *testing.T) {
	var mu sync.Mutex
	var bodies [][]byte
	var calls atomic.Int32
	var ag *Agent
	var steerErr error
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		n := calls.Add(1)
		mu.Lock()
		bodies = append(bodies, body)
		if n == 1 {
			steerErr = ag.Steer("回答前补充")
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			fmt.Fprint(w, chatCompletionJSON("第一段"))
		} else {
			fmt.Fprint(w, chatCompletionJSON("第二段"))
		}
	}))
	defer srv.Close()

	mu.Lock()
	ag = buildRunTestAgent(t, srv.URL)
	ag.bindSession(session.NewSessionID(), nil, nil)
	mu.Unlock()

	ag.Run(context.Background(), "原始问题")

	mu.Lock()
	err := steerErr
	mu.Unlock()
	if err != nil {
		t.Fatalf("Steer 失败: %v", err)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("LLM 调用数 = %d, want 2", got)
	}
	mu.Lock()
	second := decodeSteerRequest(t, bodies[1])
	mu.Unlock()
	wantRoles := []string{"system", "user", "assistant", "user"}
	if got := steerRoles(second); !reflect.DeepEqual(got, wantRoles) {
		t.Errorf("第二次请求角色序列 = %v, want %v", got, wantRoles)
	}
	if got := lastUserContent(second); !strings.Contains(got, "回答前补充") || !strings.Contains(got, "不是新的独立问题") {
		t.Errorf("引导消息应包含原文与插话引导: %q", got)
	}
	turns := ag.HistoryTurns()
	if len(turns) != 1 {
		t.Fatalf("回合摘要数 = %d, want 1", len(turns))
	}
	if len(turns[0].UserTexts()) != 2 || turns[0].UserTexts()[0] != "原始问题" || turns[0].UserTexts()[1] != "回答前补充" || turns[0].Final != "第二段" || turns[0].Result != "done" {
		t.Errorf("最终回合摘要 = %+v", turns[0])
	}
	// 被插话打断的第一段答复必须保留为时间线中的助手中间答复，重启恢复不丢失。
	items := turns[0].Items
	if len(items) != 3 || items[0].Kind != session.TurnItemKindUser || items[1].Kind != session.TurnItemKindAssistant ||
		items[1].Text != "第一段" || items[2].Kind != session.TurnItemKindUser || items[2].Text != "回答前补充" {
		t.Errorf("时间线应保留第一段助手答复: %+v", items)
	}
}

// TestSteerAcceptedBeforeRunStarts 断言回合派发后、Run 尚未进入时的引导消息
// 不会因 OpenSteering 被清空，并在同一回合内注入。
func TestSteerAcceptedBeforeRunStarts(t *testing.T) {
	var mu sync.Mutex
	var bodies [][]byte
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if calls.Add(1) == 1 {
			fmt.Fprint(w, chatCompletionJSON("第一段"))
		} else {
			fmt.Fprint(w, chatCompletionJSON("第二段"))
		}
	}))
	defer srv.Close()

	ag := buildRunTestAgent(t, srv.URL)
	ag.bindSession(session.NewSessionID(), nil, nil)
	ag.OpenSteering() // 模拟 TurnEngine.dispatchLocked 的提前打开
	if err := ag.Steer("提前补充"); err != nil {
		t.Fatalf("Run 前 Steer 失败: %v", err)
	}
	ag.Run(context.Background(), "原始问题")

	if got := calls.Load(); got != 2 {
		t.Fatalf("LLM 调用数 = %d, want 2", got)
	}
	mu.Lock()
	second := decodeSteerRequest(t, bodies[1])
	mu.Unlock()
	if got := lastUserContent(second); !strings.Contains(got, "提前补充") || !strings.Contains(got, "不是新的独立问题") {
		t.Errorf("提前引导应包含原文与插话引导: %q", got)
	}
	turns := ag.HistoryTurns()
	if len(turns) != 1 || len(turns[0].UserTexts()) != 2 || turns[0].UserTexts()[0] != "原始问题" || turns[0].UserTexts()[1] != "提前补充" {
		t.Errorf("摘要应把提前引导记录为独立用户输入: %+v", turns)
	}
}

// TestSteerRejectedWhenNoActiveTurnOrBlocked 断言无活跃回合、空输入与 hook 拦截均拒绝。
func TestSteerRejectedWhenNoActiveTurnOrBlocked(t *testing.T) {
	mainSrv := finalAnswerServer()
	defer mainSrv.Close()
	ag := buildRunTestAgent(t, mainSrv.URL)
	ag.bindSession(session.NewSessionID(), nil, nil)

	if err := ag.Steer("太早"); err == nil || !strings.Contains(err.Error(), "没有进行中的回合") {
		t.Errorf("无回合时 Steer 错误 = %v", err)
	}
	ag.Run(context.Background(), "正常完成")
	if err := ag.Steer("太晚"); err == nil {
		t.Error("回合结束后 Steer 应被拒绝")
	}

	// hook 拦截：回合活跃时 Steer 返回拦截原因，且不进入历史与摘要。
	var blockedMu sync.Mutex
	var blockedErr error
	var ag2 *Agent
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			blockedMu.Lock()
			cur := ag2
			blockedMu.Unlock()
			err := cur.Steer("包含敏感词的内容")
			blockedMu.Lock()
			blockedErr = err
			blockedMu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatCompletionJSON("完成"))
	}))
	defer srv.Close()
	blockedMu.Lock()
	var h2 *hooks.HookSystem
	ag2, _, h2 = buildRunTestAgentWith(t, srv.URL)
	h2.RegisterUserPromptSubmit(func(prompt string) string {
		if strings.Contains(prompt, "敏感") {
			return "输入包含敏感词"
		}
		return ""
	})
	ag2.bindSession(session.NewSessionID(), nil, nil)
	blockedMu.Unlock()
	ag2.Run(context.Background(), "正常问题")

	blockedMu.Lock()
	err := blockedErr
	blockedMu.Unlock()
	if err == nil || !strings.Contains(err.Error(), "输入包含敏感词") {
		t.Errorf("hook 拦截 Steer 错误 = %v", err)
	}
	turns := ag2.HistoryTurns()
	if len(turns) != 1 || len(turns[0].UserTexts()) != 1 || turns[0].UserTexts()[0] != "正常问题" {
		t.Errorf("被拦截引导不应进入摘要: %+v", turns)
	}
	for _, m := range ag2.msgsSnapshot() {
		if m.OfUser != nil && strings.Contains(m.OfUser.Content.OfString.Value, "敏感") {
			t.Error("被拦截引导不应进入对话历史")
		}
	}
}

// TestSteerEmptyRejected 断言空白输入即使回合活跃也被拒绝。
func TestSteerEmptyRejected(t *testing.T) {
	var mu sync.Mutex
	var steerErr error
	var ag *Agent
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		cur := ag
		mu.Unlock()
		err := cur.Steer("   ")
		mu.Lock()
		steerErr = err
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatCompletionJSON("完成"))
	}))
	defer srv.Close()
	mu.Lock()
	ag = buildRunTestAgent(t, srv.URL)
	ag.bindSession(session.NewSessionID(), nil, nil)
	mu.Unlock()
	ag.Run(context.Background(), "正常问题")
	mu.Lock()
	err := steerErr
	mu.Unlock()
	if err == nil || !strings.Contains(err.Error(), "消息不能为空") {
		t.Errorf("空引导消息错误 = %v", err)
	}
}

// TestDisplayPromptRecordedSeparatelyFromModelInput 断言斜杠指令展开后的模型输入
// 与用户原始输入分离：模型收到展开文本，回合/引导摘要保留原始输入，事件展示原文。
func TestDisplayPromptRecordedSeparatelyFromModelInput(t *testing.T) {
	var mu sync.Mutex
	var bodies [][]byte
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if calls.Add(1) == 1 {
			fmt.Fprint(w, toolCallCompletionJSON("call_1", "steer_trigger", "{}"))
			return
		}
		fmt.Fprint(w, chatCompletionJSON("完成"))
	}))
	defer srv.Close()

	ag := buildRunTestAgent(t, srv.URL)
	var turnStartText string
	ag.SetOnEvent(func(ev AgentEvent) {
		if ev.Kind == EventTurnStart {
			mu.Lock()
			turnStartText = ev.Text
			mu.Unlock()
		}
	})
	tool := &steerTriggerTool{ag: ag, text: "展开后的引导", display: "/demo:review 追加"}
	ag.tools.Register(tool)
	ag.bindSession(session.NewSessionID(), nil, nil)

	ag.RunWithDisplay(context.Background(), "展开后的提示词", "/demo:review 原始", nil)
	if err := tool.steerErr(); err != nil {
		t.Fatalf("SteerDisplay 失败: %v", err)
	}

	mu.Lock()
	if len(bodies) != 2 {
		mu.Unlock()
		t.Fatalf("LLM 请求数 = %d, want 2", len(bodies))
	}
	firstReq := decodeSteerRequest(t, bodies[0])
	secondReq := decodeSteerRequest(t, bodies[1])
	evText := turnStartText
	mu.Unlock()
	if got := lastUserContent(firstReq); got != "展开后的提示词" {
		t.Errorf("模型收到的首轮输入 = %q, want 展开文本", got)
	}
	if got := lastUserContent(secondReq); !strings.Contains(got, "展开后的引导") || !strings.Contains(got, "不是新的独立问题") {
		t.Errorf("模型收到的引导输入应包含展开文本与插话引导: %q", got)
	}
	if evText != "/demo:review 原始" {
		t.Errorf("EventTurnStart 应展示原始输入，got %q", evText)
	}
	turns := ag.HistoryTurns()
	if len(turns) != 1 || len(turns[0].UserTexts()) != 2 || turns[0].UserTexts()[0] != "/demo:review 原始" || turns[0].UserTexts()[1] != "/demo:review 追加" {
		t.Fatalf("回合摘要应保留各自原始输入: %+v", turns)
	}
}
