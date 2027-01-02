package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openai/openai-go/v3"

	"desktop-agent/backend/config"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/session"
	"desktop-agent/backend/tools"
	"desktop-agent/backend/workspace"
)

// 记忆总开关关闭时所有 memory_* 工具在开关判定层停用，其他工具不受影响。
func TestMemorySwitchDisablesMemoryTools(t *testing.T) {
	cfg := config.LoadConfigFrom(filepath.Join(t.TempDir(), "config.json"))
	a := &Agent{cfg: cfg}
	for _, name := range []string{"memory_write", "memory_read"} {
		if !a.toolEnabled(name) {
			t.Fatalf("默认开启时 %q 应可用", name)
		}
	}
	if err := cfg.SetMemoryEnabled(false); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"memory_write", "memory_read"} {
		if a.toolEnabled(name) {
			t.Errorf("记忆功能关闭后 %q 应停用", name)
		}
	}
	if !a.toolEnabled("bash") {
		t.Error("关闭记忆不应影响其他工具")
	}
}

// TestRegisterToolAttachesMainOnlyTool 断言专属工具经 RegisterTool 挂到本 Agent 克隆表后即可执行，
// 且无 UI 通道时 ask_user 降级为可继续结果而不阻塞。
func TestRegisterToolAttachesMainOnlyTool(t *testing.T) {
	a := &Agent{tools: tools.NewToolRegistry()}
	a.RegisterTool(tools.NewAskUserTool(nil))

	askUser := a.tools.Get("ask_user")
	if askUser == nil {
		t.Fatal("ask_user 未挂到 Agent 工具表，模型无法向用户征询")
	}
	out, status := askUser.Execute(`{"question":"选哪个？","options":["甲","乙"]}`)
	if status != tools.ToolStatusSuccess || !strings.Contains(out, "基于已有信息继续") {
		t.Fatalf("无 UI 通道时 ask_user 应降级为可继续的结果，status=%q out=%q", status, out)
	}
}

// TestDisabledToolBlockedAtExecution 断言禁用工具在执行层与子代理工具表均被拦截，
// 不只依赖组装工具列表时的过滤。
func TestDisabledToolBlockedAtExecution(t *testing.T) {
	cfg := config.LoadConfigFrom(filepath.Join(t.TempDir(), "config.json"))
	if err := cfg.SetToolEnabled("bash", false); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	a := &Agent{cfg: cfg, tools: tools.NewToolRegistry(), subTools: tools.NewToolRegistry()}
	tools.RegisterWorkspaceTools(a.tools, workspace.Static(dir))
	tools.RegisterWorkspaceTools(a.subTools, workspace.Static(dir))

	for _, def := range subToolDefinitionsForTest(a) {
		data, _ := json.Marshal(def)
		if strings.Contains(string(data), `"bash"`) {
			t.Error("子代理工具表仍含有已禁用的 bash")
		}
	}
	out, status := a.runForegroundTool(context.Background(),
		&hooks.ToolCallCtx{Name: "bash"}, `{"command":"echo hi"}`, nil, nil)
	if status != tools.ToolStatusError || !strings.Contains(out, "disabled") {
		t.Fatalf("禁用工具应被拒绝，status=%q out=%q", status, out)
	}
	if out := a.runSubagentToolCall(context.Background(), "sub-1",
		fakeToolCall("bash", `{"command":"echo hi"}`), nil, nil, nil); !strings.Contains(out, "disabled") {
		t.Fatalf("子代理禁用工具应回填拒绝结果，保证协议配对，got %q", out)
	}
}

func fakeToolCall(name, args string) openai.ChatCompletionMessageToolCallUnion {
	return openai.ChatCompletionMessageToolCallUnion{
		ID:   "call-1",
		Type: "function",
		Function: openai.ChatCompletionMessageFunctionToolCallFunction{
			Name: name, Arguments: args,
		},
	}
}

type panicTool struct{ name string }

func (p panicTool) Name() string        { return p.name }
func (p panicTool) Description() string { return "always panics" }
func (p panicTool) Definition() openai.ChatCompletionToolUnionParam {
	return openai.ChatCompletionToolUnionParam{
		OfFunction: &openai.ChatCompletionFunctionToolParam{
			Function: openai.FunctionDefinitionParam{Name: p.name, Parameters: map[string]any{"type": "object"}},
		},
	}
}
func (p panicTool) Execute(string) (string, tools.ToolStatus) { panic("boom") }

