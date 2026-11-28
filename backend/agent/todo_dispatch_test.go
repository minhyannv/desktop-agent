package agent

import (
	"strings"
	"testing"

	"desktop-agent/backend/plan"
	"desktop-agent/backend/tools"
)

func TestBindAgentToolsUsesOwnTodoStore(t *testing.T) {
	shared := plan.NewStore()
	base := tools.NewToolRegistry()
	base.Register(tools.NewTodoWriteToolWithStore(shared))

	own := plan.NewStore()
	reset := false
	got := bindAgentTools(base, own, func() { reset = true })

	out, status := got.Get("todo_write").Execute(`{"todos":[{"content":"只写本代理","status":"pending"}]}`)
	if status != tools.ToolStatusSuccess {
		t.Fatalf("todo_write 执行失败: %s", out)
	}
	if !reset {
		t.Error("todo_write 成功写入后应重置 nag 计数")
	}
	if len(own.Snapshot()) != 1 {
		t.Fatalf("本代理 store 应写入 1 项，实际 %d", len(own.Snapshot()))
	}
	if len(shared.Snapshot()) != 0 {
		t.Fatalf("共享 store 不应被本代理写入，实际 %d 项", len(shared.Snapshot()))
	}
	if strings.Contains(out, "Error") {
		t.Errorf("不应返回错误: %s", out)
	}
}
