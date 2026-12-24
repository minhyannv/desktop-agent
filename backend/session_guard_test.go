package backend

import (
	"context"
	"desktop-agent/backend/agent"
	"testing"
	"time"
)

// Submit 返回后到回合 goroutine 真正进入 Run 之间存在窗口；期间会话切换/删除/分支
// 必须凭引擎回合锁拒绝，不能因 turnActive 尚未置位而放行串改会话。
func TestFacadeSessionOpsRejectedWhileTurnDispatched(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)
	entered := make(chan struct{})
	release := make(chan struct{})
	sys.engine = NewTurnEngine(TurnDeps{
		Ctx: sys.ctx,
		RunTurn: func(ctx context.Context, input string, _ []agent.Attachment) {
			close(entered)
			<-release
		},
	})
	if !sys.Submit("运行中的回合") {
		t.Fatal("Submit 应成功")
	}
	id := sys.SessionID()
	if got := sys.NewSession(); got != "" {
		t.Errorf("回合派发后立即新建会话应被拒绝，got %q", got)
	}
	if sys.SwitchSession(id) {
		t.Error("回合派发后立即切换会话应被拒绝")
	}
	if sys.DeleteSession(id) {
		t.Error("回合派发后立即删除会话应被拒绝")
	}
	if _, err := sys.BranchSession(0); err == nil {
		t.Error("回合派发后立即创建分支应被拒绝")
	}
	<-entered
	close(release)
	sys.engine.Wait(2 * time.Second)

	if got := sys.NewSession(); got == "" {
		t.Error("回合结束后应允许新建会话")
	}
}
