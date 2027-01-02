package backend

import (
	"context"
	"testing"
	"time"

	"desktop-agent/backend/agent"
)

// 会话回合运行期间：同会话拒绝再次提交与删除，但其它会话仍可创建与并行运行，
// 回合结束后运行中的会话恢复可删除。
func TestFacadeSessionOpsRejectedWhileTurnDispatched(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)
	wsID := sys.Workspaces()[0].ID
	entered := make(chan struct{})
	release := make(chan struct{})
	meta, err := sys.NewSession(wsID, false)
	if err != nil {
		t.Fatal(err)
	}
	sys.runtimes[meta.ID] = &sessionRuntime{
		engine: NewTurnEngine(TurnDeps{
			Ctx: sys.ctx,
			RunTurn: func(ctx context.Context, input string, _ []agent.Attachment) {
				close(entered)
				<-release
			},
		}),
	}
	if !sys.Submit(meta.ID, "运行中的回合") {
		t.Fatal("Submit 应成功")
	}
	if sys.Submit(meta.ID, "并发提交") {
		t.Error("同一会话进行中应拒绝再次提交")
	}
	if err := sys.DeleteSession(meta.ID, false); err == nil {
		t.Error("运行中的会话应拒绝删除")
	}

	other, err := sys.NewSession(wsID, false)
	if err != nil {
		t.Fatalf("运行中仍应允许新建并行会话: %v", err)
	}
	released := make(chan struct{})
	sys.runtimes[other.ID] = &sessionRuntime{
		engine: NewTurnEngine(TurnDeps{
			Ctx: sys.ctx,
			RunTurn: func(ctx context.Context, input string, _ []agent.Attachment) {
				close(released)
			},
		}),
	}
	if !sys.Submit(other.ID, "并行回合") {
		t.Error("不同会话应允许并行提交")
	}
	select {
	case <-released:
	case <-time.After(2 * time.Second):
		t.Fatal("并行会话回合未执行")
	}

	<-entered
	close(release)
	sys.runtimes[meta.ID].engine.Wait(2 * time.Second)
	sys.runtimes[other.ID].engine.Wait(2 * time.Second)

	if err := sys.DeleteSession(meta.ID, false); err != nil {
		t.Errorf("回合结束后应允许删除会话: %v", err)
	}
}
