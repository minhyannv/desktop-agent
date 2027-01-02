package worktree

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"desktop-agent/backend/errcode"
	"desktop-agent/backend/workspace"
)

// Info 描述一个任务级 git worktree 隔离工作副本。
type Info struct {
	RepoRoot string `json:"repoRoot"`
	Path     string `json:"path"` // worktree 根目录
	Branch   string `json:"branch"`
	BaseSHA  string `json:"baseSha"`
	Subdir   string `json:"subdir,omitempty"` // 工作区相对仓库根的子目录（空 = 仓库根）
	WorkDir  string `json:"workDir"`          // 会话实际执行目录 = Path + Subdir
}

// Detect 检测目录所在 Git 仓库的根目录；非 Git 仓库或 git 不可用返回 ok=false。
func Detect(dir string) (repoRoot string, ok bool) {
	if strings.TrimSpace(dir) == "" {
		return "", false
	}
	out, err := runGit("", "-C", dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", false
	}
	root := strings.TrimSpace(out)
	if root == "" {
		return "", false
	}
	canon, err := workspace.CanonicalDir(root)
	if err != nil {
		return "", false
	}
	return canon, true
}

// RelSubdir 返回 workspaceDir 相对 repoRoot 的路径；不在仓库内或等于仓库根返回空串。
func RelSubdir(repoRoot, workspaceDir string) string {
	rel, err := filepath.Rel(repoRoot, workspaceDir)
	if err != nil || rel == "." || rel == "" || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || rel == ".." {
		return ""
	}
	return filepath.ToSlash(rel)
}

// Create 从当前 HEAD 创建新分支与 worktree，返回隔离信息（WorkDir 已按工作区子目录定位）。
// worktreeRootBase 是存放所有 worktree 的根目录（仓库外、数据目录外）；dataDir 用于重叠校验。
func Create(repoRoot, workspaceDir, worktreeRootBase, sessionID, dataDir string) (Info, error) {
	repoRoot, err := workspace.CanonicalDir(repoRoot)
	if err != nil {
		return Info{}, err
	}
	workspaceDir, err = workspace.CanonicalDir(workspaceDir)
	if err != nil {
		return Info{}, err
	}
	if !pathWithin(repoRoot, workspaceDir) {
		return Info{}, fmt.Errorf("workspace %s is not inside git repository %s", workspaceDir, repoRoot)
	}
	baseSHA, err := runGit(repoRoot, "-C", repoRoot, "rev-parse", "HEAD")
	if err != nil {
		return Info{}, errcode.Errorf(errcode.ErrGitRepositoryHasNoHeadCommitToCreateWorktree, err)
	}
	baseSHA = strings.TrimSpace(baseSHA)
	if baseSHA == "" {
		return Info{}, errcode.New(errcode.ErrGitRepositoryHasNoHeadCommit)
	}
	repoKey := repoFingerprint(repoRoot)
	target := filepath.Join(workspace.CanonicalOrClean(worktreeRootBase), repoKey, sessionID)
	if dataDir != "" {
		dataCanon := workspace.CanonicalOrClean(dataDir)
		if overlap(dataCanon, workspace.CanonicalOrClean(target)) {
			return Info{}, errcode.New(errcode.ErrWorktreeDirectoryMustNotOverlapDataDirectory)
		}
	}
	if _, err := os.Stat(target); err == nil {
		return Info{}, errcode.Errorf(errcode.ErrWorktreeDirectoryAlreadyExists, target)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return Info{}, err
	}
	branch := "desktop-agent/" + sessionID
	if out, err := runGit(repoRoot, "-C", repoRoot, "worktree", "add", "-b", branch, target, baseSHA); err != nil {
		return Info{}, errcode.Errorf(errcode.ErrFailedToCreateGitWorktree, strings.TrimSpace(out+" "+err.Error()))
	}
	subdir := RelSubdir(repoRoot, workspaceDir)
	info := Info{
		RepoRoot: repoRoot,
		Path:     target,
		Branch:   branch,
		BaseSHA:  baseSHA,
		Subdir:   subdir,
		WorkDir:  workDirOf(target, subdir),
	}
	if err := copyIncludes(repoRoot, target); err != nil {
		_, _ = runGit(repoRoot, "-C", repoRoot, "worktree", "remove", "--force", target)
		_, _ = runGit(repoRoot, "-C", repoRoot, "branch", "-D", branch)
		return Info{}, err
	}
	return info, nil
}

func workDirOf(path, subdir string) string {
	if subdir == "" {
		return path
	}
	return filepath.Join(path, filepath.FromSlash(subdir))
}

func repoFingerprint(repoRoot string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(repoRoot))))
	return hex.EncodeToString(sum[:4])
}

func pathWithin(parent, child string) bool {
	_, inside := workspace.WorkspaceRel(parent, child)
	return inside
}

