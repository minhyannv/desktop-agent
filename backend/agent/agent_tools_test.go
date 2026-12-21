package agent

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openai/openai-go/v3"

	"desktop-agent/backend/config"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/tools"
	"desktop-agent/backend/workspace"
)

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
	tools.RegisterWorkspaceTools(a.tools, workspace.NewRoot(dir, workspace.Options{}))
	tools.RegisterWorkspaceTools(a.subTools, workspace.NewRoot(dir, workspace.Options{}))

	for _, def := range a.subToolDefinitions() {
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
