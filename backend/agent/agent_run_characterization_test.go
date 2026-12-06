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
)

// 本文件是 Run 的表征测试：锁住回合的可观察行为契约
// （回合摘要、消息协议配对、拦截与失败路径、回合级状态复位）。
// Run 已拆到 turn.go 的分层方法里，改任何一层都先跑这里。
// 断言的是「现在实际怎么做」，不是「理想中应该怎么做」。

const emptyChoicesResponse = `{"id":"c1","object":"chat.completion","created":1,"model":"m","choices":[],"usage":{}}`

func newCountingFinalServer(content string) (*httptest.Server, *atomic.Int32) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatCompletionJSON(content))
	}))
	return srv, &calls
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

// 正常回合：一次 LLM 调用、落一条 done 摘要、历史消息顺序固定、
// 回合级状态（turnActive / turnModel / turnCtx）在返回前全部复位。
func TestRunHappyPathLocksDownTurnContract(t *testing.T) {
	memSrv, _ := newMemoryCounter()
	defer memSrv.Close()
	mainSrv, calls := newCountingFinalServer("完成")
	defer mainSrv.Close()

	ag := buildRunTestAgent(t, mainSrv.URL, memSrv.URL)
	ag.bindSession(session.NewSessionID(), nil, nil)

	ag.Run(context.Background(), "你好")

	if got := calls.Load(); got != 1 {
		t.Errorf("主 LLM 调用数=%d, want 1", got)
	}
	turns := ag.HistoryTurns()
	if len(turns) != 1 {
		t.Fatalf("回合摘要数=%d, want 1", len(turns))
	}
	if turns[0].Result != "done" || turns[0].Prompt != "你好" || turns[0].Final != "完成" {
		t.Errorf("回合摘要不符: %+v", turns[0])
	}
	if ag.turnActive.Load() {
		t.Error("turnActive 未在回合结束时复位")
	}
	if ag.turnModel != "" {
		t.Error("回合绑定的模型未在回合结束时清空")
	}
	if ag.turnCtx != nil {
		t.Error("回合 ctx 未在回合结束时复位")
	}
	if got := strings.Join(characterizationRoles(ag.msgsSnapshot()), ","); got != "user,assistant" {
		t.Errorf("消息角色序列=%q, want user,assistant", got)
	}
}

// 多轮工具调用：assistant(tool_calls) 与 tool result 必须严格交替配对，
// 工具步骤落进回合摘要。这是拆分 Run 循环时最容易破坏的协议契约。
func TestRunToolLoopKeepsMessagePairing(t *testing.T) {
	memSrv, _ := newMemoryCounter()
	defer memSrv.Close()
	var calls atomic.Int32
	mainSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch calls.Add(1) {
		case 1:
			fmt.Fprint(w, toolCallCompletionJSON("call_1", "memory_write", memoryWriteUpsertArgs))
		case 2:
			fmt.Fprint(w, toolCallCompletionJSON("call_2", "memory_write", memoryWriteUpsertArgs))
		default:
			fmt.Fprint(w, chatCompletionJSON("完成"))
		}
	}))
	defer mainSrv.Close()

	ag := buildRunTestAgent(t, mainSrv.URL, memSrv.URL)
	ag.tools.Register(tools.NewMemoryWriteTool(stubMemoryWriter{}))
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
	if len(turns[0].Steps) != 2 {
		t.Errorf("工具步骤数=%d, want 2", len(turns[0].Steps))
	}
	// toolEventStatus 把 ToolStatusSuccess 映射成前端事件口径的 "completed"，
	// 不是 "success"：记录实际行为，重构后不得悄悄改名。
	for i, step := range turns[0].Steps {
		if step.Status != "completed" {
			t.Errorf("步骤 %d 状态=%q, want completed", i, step.Status)
		}
	}
}

// 提交时拦截：输入既不发给模型，也不入历史、不落回合摘要。
func TestRunBlockedPromptLeavesNoTrace(t *testing.T) {
	memSrv, _ := newMemoryCounter()
	defer memSrv.Close()
	mainSrv, calls := newCountingFinalServer("不应到达")
	defer mainSrv.Close()

	ag := buildRunTestAgent(t, mainSrv.URL, memSrv.URL)
	ag.hooks.RegisterUserPromptSubmit(func(prompt string) string { return "敏感词拦截" })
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

// 未配置模型：在发出任何请求之前以 error 结束，并给出可读提示。
func TestRunNoModelFailsWithoutCallingLLM(t *testing.T) {
	memSrv, _ := newMemoryCounter()
	defer memSrv.Close()
	mainSrv, calls := newCountingFinalServer("不应到达")
	defer mainSrv.Close()

	ag := buildRunTestAgent(t, mainSrv.URL, memSrv.URL)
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

// 200 + 空 choices 的异常端点：以 error 收尾而不是 panic 拖垮进程。
func TestRunEmptyChoicesFailsGracefully(t *testing.T) {
	memSrv, _ := newMemoryCounter()
	defer memSrv.Close()
	mainSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, emptyChoicesResponse)
	}))
	defer mainSrv.Close()

	ag := buildRunTestAgent(t, mainSrv.URL, memSrv.URL)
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

// 回合级恢复状态在每回合起点复位：跨回合携带会让升级态永久化、
// 续写额度提前耗尽、应急裁剪终身失效。拆 Run 时这行很容易被漏掉。
func TestRunResetsRecoveryScopesAtTurnStart(t *testing.T) {
	memSrv, _ := newMemoryCounter()
	defer memSrv.Close()
	mainSrv := finalAnswerServer()
	defer mainSrv.Close()

	ag := buildRunTestAgent(t, mainSrv.URL, memSrv.URL)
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