func overlap(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if _, inside := workspace.WorkspaceRel(a, b); inside {
		return true
	}
	_, contains := workspace.WorkspaceRel(b, a)
	return contains
}

// Status 是隔离任务合并前的状态快照，供前端确认弹窗与后端合并校验共用。
type Status struct {
	Dirty      bool   `json:"dirty"`      // worktree 有未提交改动
	DirtyFiles int    `json:"dirtyFiles"` // 未提交/未跟踪文件数
	MainDirty  bool   `json:"mainDirty"`  // 主 checkout 有未提交改动
	MainBranch string `json:"mainBranch"` // 主 checkout 当前分支（detached 时为 HEAD）
	Merged     bool   `json:"merged"`     // 任务分支已包含在当前主分支中
	HasChanges bool   `json:"hasChanges"` // 存在可合并改动（未提交改动或尚未合并的提交）
}

// Inspect 检查 worktree 与主 checkout 当前状态。
func Inspect(info Info) (Status, error) {
	var st Status
	if info.Path == "" || info.RepoRoot == "" || info.Branch == "" {
		return st, errors.New("not a worktree session")
	}
	if _, err := runGit(info.RepoRoot, "-C", info.RepoRoot, "rev-parse", "--verify", "refs/heads/"+info.Branch); err != nil {
		return st, errcode.Errorf(errcode.ErrTaskBranchDoesNotExist, info.Branch)
	}
	wsStatus, err := runGit(info.RepoRoot, "-C", info.Path, "status", "--porcelain")
	if err != nil {
		return st, err
	}
	for _, line := range strings.Split(strings.TrimSpace(wsStatus), "\n") {
		if strings.TrimSpace(line) != "" {
			st.Dirty = true
			st.DirtyFiles++
		}
	}
	mainStatus, err := runGit(info.RepoRoot, "-C", info.RepoRoot, "status", "--porcelain")
	if err != nil {
		return st, err
	}
	st.MainDirty = strings.TrimSpace(mainStatus) != ""
	if branch, err := runGit(info.RepoRoot, "-C", info.RepoRoot, "symbolic-ref", "--short", "HEAD"); err == nil {
		st.MainBranch = strings.TrimSpace(branch)
	}
	if st.MainBranch == "" {
		st.MainBranch = "HEAD"
	}
	if _, err := runGit(info.RepoRoot, "-C", info.RepoRoot, "merge-base", "--is-ancestor", "refs/heads/"+info.Branch, "HEAD"); err == nil {
		st.Merged = true
	}
	if st.Merged || info.BaseSHA == "" {
		st.HasChanges = st.Dirty
		return st, nil
	}
	countOut, err := runGit(info.RepoRoot, "-C", info.RepoRoot, "rev-list", "--count", info.BaseSHA+"..refs/heads/"+info.Branch)
	if err != nil {
		return st, err
	}
	ahead := strings.TrimSpace(countOut)
	st.HasChanges = st.Dirty || (ahead != "" && ahead != "0")
	return st, nil
}

// isRegisteredWorktree 校验 path 确实是该仓库登记过的 worktree 路径，避免对任意目录执行删除。
func isRegisteredWorktree(repoRoot, path string) bool {
	out, err := runGit(repoRoot, "-C", repoRoot, "worktree", "list", "--porcelain")
	if err != nil {
		return false
	}
	want := sameWorktreePath(path)
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "worktree ") {
			continue
		}
		if sameWorktreePath(strings.TrimSpace(strings.TrimPrefix(line, "worktree "))) == want {
			return true
		}
	}
	return false
}

func sameWorktreePath(p string) string {
	p = workspace.CanonicalOrClean(strings.TrimSpace(p))
	return strings.ToLower(filepath.Clean(p))
}

