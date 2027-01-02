package backend

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/config"
	"desktop-agent/backend/workspace"
)

// 当前会话模型不支持视觉时，带图片附件的提交在入口直接拒绝，不静默降级或建运行时。
func TestSubmitWithFilesRejectsNonVisionModel(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)
	ws := sys.Workspaces()[0]
	meta, err := sys.NewSession(ws.ID, false)
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	if err := sys.cfg.SetModels([]config.ModelConfig{{
		Name: "text-only", BaseURL: "https://example.com/v1", APIKey: "k",
	}}, "text-only"); err != nil {
		t.Fatalf("SetModels: %v", err)
	}
	dir := t.TempDir()
	png := filepath.Join(dir, "pic.png")
	pngData := append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, []byte("rest")...)
	if err := os.WriteFile(png, pngData, 0o600); err != nil {
		t.Fatal(err)
	}
	err = sys.SubmitWithFiles(meta.ID, "看图", []string{png})
	if err == nil || !strings.Contains(err.Error(), "不支持图片输入") {
		t.Fatalf("非视觉模型带图应拒绝: %v", err)
	}
	if rt := sys.peekRuntime(meta.ID); rt != nil {
		t.Errorf("入口拒绝不应创建运行时")
	}
}

// 工作区注册/重命名/移除通过门面持久化，移除时清理该工作区下的会话；
// 数据目录与不存在的路径拒绝注册。
func TestFacadeWorkspacesLifecycle(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)
	base := t.TempDir()
	b := filepath.Join(base, "b")
	if err := os.MkdirAll(b, 0o700); err != nil {
		t.Fatal(err)
	}

	ws, err := sys.CreateWorkspace(b)
	if err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}
	if !ws.IsGit {
		wantB, _ := workspace.CanonicalDir(b)
		if ws.Path != wantB {
			t.Errorf("工作区路径 = %q, want %q", ws.Path, wantB)
		}
	}
	if again, err := sys.CreateWorkspace(b); err != nil || again.ID != ws.ID {
		t.Errorf("重复注册同一目录应返回已有工作区: (%+v, %v)", again, err)
	}
	if _, err := sys.CreateWorkspace(filepath.Join(base, "missing")); err == nil {
		t.Error("不存在的目录应拒绝注册")
	}
	if _, err := sys.CreateWorkspace(sys.dataDir); err == nil {
		t.Error("数据目录应拒绝注册为工作区")
	}

	meta, err := sys.NewSession(ws.ID, false)
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	if err := sys.RemoveWorkspace(ws.ID); err != nil {
		t.Fatalf("RemoveWorkspace: %v", err)
	}
	for _, m := range sys.ListSessions() {
		if m.ID == meta.ID {
			t.Errorf("移除工作区后会话仍存在: %+v", m)
		}
	}
	if _, err := os.Stat(b); err != nil {
		t.Errorf("移除工作区不应删除磁盘目录: %v", err)
	}
	if err := sys.RemoveWorkspace(ws.ID); err == nil {
		t.Error("重复移除应失败")
	}
}

// 工作区下有运行中任务时拒绝移除工作区。
func TestRemoveWorkspaceRejectedWhileTaskRunning(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)
	wsID := sys.Workspaces()[0].ID
	meta, err := sys.NewSession(wsID, false)
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	release := make(chan struct{})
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
	if err := sys.RemoveWorkspace(wsID); err == nil {
		t.Error("工作区下有运行中任务时应拒绝移除")
	}
	<-entered
	close(release)
	sys.runtimes[meta.ID].engine.Wait(2 * time.Second)
	if err := sys.RemoveWorkspace(wsID); err != nil {
		t.Fatalf("任务结束后应允许移除工作区: %v", err)
	}
}

// Git 工作区的新会话按隔离策略创建 worktree：可查看差异、合并分支，删除会话时清理 worktree。
func TestFacadeGitWorktreeSessionLifecycle(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git 不可用")
	}
	repo := t.TempDir()
	runGit := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
		}
		return string(out)
	}
	runGit(repo, "init")
	runGit(repo, "config", "user.email", "test@example.com")
	runGit(repo, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(repo, "add", "README.md")
	runGit(repo, "commit", "-m", "init")

	sys := newFacadeTestSystem(t, nil)
	ws, err := sys.CreateWorkspace(repo)
	if err != nil {
		t.Fatalf("CreateWorkspace(git): %v", err)
	}
	if !ws.IsGit {
		t.Fatal("Git 仓库应标记 IsGit")
	}
	if _, err := sys.NewSession(ws.ID, true); err != nil {
		t.Fatalf("NewSession(isolated): %v", err)
	}
	if _, err := sys.NewSession(ws.ID, true); err != nil {
		t.Fatalf("second isolated session: %v", err)
	}
	var isolated []SessionMeta
	for _, m := range sys.ListSessions() {
		if m.WorkspaceID == ws.ID && m.Worktree != nil {
			isolated = append(isolated, m)
		}
	}
	if len(isolated) != 2 {
		t.Fatalf("应创建两个隔离会话: %+v", isolated)
	}
	meta := isolated[0]
	if meta.WorkDir == ws.Path || meta.Worktree.Branch == "" {
		t.Fatalf("隔离会话目录/分支异常: %+v", meta)
	}
	if _, err := os.Stat(meta.WorkDir); err != nil {
		t.Fatalf("worktree 目录应存在: %v", err)
	}
	if err := os.WriteFile(filepath.Join(meta.WorkDir, "task.txt"), []byte("done\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(meta.WorkDir, "add", "task.txt")
	runGit(meta.WorkDir, "commit", "-m", "task work")

	diff, err := sys.WorktreeDiff(meta.ID)
	if err != nil {
		t.Fatalf("WorktreeDiff: %v", err)
	}
	if !strings.Contains(diff, "task.txt") {
		t.Errorf("Diff 应包含任务提交的改动: %q", diff)
	}
	if err := sys.MergeWorktree(meta.ID); err != nil {
		t.Fatalf("MergeWorktree: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "task.txt")); err != nil {
		t.Fatalf("合并后主仓库应包含任务文件: %v", err)
	}
	wtPath := meta.Worktree.Path
	if err := sys.DeleteSession(meta.ID, false); err != nil {
		t.Fatalf("删除空闲隔离会话应成功: %v", err)
	}
	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Errorf("删除会话应清理 worktree 目录: stat err=%v", err)
	}
}
