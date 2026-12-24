package backend

import (
	"context"
	"desktop-agent/backend/agent"
	"testing"
	"time"

	"desktop-agent/backend/plan"
)

// todo 按回合：用户主动 Submit 从空清单开始，上一回合完成的计划不保留在侧栏。
// 用 runTurn 桩避免真实 LLM，只验证派发前置行为。
func TestTodoClearedOnSubmit(t *testing.T) {
	todos := plan.NewStore()
	e := NewTurnEngine(TurnDeps{
		Ctx:     context.Background(),
		Todos:   todos,
		RunTurn: func(ctx context.Context, input string, _ []agent.Attachment) {},
	})

	// 先放一份上一回合的已完成计划。
	todos.Set([]plan.Todo{{Content: "旧任务", Status: "completed"}})

	// 用户主动回合：应清空 todo。
	if !e.Submit("新任务") {
		t.Fatal("Submit 应成功")
	}
	e.Wait(time.Second)
	if got := todos.Snapshot(); len(got) != 0 {
		t.Fatalf("用户回合应清空 todo，得到 %+v", got)
	}
}
