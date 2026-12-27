package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"desktop-agent/backend/config"
	"desktop-agent/backend/session"
	"desktop-agent/backend/tools"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

const emptyChoicesResponse = `{"id":"c1","object":"chat.completion","created":1,"model":"m","choices":[],"usage":{}}`

// finalAnswerServer 返回总是给出固定最终回复的 LLM 桩。
func finalAnswerServer() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatCompletionJSON("最终回复"))
	}))
}

// newCountingFinalServer 返回固定最终回复并统计调用次数的 LLM 桩。
func newCountingFinalServer(content string) (*httptest.Server, *atomic.Int32) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatCompletionJSON(content))
	}))
	return srv, &calls
}

// toolCallCompletionJSON 构造携带单个 function tool_call 的响应体。
func toolCallCompletionJSON(id, name, args string) string {
	return fmt.Sprintf(`{"id":"c1","object":"chat.completion","created":1,"model":"m",`+
		`"choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant",`+
		`"tool_calls":[{"id":%q,"type":"function","function":{"name":%q,"arguments":%s}}]}}],"usage":{}}`,
		id, name, args)
}

// echoTool 是工具环表征测试的最小桩工具：执行即原样返回参数。
// 测试关心的是消息配对协议本身，不需要真实域工具的副作用。
type echoTool struct{}

func (echoTool) Name() string        { return "echo" }
func (echoTool) Description() string { return "原样返回参数，仅用于测试" }

func (echoTool) Definition() openai.ChatCompletionToolUnionParam {
	return openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
		Name:        "echo",
		Description: openai.String("原样返回参数，仅用于测试"),
		Parameters:  shared.FunctionParameters{"type": "object", "properties": map[string]any{}},
	})
}

func (echoTool) Execute(args string) (string, tools.ToolStatus) {
	return args, tools.ToolStatusSuccess
}

func characterizationRole(m openai.ChatCompletionMessageParamUnion) string {
	switch {
	case m.OfUser != nil:
		return "user"
	case m.OfAssistant != nil:
		return "assistant"
	case m.OfTool != nil:
		return "tool"
	case m.OfSystem != nil:
		return "system"
	}
	return "?"
}

func characterizationRoles(msgs []openai.ChatCompletionMessageParamUnion) []string {
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, characterizationRole(m))
	}
	return out
}

// TestRunHappyPathLocksDownTurnContract 断言正常回合落一条 done 摘要、消息顺序固定，
// 且回合级状态（turnActive / turnModel / turnCtx）在返回前全部复位。
func TestRunHappyPathLocksDownTurnContract(t *testing.T) {
	mainSrv, calls := newCountingFinalServer("完成")
	defer mainSrv.Close()

	ag := buildRunTestAgent(t, mainSrv.URL)
	ag.bindSession(session.NewSessionID(), nil, nil)

	ag.Run(context.Background(), "你好")

	if got := calls.Load(); got != 1 {
		t.Errorf("主 LLM 调用数=%d, want 1", got)
	}
	turns := ag.HistoryTurns()
	if len(turns) != 1 {
		t.Fatalf("回合摘要数=%d, want 1", len(turns))
	}
	if turns[0].Result != "done" || len(turns[0].UserTexts()) != 1 || turns[0].UserTexts()[0] != "你好" || turns[0].Final != "完成" {
		t.Errorf("回合摘要不符: %+v", turns[0])
	}
	if ag.turnActive.Load() {
		t.Error("turnActive 未在回合结束时复位")
	}
	if ag.turnCtx != nil {
		t.Error("回合 ctx 未在回合结束时复位")
	}
	if got := strings.Join(characterizationRoles(ag.msgsSnapshot()), ","); got != "user,assistant" {
		t.Errorf("消息角色序列=%q, want user,assistant", got)
	}
}

// TestRunToolLoopKeepsMessagePairing 断言多轮工具调用中 assistant(tool_calls) 与 tool result 严格交替配对，
// 且工具步骤落入回合摘要。
func TestRunToolLoopKeepsMessagePairing(t *testing.T) {
	var calls atomic.Int32
	mainSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch calls.Add(1) {
		case 1:
			fmt.Fprint(w, toolCallCompletionJSON("call_1", "echo", "{}"))
		case 2:
			fmt.Fprint(w, toolCallCompletionJSON("call_2", "echo", "{}"))
		default:
			fmt.Fprint(w, chatCompletionJSON("完成"))
		}
	}))
	defer mainSrv.Close()

	ag := buildRunTestAgent(t, mainSrv.URL)
	ag.tools.Register(echoTool{})
	ag.bindSession(session.NewSessionID(), nil, nil)

	ag.Run(context.Background(), "跑两次工具")

	want := "user,assistant,tool,assistant,tool,assistant"
	if got := strings.Join(characterizationRoles(ag.msgsSnapshot()), ","); got != want {
		t.Errorf("消息角色序列=%q, want %s", got, want)
	}
	turns := ag.HistoryTurns()
	if len(turns) != 1 || turns[0].Result != "done" {
		t.Fatalf("回合摘要不符: %+v", turns)
	}
	steps := turns[0].ToolSteps()
	if len(steps) != 2 {
		t.Errorf("工具步骤数=%d, want 2", len(steps))
	}
	// toolEventStatus 把 ToolStatusSuccess 映射为前端口径的 completed，而非 success。
	for i, step := range steps {
		if step.Status != "completed" {
			t.Errorf("步骤 %d 状态=%q, want completed", i, step.Status)
		}
	}
	// 时间线应保持 user → tool → tool 顺序。
	if len(turns[0].Items) != 3 || turns[0].Items[0].Kind != session.TurnItemKindUser || turns[0].Items[1].Kind != session.TurnItemKindTool || turns[0].Items[2].Kind != session.TurnItemKindTool {
		t.Errorf("时间线顺序不符: %+v", turns[0].Items)
	}
}

