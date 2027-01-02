package backend

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"desktop-agent/backend/config"
	"desktop-agent/backend/errcode"
)

func backendGitRepo(t *testing.T) (string, func(args ...string) string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git 不可用")
	}
	repo := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	run("init")
	run("config", "user.email", "test@example.com")
	run("config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("commit", "-m", "init")
	return repo, run
}

func backendErrCode(err error, code errcode.Code) bool {
	var e *errcode.Error
	return errors.As(err, &e) && e.Code() == code
}

// NewSession 对不存在的工作区直接报错，不回退到第一个工作区。
func TestNewSessionRejectsUnknownWorkspace(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)
	if _, err := sys.NewSession("missing-ws", false); !backendErrCode(err, errcode.ErrWorkspaceNotFound) {
		t.Fatalf("NewSession 未知工作区应返回 ErrWorkspaceNotFound: %v", err)
	}
}

// 绑定定时任务的工作区不允许直接移除；删除任务后才可移除。
func TestRemoveWorkspaceRejectsBoundCronJobs(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)
	if err := sys.cfg.SetModels([]config.ModelConfig{{Name: "m1", BaseURL: "https://example.com/v1", APIKey: "k"}}, "m1"); err != nil {
		t.Fatal(err)
	}
	ws := sys.Workspaces()[0]
	job, err := sys.CreateCronJob(JobSpec{Kind: CronKindRecurring, Cron: "0 9 * * *", Prompt: "检查", Model: "m1", WorkspaceID: ws.ID})
	if err != nil {
		t.Fatalf("CreateCronJob: %v", err)
	}
	if err := sys.RemoveWorkspace(ws.ID); !backendErrCode(err, errcode.ErrWorkspaceHasBoundCronJobs) {
		t.Fatalf("有关联定时任务时应拒绝移除: %v", err)
	}
	if !sys.DeleteCronJob(job.ID) {
		t.Fatal("DeleteCronJob 应成功")
	}
	if err := sys.RemoveWorkspace(ws.ID); err != nil {
		t.Fatalf("删除关联任务后移除工作区应成功: %v", err)
	}
}

// 合并预检与后端合并：无改动报 ErrNothingToMerge；脏 worktree 自动提交后合并；主仓库得到文件。
func TestWorktreeStatusAndMergeFlow(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)
	repo, run := backendGitRepo(t)
	ws, err := sys.CreateWorkspace(repo)
	if err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}
	meta, err := sys.NewSession(ws.ID, true)
	if err != nil || meta.Worktree == nil {
		t.Fatalf("NewSession isolated = (%+v, %v)", meta, err)
	}
	st, err := sys.WorktreeStatus(meta.ID)
	if err != nil {
		t.Fatalf("WorktreeStatus: %v", err)
	}
	if st.HasChanges || st.Dirty {
		t.Fatalf("初始状态不应有改动: %+v", st)
	}
	if err := sys.MergeWorktree(meta.ID); !backendErrCode(err, errcode.ErrNothingToMerge) {
		t.Fatalf("无改动合并应返回 ErrNothingToMerge: %v", err)
	}

	if err := os.WriteFile(filepath.Join(meta.WorkDir, "merged.txt"), []byte("from worktree\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err = sys.WorktreeStatus(meta.ID)
	if err != nil {
		t.Fatalf("WorktreeStatus dirty: %v", err)
	}
	if !st.Dirty || st.DirtyFiles != 1 || !st.HasChanges || st.MainBranch == "" {
		t.Fatalf("脏 worktree 状态异常: %+v", st)
	}
	if err := sys.MergeWorktree(meta.ID); err != nil {
		t.Fatalf("合并（自动提交脏改动）应成功: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(repo, "merged.txt")); err != nil || strings.TrimSpace(string(got)) != "from worktree" {
		t.Fatalf("主仓库应包含合并文件: got=%q err=%v", got, err)
	}
	st, err = sys.WorktreeStatus(meta.ID)
	if err != nil || st.Dirty || st.HasChanges || !st.Merged {
		t.Fatalf("合并后状态应干净且已合入: %+v err=%v", st, err)
	}
	if out := run("branch", "--list", meta.Worktree.Branch); !strings.Contains(out, meta.Worktree.Branch) {
		t.Errorf("合并后应保留任务分支: %q", out)
	}
}

// 删除隔离会话：脏 worktree 非 force 拒绝且会话保留；force 后删除目录但保留分支。
func TestDeleteWorktreeSessionSafety(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)
	repo, run := backendGitRepo(t)
	ws, err := sys.CreateWorkspace(repo)
	if err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}
	meta, err := sys.NewSession(ws.ID, true)
	if err != nil || meta.Worktree == nil {
		t.Fatalf("NewSession isolated = (%+v, %v)", meta, err)
	}
	wtPath, branch := meta.Worktree.Path, meta.Worktree.Branch
	if err := os.WriteFile(filepath.Join(meta.WorkDir, "dirty.txt"), []byte("unsaved\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := sys.DeleteSession(meta.ID, false); !backendErrCode(err, errcode.ErrWorktreeHasUncommittedChanges) {
		t.Fatalf("脏 worktree 非 force 删除应拒绝: %v", err)
	}
	if _, ok := sys.sessions.GetMeta(meta.ID); !ok {
		t.Fatal("worktree 删除失败时应保留会话")
	}
	if _, err := os.Stat(wtPath); err != nil {
		t.Fatalf("拒绝删除后 worktree 目录应仍在: %v", err)
	}
	if err := sys.DeleteSession(meta.ID, true); err != nil {
		t.Fatalf("force 删除脏 worktree 会话应成功: %v", err)
	}
	if _, ok := sys.sessions.GetMeta(meta.ID); ok {
		t.Fatal("删除成功后会话应移除")
	}
	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Fatalf("force 删除后 worktree 目录应移除: %v", err)
	}
	if out := run("branch", "--list", branch); !strings.Contains(out, branch) {
		t.Errorf("删除 worktree 后应保留任务分支: %q", out)
	}
}

// WorkspaceIsGit 实时检测目录状态，不依赖注册时缓存。
func TestWorkspaceIsGitRealtime(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git 不可用")
	}
	sys := newFacadeTestSystem(t, nil)
	dir := t.TempDir()
	ws, err := sys.CreateWorkspace(dir)
	if err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}
	if sys.WorkspaceIsGit(ws.ID) {
		t.Fatal("普通目录不应识别为 git")
	}
	if out, err := exec.Command("git", "init", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	if !sys.WorkspaceIsGit(ws.ID) {
		t.Fatal("目录初始化为 git 仓库后应实时识别为 git")
	}
}
