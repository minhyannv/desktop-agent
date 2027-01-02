package backend

import (
	"desktop-agent/backend/errcode"
	"desktop-agent/backend/workspace"
	"desktop-agent/backend/worktree"
)

// Workspaces 返回全部注册工作区（按创建时间排序）。
func (s *System) Workspaces() []Workspace {
	if s.registry == nil {
		return []Workspace{}
	}
	return s.registry.List()
}

// CreateWorkspace 添加一个文件夹工作区；自动检测是否为 Git 仓库。
func (s *System) CreateWorkspace(dir string) (Workspace, error) {
	defer s.bumpStateVersion()
	if s.registry == nil {
		return Workspace{}, errcode.New(errcode.ErrWorkspaceIsNotInitialized)
	}
	target, err := workspace.CanonicalDir(dir)
	if err != nil {
		return Workspace{}, err
	}
	_, isGit := worktree.Detect(target)
	ws, err := s.registry.Add(target, isGit)
	if err != nil {
		return Workspace{}, err
	}
	s.logger().Info("workspace added", "id", ws.ID, "path", ws.Path, "isGit", ws.IsGit)
	return ws, nil
}

// WorkspaceIsGit 实时检测工作区当前是否为 Git 仓库（不依赖注册时的缓存字段）。
func (s *System) WorkspaceIsGit(id string) bool {
	if s.registry == nil {
		return false
	}
	ws, ok := s.registry.Get(id)
	if !ok {
		return false
	}
	_, isGit := worktree.Detect(ws.Path)
	return isGit
}

// RemoveWorkspace 移除工作区注册项：要求没有绑定该工作区的定时任务、
// 其中没有运行中/待审批任务，并清理该工作区下的全部会话记录、产物与 worktree
// （worktree 分支保留；有未提交改动的隔离 worktree 随工作区清理一并强制移除）。
func (s *System) RemoveWorkspace(id string) error {
	defer s.bumpStateVersion()
	if s.registry == nil {
		return errcode.New(errcode.ErrWorkspaceIsNotInitialized)
	}
	if _, ok := s.registry.Get(id); !ok {
		return errcode.New(errcode.ErrWorkspaceNotFound)
	}
	boundJobs := 0
	for _, job := range s.ListCronJobs() {
		if job.WorkspaceID == id {
			boundJobs++
		}
	}
	if boundJobs > 0 {
		return errcode.Errorf(errcode.ErrWorkspaceHasBoundCronJobs, boundJobs)
	}
	var ids []string
	for _, m := range s.ListSessions() {
		if m.WorkspaceID == id {
			ids = append(ids, m.ID)
		}
	}
	for _, sid := range ids {
		if s.runtimeBusy(sid) || s.runtimeInitializing(sid) || s.runtimeDeleting(sid) {
			return errcode.New(errcode.ErrWorkspaceHasRunningTasks)
		}
	}
	for _, sid := range ids {
		if err := s.DeleteSession(sid, true); err != nil {
			s.logger().Warn("remove workspace: delete session failed", "workspace", id, "session", sid, "error", err)
			return errcode.New(errcode.ErrFailedToCleanupWorkspaceTasks)
		}
	}
	if err := s.registry.Remove(id); err != nil {
		return err
	}
	s.logger().Info("workspace removed", "id", id)
	return nil
}

// worktreeInfo 返回会话的 worktree 绑定信息。
func (s *System) worktreeInfo(sessionID string) (worktree.Info, error) {
	if s.sessions == nil {
		return worktree.Info{}, errcode.New(errcode.ErrSessionDoesNotExist)
	}
	meta, ok := s.sessions.GetMeta(sessionID)
	if !ok {
		return worktree.Info{}, errcode.New(errcode.ErrSessionDoesNotExist)
	}
	info, ok := worktreeInfoFromMeta(meta)
	if !ok {
		return worktree.Info{}, errcode.New(errcode.ErrSessionIsNotIsolatedInAWorktree)
	}
	return info, nil
}

// worktreeInfoFromMeta 把会话元数据中的 worktree 绑定转换为 worktree 操作参数。
func worktreeInfoFromMeta(meta SessionMeta) (worktree.Info, bool) {
	if meta.Worktree == nil {
		return worktree.Info{}, false
	}
	return worktree.Info{
		RepoRoot: meta.Worktree.RepoRoot,
		Path:     meta.Worktree.Path,
		Branch:   meta.Worktree.Branch,
		BaseSHA:  meta.Worktree.BaseSHA,
		Subdir:   meta.Worktree.Subdir,
		WorkDir:  meta.WorkDir,
	}, true
}

// WorktreeDiff 返回隔离任务相对基准提交的 diff 与工作区状态文本。
func (s *System) WorktreeDiff(sessionID string) (string, error) {
	info, err := s.worktreeInfo(sessionID)
	if err != nil {
		return "", err
	}
	return worktree.Diff(info)
}

// WorktreeStatus 返回隔离任务合并前的状态快照，供确认弹窗展示。
func (s *System) WorktreeStatus(sessionID string) (worktree.Status, error) {
	info, err := s.worktreeInfo(sessionID)
	if err != nil {
		return worktree.Status{}, err
	}
	return worktree.Inspect(info)
}

// MergeWorktree 把隔离任务分支合并回主 checkout 当前分支：
// 后端重新校验主工作区干净与存在可合并改动；worktree 有未提交改动时先自动提交再合并。
func (s *System) MergeWorktree(sessionID string) error {
	defer s.bumpStateVersion()
	if s.runtimeBusy(sessionID) || s.runtimeInitializing(sessionID) || s.runtimeDeleting(sessionID) {
		return errcode.New(errcode.ErrCannotMergeWhileTaskIsRunning)
	}
	info, err := s.worktreeInfo(sessionID)
	if err != nil {
		return err
	}
	if err := worktree.Merge(info); err != nil {
		return err
	}
	s.logger().Info("worktree merged", "session", sessionID, "branch", info.Branch)
	return nil
}