// TestRunBlockedPromptLeavesNoTrace 断言被拦截输入不发给模型、不入历史、不落回合摘要。
func TestRunBlockedPromptLeavesNoTrace(t *testing.T) {
	mainSrv, calls := newCountingFinalServer("不应到达")
	defer mainSrv.Close()

	ag, _, h := buildRunTestAgentWith(t, mainSrv.URL)
	h.RegisterUserPromptSubmit(func(prompt string) string { return "敏感词拦截" })
	ag.bindSession(session.NewSessionID(), nil, nil)

	ag.Run(context.Background(), "被拦的输入")

	if got := calls.Load(); got != 0 {
		t.Errorf("被拦截输入仍触发了 %d 次 LLM 调用", got)
	}
	if got := len(ag.HistoryTurns()); got != 0 {
		t.Errorf("被拦截回合产生了 %d 条摘要, want 0", got)
	}
	for _, m := range ag.msgsSnapshot() {
		if m.OfUser != nil {
			t.Error("被拦截的输入不应进入消息历史")
		}
	}
}

// TestRunNoModelFailsWithoutCallingLLM 断言未配置模型时在发出请求前以 error 结束并给出可读提示。
func TestRunNoModelFailsWithoutCallingLLM(t *testing.T) {
	mainSrv, calls := newCountingFinalServer("不应到达")
	defer mainSrv.Close()

	ag := buildRunTestAgent(t, mainSrv.URL)
	ag.cfg = config.LoadConfigFrom(filepath.Join(t.TempDir(), "config.json"))
	ag.bindSession(session.NewSessionID(), nil, nil)

	ag.Run(context.Background(), "你好")

	if got := calls.Load(); got != 0 {
		t.Errorf("未配置模型仍触发了 %d 次 LLM 调用", got)
	}
	turns := ag.HistoryTurns()
	if len(turns) != 1 || turns[0].Result != "error" {
		t.Fatalf("回合摘要不符: %+v", turns)
	}
	if !strings.Contains(turns[0].Error, "尚未配置模型") {
		t.Errorf("错误文本=%q, 应提示配置模型", turns[0].Error)
	}
}

// TestRunEmptyChoicesFailsGracefully 断言空 choices 响应以 error 收尾而非 panic。
func TestRunEmptyChoicesFailsGracefully(t *testing.T) {
	mainSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, emptyChoicesResponse)
	}))
	defer mainSrv.Close()

	ag := buildRunTestAgent(t, mainSrv.URL)
	ag.bindSession(session.NewSessionID(), nil, nil)

	ag.Run(context.Background(), "你好")

	turns := ag.HistoryTurns()
	if len(turns) != 1 || turns[0].Result != "error" {
		t.Fatalf("空 choices 应以 error 收尾, got %+v", turns)
	}
	if !strings.Contains(turns[0].Error, "空 choices") {
		t.Errorf("错误文本=%q, 应说明空 choices", turns[0].Error)
	}
}

// TestRunResetsRecoveryScopesAtTurnStart 断言回合级恢复状态在每回合起点复位，不跨回合携带。
func TestRunResetsRecoveryScopesAtTurnStart(t *testing.T) {
	mainSrv := finalAnswerServer()
	defer mainSrv.Close()

	ag := buildRunTestAgent(t, mainSrv.URL)
	ag.bindSession(session.NewSessionID(), nil, nil)
	ag.recoveryState.SetEscalated()
	ag.recoveryState.IncrRecoveryCount()
	ag.recoveryState.MarkTailTrimAttempted()

	ag.Run(context.Background(), "你好")

	if ag.recoveryState.HasEscalated() {
		t.Error("hasEscalated 未在回合起点复位")
	}
	if got := ag.recoveryState.RecoveryCount(); got != 0 {
		t.Errorf("recoveryCount=%d, want 0", got)
	}
	if ag.recoveryState.HasAttemptedTailTrim() {
		t.Error("hasAttemptedTailTrim 未在回合起点复位")
	}
}
