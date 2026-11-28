package backend

import (
	"context"
	"testing"
	"time"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/tools"
)

// todo 按回合：用户主动 Submit 从空清单开始，上一回合完成的计划不再留在侧栏。
// 用 runTurn 桩避免真实 LLM，只验证派发前置行为。
func TestTodoClearedOnSubmit(t *testing.T) {
	sys := &System{
		ctx:   context.Background(),
		todos: tools.NewTodoStore(),
		hooks: hooks.NewHookSystem(),
		agent: &agent.Agent{},
	}
	e := NewTurnEngine(sys)
	e.runTurn = func(ctx context.Context, input string) {}

	// 先放一份上一回合的已完成计划
	sys.todos.Set([]tools.Todo{{Content: "旧任务", Status: "completed"}})

	// 用户主动回合：应清空 todo
	if !e.Submit("新任务") {
		t.Fatal("Submit 应成功")
	}
	e.Wait(time.Second)
	if got := sys.todos.Snapshot(); len(got) != 0 {
		t.Fatalf("用户回合应清空 todo，得到 %+v", got)
	}
}
