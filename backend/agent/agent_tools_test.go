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
)

// 主 Agent 专属工具（ask_user 等）经 RegisterTool 挂到本 Agent 的克隆表：
// 挂上即可被分发执行，且不影响共享注册表。
// 不泄漏进共享表的部分由 backend/system_tools_test.go 锁定；
// 此处在最近的可观察面锁定「挂载成功 + 无通道降级不阻塞」。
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

// 设置页禁用工具后，执行层与子代理工具表都必须生效：
// 只在组装工具列表时过滤，模型臆造或从历史恢复的工具名仍会被执行。
func TestDisabledToolBlockedAtExecution(t *testing.T) {
	cfg := config.LoadConfigFrom(filepath.Join(t.TempDir(), "config.json"))
	if err := cfg.SetToolEnabled("bash", false); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	a := &Agent{cfg: cfg, tools: tools.NewToolRegistry(), subTools: tools.NewToolRegistry()}
	tools.RegisterWorkspaceTools(a.tools, dir)
	tools.RegisterWorkspaceTools(a.subTools, dir)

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
	if _, handled := a.runSubagentToolCall(context.Background(), "sub-1",
		fakeToolCall("bash", `{"command":"echo hi"}`)); !handled {
		t.Fatal("子代理禁用工具应回填拒绝结果，保证协议配对")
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
