package agent

import (
	"strings"
	"testing"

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