// 工具 panic 必须转为带 callID 的错误结果：顺序路径不崩回合，并行路径不产生空 tool_call_id 消息。
func TestToolPanicReturnsErrorResultWithCallID(t *testing.T) {
	reg := tools.NewToolRegistry()
	reg.Register(panicTool{name: "boom"})
	a := &Agent{tools: reg, subTools: tools.NewToolRegistry()}

	out, status := a.runForegroundTool(context.Background(),
		&hooks.ToolCallCtx{Name: "boom"}, `{}`, map[string]any{}, nil)
	if status != tools.ToolStatusError || !strings.Contains(out, "panicked") {
		t.Fatalf("runForegroundTool panic 应转为错误结果: status=%q out=%q", status, out)
	}

	msg := openai.ChatCompletionMessage{ToolCalls: []openai.ChatCompletionMessageToolCallUnion{
		fakeToolCall("boom", `{}`),
	}}
	results, interrupted := a.dispatchToolCallsParallel(context.Background(), &turnState{}, msg, nil)
	if interrupted || len(results) != 1 {
		t.Fatalf("并行结果异常: interrupted=%v len=%d", interrupted, len(results))
	}
	toolMsg := results[0].OfTool
	if toolMsg == nil || toolMsg.ToolCallID != "call-1" {
		t.Fatalf("回填 ToolMessage 缺少 callID: %+v", results[0])
	}
	content := toolMsg.Content.OfString.Value
	if content == "" || !strings.Contains(content, "panicked") {
		t.Errorf("回填内容应为非空错误原因: %q", content)
	}
}

// concurrencyProbeTool 记录并发执行时的最大同时在飞数（验证串行调度）。
type concurrencyProbeTool struct {
	name      string
	active    atomic.Int32
	maxActive atomic.Int32
}

func (p *concurrencyProbeTool) Name() string        { return p.name }
func (p *concurrencyProbeTool) Description() string { return "并发探针" }
func (p *concurrencyProbeTool) Definition() openai.ChatCompletionToolUnionParam {
	return openai.ChatCompletionToolUnionParam{
		OfFunction: &openai.ChatCompletionFunctionToolParam{
			Function: openai.FunctionDefinitionParam{Name: p.name, Parameters: map[string]any{"type": "object"}},
		},
	}
}
func (p *concurrencyProbeTool) Execute(string) (string, tools.ToolStatus) {
	cur := p.active.Add(1)
	for {
		old := p.maxActive.Load()
		if cur <= old || p.maxActive.CompareAndSwap(old, cur) {
			break
		}
	}
	time.Sleep(30 * time.Millisecond)
	p.active.Add(-1)
	return "ok", tools.ToolStatusSuccess
}

// 同批出现多个 ask_user 时降级为串行执行：避免共用单例提问弹窗导致后者被静默取消。
func TestAskUserBatchRunsSerially(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if calls.Add(1) == 1 {
			fmt.Fprint(w, `{"id":"c1","object":"chat.completion","created":1,"model":"m",`+
				`"choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[`+
				`{"id":"a1","type":"function","function":{"name":"ask_user","arguments":"{}"}},`+
				`{"id":"a2","type":"function","function":{"name":"ask_user","arguments":"{}"}}`+
				`]}}],"usage":{}}`)
			return
		}
		fmt.Fprint(w, chatCompletionJSON("完成"))
	}))
	defer srv.Close()

	ag := buildRunTestAgent(t, srv.URL)
	probe := &concurrencyProbeTool{name: "ask_user"}
	ag.tools.Register(probe)
	ag.bindSession(session.NewSessionID(), nil, nil)

	ag.Run(context.Background(), "问两个问题")
	if got := probe.maxActive.Load(); got != 1 {
		t.Errorf("ask_user 同批应串行执行，最大并发 = %d, want 1", got)
	}
	var toolMsgs int
	for _, m := range ag.msgsSnapshot() {
		if m.OfTool != nil {
			toolMsgs++
		}
	}
	if toolMsgs != 2 {
		t.Errorf("两个 ask_user 都应有配对 tool 结果，got %d", toolMsgs)
	}
}

// subToolDefinitionsForTest 按工具开关导出子代理工具表定义，供测试断言禁用与权限裁剪。
func subToolDefinitionsForTest(a *Agent) []openai.ChatCompletionToolUnionParam {
	defs := make([]openai.ChatCompletionToolUnionParam, 0, len(a.subTools.Names()))
	for _, name := range a.subTools.Names() {
		tool := a.subTools.Get(name)
		if tool == nil || !a.toolEnabled(name) {
			continue
		}
		defs = append(defs, tool.Definition())
	}
	return defs
}
