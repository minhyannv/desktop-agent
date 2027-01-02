package worktree

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"desktop-agent/backend/errcode"
)

func TestWorktreeLifecycle(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git 不可用")
	}
	repo := t.TempDir()
	run := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
		}
		return string(out)
	}
	run(repo, "init")
	run(repo, "config", "user.email", "test@example.com")
	run(repo, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run(repo, "add", "README.md")
	run(repo, "commit", "-m", "init")

	root, ok := Detect(repo)
	if !ok || root == "" {
		t.Fatal("应识别为 Git 仓库")
	}
	dataDir := t.TempDir()
	wtBase := t.TempDir()
	info, err := Create(root, root, wtBase, "sess-1", dataDir)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if info.Path == root || info.Branch == "" || info.BaseSHA == "" {
		t.Fatalf("worktree 信息异常: %+v", info)
	}
	if _, err := os.Stat(filepath.Join(info.WorkDir, "README.md")); err != nil {
		t.Fatalf("worktree 未检出基准文件: %v", err)
	}

	// 在 worktree 中修改并提交，Diff 与 Merge 应反映该改动。
	if err := os.WriteFile(filepath.Join(info.WorkDir, "new.txt"), []byte("isolated\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 未提交时 Diff 应包含状态与新增内容；Remove(false) 应拒绝脏工作树。
	diff, err := Diff(info)
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	if !strings.Contains(diff, "new.txt") {
		t.Errorf("Diff 应包含新增文件: %q", diff)
	}
	if err := Remove(info, false); err == nil {
		t.Fatal("脏 worktree 在非 force 时应拒绝删除")
	}
	run(info.Path, "add", "new.txt")
	run(info.Path, "commit", "-m", "add new")
	if err := Merge(info); err != nil {
		t.Fatalf("Merge: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "new.txt")); err != nil {
		t.Fatalf("合并后主仓库应出现新文件: %v", err)
	}
	if err := Remove(info, false); err != nil {
		t.Fatalf("已提交干净的 worktree 应可移除: %v", err)
	}
	if _, err := os.Stat(info.Path); !os.IsNotExist(err) {
		t.Errorf("worktree 目录应已删除: stat err=%v", err)
	}
	// 分支保留，提交不丢失。
	if out := run(repo, "branch", "--list", info.Branch); !strings.Contains(out, info.Branch) {
		t.Errorf("移除 worktree 后应保留任务分支: %q", out)
	}
}

func TestWorktreeSubdirWorkspace(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git 不可用")
	}
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init")
	run("config", "user.email", "test@example.com")
	run("config", "user.name", "Test")
	sub := filepath.Join(repo, "apps", "web")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "index.txt"), []byte("v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-m", "init")

	info, err := Create(repo, sub, t.TempDir(), "sess-sub", t.TempDir())
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if info.Subdir != "apps/web" {
		t.Errorf("Subdir = %q, want apps/web", info.Subdir)
	}
	if info.WorkDir != filepath.Join(info.Path, "apps", "web") {
		t.Errorf("WorkDir = %q, want %q", info.WorkDir, filepath.Join(info.Path, "apps", "web"))
	}
	if _, err := os.Stat(filepath.Join(info.WorkDir, "index.txt")); err != nil {
		t.Fatalf("子目录工作区应可看到仓库文件: %v", err)
	}
}

func TestWorktreeIncludeCopiesIgnoredFiles(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git 不可用")
	}
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init")
	run("config", "user.email", "test@example.com")
	run("config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(repo, "tracked.txt"), []byte("ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte(".env\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".worktreeinclude"), []byte("# 注释\n.env\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".env"), []byte("SECRET=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", "tracked.txt", ".gitignore", ".worktreeinclude")
	run("commit", "-m", "init")

	info, err := Create(repo, repo, t.TempDir(), "sess-inc", t.TempDir())
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(info.WorkDir, ".env"))
	if err != nil || string(got) != "SECRET=1\n" {
		t.Fatalf("应复制 .worktreeinclude 声明的文件: got=%q err=%v", got, err)
	}
}

func worktreeGitRepo(t *testing.T) (string, func(dir string, args ...string) string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git 不可用")
	}
	repo := t.TempDir()
	run := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
		}
		return string(out)
	}
	run(repo, "init")
	run(repo, "config", "user.email", "test@example.com")
	run(repo, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run(repo, "add", "README.md")
	run(repo, "commit", "-m", "init")
	return repo, run
}

func hasErrCode(err error, code errcode.Code) bool {
	var e *errcode.Error
	return errors.As(err, &e) && e.Code() == code
}

// 合并前状态检查与自动提交：没有改动不算成功；未提交改动会先提交到任务分支再合并；
// 主工作区脏时拒绝合并。
func TestMergeStatusAutoCommitAndErrors(t *testing.T) {
	repo, run := worktreeGitRepo(t)
	info, err := Create(repo, repo, t.TempDir(), "sess-merge", t.TempDir())
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	st, err := Inspect(info)
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if st.Dirty || !st.Merged || st.HasChanges || st.MainBranch == "" {
		t.Fatalf("初始状态异常: %+v", st)
	}
	if err := Merge(info); !hasErrCode(err, errcode.ErrNothingToMerge) {
		t.Fatalf("无改动合并应返回 ErrNothingToMerge: %v", err)
	}

	if err := os.WriteFile(filepath.Join(info.WorkDir, "dirty.txt"), []byte("unsaved\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err = Inspect(info)
	if err != nil {
		t.Fatalf("Inspect dirty: %v", err)
	}
	if !st.Dirty || st.DirtyFiles != 1 || !st.HasChanges {
		t.Fatalf("脏 worktree 状态异常: %+v", st)
	}
	// 主工作区有未提交改动时拒绝合并。
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("dirty main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Merge(info); !hasErrCode(err, errcode.ErrMainWorkspaceHasUncommittedChanges) {
		t.Fatalf("主工作区脏时应拒绝合并: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := Merge(info); err != nil {
		t.Fatalf("自动提交并合并应成功: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(repo, "dirty.txt")); err != nil || strings.TrimSpace(string(got)) != "unsaved" {
		t.Fatalf("合并后主仓库应包含自动提交的文件: got=%q err=%v", got, err)
	}
	st, err = Inspect(info)
	if err != nil {
		t.Fatalf("合并后 Inspect: %v", err)
	}
	if st.Dirty || !st.Merged || st.HasChanges {
		t.Fatalf("合并后状态应干净且已合入: %+v", st)
	}
	// 分支保留。
	if out := run(repo, "branch", "--list", info.Branch); !strings.Contains(out, info.Branch) {
		t.Errorf("合并后应保留任务分支: %q", out)
	}
}

// Remove 仅允许删除 git worktree 登记表中属于该仓库的路径，不能对任意目录执行强删。
func TestRemoveRejectsUnregisteredDirectory(t *testing.T) {
	repo, _ := worktreeGitRepo(t)
	outside := t.TempDir()
	victim := filepath.Join(outside, "keep")
	if err := os.MkdirAll(victim, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := Remove(Info{RepoRoot: repo, Path: victim}, true); err == nil {
		t.Fatal("未登记的目录应拒绝移除")
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("拒绝移除时不应删除目录: %v", err)
	}
}