// Remove 删除 worktree 目录（保留分支，提交不会丢失）。dirty 时除非 force 否则拒绝。
// 仅允许删除 git worktree 登记表中的路径，不再直接对任意目录执行 os.RemoveAll。
func Remove(info Info, force bool) error {
	if info.Path == "" {
		return nil
	}
	if sameWorktreePath(info.Path) == sameWorktreePath(info.RepoRoot) {
		return errcode.New(errcode.ErrFailedToRemoveWorktree)
	}
	_, statErr := os.Stat(info.Path)
	pathMissing := errors.Is(statErr, os.ErrNotExist)
	if !isRegisteredWorktree(info.RepoRoot, info.Path) {
		if pathMissing {
			_, _ = runGit(info.RepoRoot, "-C", info.RepoRoot, "worktree", "prune")
			return nil
		}
		return errcode.Errorf(errcode.ErrFailedToRemoveWorktree, "path is not a registered worktree: "+info.Path)
	}
	if pathMissing {
		_, _ = runGit(info.RepoRoot, "-C", info.RepoRoot, "worktree", "prune")
		return nil
	}
	if !force {
		status, err := runGit(info.RepoRoot, "-C", info.Path, "status", "--porcelain")
		if err != nil {
			return err
		}
		if strings.TrimSpace(status) != "" {
			return errcode.New(errcode.ErrWorktreeHasUncommittedChanges)
		}
	}
	args := []string{"-C", info.RepoRoot, "worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	args = append(args, info.Path)
	if out, err := runGit(info.RepoRoot, args...); err != nil {
		_, _ = runGit(info.RepoRoot, "-C", info.RepoRoot, "worktree", "prune")
		if _, statErr := os.Stat(info.Path); errors.Is(statErr, os.ErrNotExist) {
			return nil
		}
		return errcode.Errorf(errcode.ErrFailedToRemoveWorktree, strings.TrimSpace(out+" "+err.Error()))
	}
	return nil
}

// Diff 返回基准提交到当前工作树的差异摘要与状态（含未跟踪文件提示）。
func Diff(info Info) (string, error) {
	if info.Path == "" {
		return "", errors.New("not a worktree session")
	}
	var b strings.Builder
	status, _ := runGit(info.RepoRoot, "-C", info.Path, "status", "--short")
	if strings.TrimSpace(status) != "" {
		b.WriteString("工作区状态：\n")
		b.WriteString(status)
		if !strings.HasSuffix(status, "\n") {
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	diff, err := runGit(info.RepoRoot, "-C", info.Path, "diff", info.BaseSHA)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(diff) == "" {
		b.WriteString("没有已跟踪文件的改动。")
	} else {
		b.WriteString(diff)
	}
	return b.String(), nil
}

// Merge 将任务分支合并回主 checkout 当前分支。
// 要求主 checkout 干净；worktree 有未提交改动时先自动提交到任务分支再合并；
// 没有可合并改动时返回 ErrNothingToMerge；冲突时自动 abort 并返回错误。
func Merge(info Info) error {
	if info.Branch == "" || info.RepoRoot == "" {
		return errors.New("not a worktree session")
	}
	st, err := Inspect(info)
	if err != nil {
		return err
	}
	if st.MainDirty {
		return errcode.New(errcode.ErrMainWorkspaceHasUncommittedChanges)
	}
	if !st.HasChanges {
		return errcode.New(errcode.ErrNothingToMerge)
	}
	if st.Dirty {
		if _, err := runGit(info.RepoRoot, "-C", info.Path, "add", "-A"); err != nil {
			return errcode.Errorf(errcode.ErrMergeFailedAndAborted, strings.TrimSpace(err.Error()))
		}
		msg := "desktop-agent: 合并前自动提交"
		if out, err := runGit(info.RepoRoot, "-C", info.Path, "commit", "-m", msg); err != nil {
			// 仓库未配置提交身份时用临时身份兜底，避免普通用户被 git 配置卡住。
			if out2, err2 := runGit(info.RepoRoot, "-C", info.Path,
				"-c", "user.name=desktop-agent", "-c", "user.email=desktop-agent@local",
				"commit", "-m", msg); err2 != nil {
				return errcode.Errorf(errcode.ErrMergeFailedAndAborted, strings.TrimSpace(out+out2+err.Error()+err2.Error()))
			}
		}
	}
	out, err := runGit(info.RepoRoot, "-C", info.RepoRoot, "merge", "--no-edit", info.Branch)
	if err != nil {
		_, _ = runGit(info.RepoRoot, "-C", info.RepoRoot, "merge", "--abort")
		return errcode.Errorf(errcode.ErrMergeFailedAndAborted, strings.TrimSpace(out+" "+err.Error()))
	}
	return nil
}

// copyIncludes 按仓库根的 .worktreeinclude 列表（每行一个相对路径，# 注释，空行忽略）
// 把被忽略/未跟踪文件从主 checkout 复制进 worktree；默认不复制任何文件。
func copyIncludes(repoRoot, target string) error {
	data, err := os.ReadFile(filepath.Join(repoRoot, ".worktreeinclude"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	for _, line := range strings.Split(string(data), "\n") {
		rel := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if rel == "" || strings.HasPrefix(rel, "#") {
			continue
		}
		src, err := workspace.SafePath(repoRoot, rel)
		if err != nil {
			return errcode.Errorf(errcode.ErrInvalidWorktreeIncludePath, rel, err)
		}
		dst, err := workspace.SafePath(target, rel)
		if err != nil {
			return errcode.Errorf(errcode.ErrInvalidWorktreeIncludePath, rel, err)
		}
		info, err := os.Stat(src)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		if info.IsDir() {
			if err := copyDir(src, dst); err != nil {
				return err
			}
			continue
		}
		if err := copyFile(src, dst, info.Mode()); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode.Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		return copyFile(path, target, info.Mode())
	})
}

func runGit(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	return string(out), err
}
