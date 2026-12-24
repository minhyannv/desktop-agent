package backend

import (
	"context"
	"desktop-agent/backend/agent"
	"os"
	"path/filepath"
	"testing"
	"time"

	"desktop-agent/backend/cron"
	"desktop-agent/backend/plan"
	"desktop-agent/backend/safego"
	"desktop-agent/backend/workspace"
)

func TestSystemSwitchWorkspacePersistsAndUpdatesRecent(t *testing.T) {
	base := t.TempDir()
	dataDir := filepath.Join(base, "data")
	a := filepath.Join(base, "a")
	b := filepath.Join(base, "b")
	for _, d := range []string{dataDir, a, b} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	statePath := filepath.Join(dataDir, "workspace.json")
	ws := workspace.NewRoot(a, workspace.Options{StatePath: statePath, DataDir: dataDir})
	sys := &System{ws: ws}

	if err := sys.SwitchWorkspace(filepath.Join(base, "missing")); err == nil {
		t.Error("切换到不存在的目录应失败")
	}
	if err := sys.SwitchWorkspace(dataDir); err == nil {
		t.Error("切换到数据目录应失败")
	}
	if err := sys.SwitchWorkspace(b); err != nil {
		t.Fatalf("合法目录切换失败: %v", err)
	}
	wantB, _ := workspace.CanonicalDir(b)
	wantA, _ := workspace.CanonicalDir(a)
	if got := sys.currentWorkspace(); got != wantB {
		t.Errorf("当前工作区 = %q, want %q", got, wantB)
	}
	if recent := sys.RecentWorkspaces(); len(recent) != 1 || recent[0] != wantA {
		t.Errorf("最近工作区 = %v, want [%q]", recent, wantA)
	}

	// 持久化状态可由 LoadRoot 在重启时恢复。
	loaded := workspace.LoadRoot(a, workspace.Options{StatePath: statePath, DataDir: dataDir})
	if got := loaded.Current(); got != wantB {
		t.Errorf("重启恢复的当前工作区 = %q, want %q", got, wantB)
	}
	if recent := loaded.Recent(); len(recent) != 1 || recent[0] != wantA {
		t.Errorf("重启恢复的最近工作区 = %v, want [%q]", recent, wantA)
	}
}

func TestSystemSwitchWorkspaceRejectedWhileTurnRunning(t *testing.T) {
	base := t.TempDir()
	a := filepath.Join(base, "a")
	b := filepath.Join(base, "b")
	for _, d := range []string{a, b} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	ws := workspace.NewRoot(a, workspace.Options{})
	sys := &System{ws: ws, ctx: context.Background(), todos: plan.NewStore()}

	entered := make(chan struct{})
	release := make(chan struct{})
	engine := NewTurnEngine(TurnDeps{
		Ctx:   sys.ctx,
		Todos: sys.todos,
		RunTurn: func(ctx context.Context, input string, _ []agent.Attachment) {
			close(entered)
			<-release
		},
	})
	sys.engine = engine
	if !engine.Submit("运行中的回合") {
		t.Fatal("Submit 应成功")
	}
	// Submit 返回时回合锁已被持有（即使 goroutine 尚未进入 runTurn），切换也必须拒绝。
	if err := sys.SwitchWorkspace(b); err == nil {
		t.Error("回合派发后立即切换工作区应被拒绝")
	}
	<-entered
	if err := sys.SwitchWorkspace(b); err == nil {
		t.Error("回合运行中切换工作区应被拒绝")
	}
	close(release)
	engine.Wait(2 * time.Second)

	if err := sys.SwitchWorkspace(b); err != nil {
		t.Fatalf("回合结束后应允许切换: %v", err)
	}
}

// blockingCronExecutor 阻塞在 RunJob 中，用于模拟定时任务正在执行。
type blockingCronExecutor struct {
	started chan struct{}
	release chan struct{}
}

func (b *blockingCronExecutor) RunJob(ctx context.Context, job cron.CronJob) cron.RunResult {
	close(b.started)
	<-b.release
	return cron.RunResult{TurnStatus: "done"}
}

func TestSystemSwitchWorkspaceRejectedWhileCronRunning(t *testing.T) {
	base := t.TempDir()
	a := filepath.Join(base, "a")
	b := filepath.Join(base, "b")
	for _, d := range []string{a, b} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	exec := &blockingCronExecutor{started: make(chan struct{}), release: make(chan struct{})}
	runner := cron.NewRunner(exec, context.Background(), filepath.Join(base, "runs"))
	ws := workspace.NewRoot(a, workspace.Options{})
	sys := &System{ws: ws, cronR: runner}

	done := make(chan struct{})
	safego.Go("test.cron.run", func() {
		defer close(done)
		runner.Execute(cron.CronJob{ID: "j1", Prompt: "任务"})
	})
	<-exec.started
	if err := sys.SwitchWorkspace(b); err == nil {
		t.Error("定时任务运行中切换工作区应被拒绝")
	}
	close(exec.release)
	<-done
	if err := sys.SwitchWorkspace(b); err != nil {
		t.Fatalf("定时任务结束后应允许切换: %v", err)
	}
}
