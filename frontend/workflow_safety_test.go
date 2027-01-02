package frontend

import (
	"errors"
	"strings"
	"testing"

	"desktop-agent/backend"
	"desktop-agent/backend/errcode"
)

func worktreeSessionMeta(id string) backend.SessionMeta {
	return backend.SessionMeta{
		ID: id, Title: "隔离任务", WorkspaceID: "ws-1", WorkDir: "/worktrees/" + id,
		Worktree: &backend.WorktreeMeta{RepoRoot: "/work/repo", Path: "/worktrees/" + id, Branch: "task/" + id},
	}
}

// 合并确认按状态动态生成：脏 worktree 明确说明未提交文件数，按钮为「提交并合并」。
func TestMergeWorktreeDirtyConfirm(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.sessions = []backend.SessionMeta{worktreeSessionMeta("s-wt")}
	fake.worktreeStatuses = map[string]backend.WorktreeStatus{
		"s-wt": {MainBranch: "main", Dirty: true, DirtyFiles: 2, HasChanges: true},
	}
	app.refreshSessions()
	app.mergeWorktreeAction("s-wt", "task/s-wt")
	if !app.confirm.open || app.confirm.pending == nil {
		t.Fatal("有改动时应弹确认框")
	}
	if app.confirm.pending.action != "提交并合并" {
		t.Errorf("脏 worktree 按钮 = %q, want 提交并合并", app.confirm.pending.action)
	}
	if !strings.Contains(app.confirm.pending.body, "2 个未提交文件") || !strings.Contains(app.confirm.pending.body, "自动提交") {
		t.Errorf("确认文案未说明未提交改动: %q", app.confirm.pending.body)
	}
	app.resolveConfirm(true)
	if len(fake.mergedWorktrees) != 1 || fake.mergedWorktrees[0] != "s-wt" {
		t.Errorf("确认后应调用 MergeWorktree: %v", fake.mergedWorktrees)
	}
}

// 无改动或主工作区脏时不弹确认，直接提示原因，不调用后端合并。
func TestMergeWorktreePrecheckRejects(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.sessions = []backend.SessionMeta{worktreeSessionMeta("s-wt")}
	app.refreshSessions()

	fake.worktreeStatuses = map[string]backend.WorktreeStatus{
		"s-wt": {MainBranch: "main", HasChanges: false},
	}
	app.mergeWorktreeAction("s-wt", "task/s-wt")
	if app.confirm.open {
		t.Fatal("没有可合并改动时不应弹确认")
	}
	if !strings.Contains(app.notice.notice, "没有可合并的改动") {
		t.Errorf("提示 = %q", app.notice.notice)
	}

	fake.worktreeStatuses = map[string]backend.WorktreeStatus{
		"s-wt": {MainBranch: "main", MainDirty: true, HasChanges: true},
	}
	app.mergeWorktreeAction("s-wt", "task/s-wt")
	if app.confirm.open {
		t.Fatal("主工作区脏时不应弹确认")
	}
	if !strings.Contains(app.notice.notice, "主工作区有未提交改动") {
		t.Errorf("提示 = %q", app.notice.notice)
	}
	if len(fake.mergedWorktrees) != 0 {
		t.Errorf("预检失败不应调用合并: %v", fake.mergedWorktrees)
	}
}

// 删除隔离会话先预检 worktree：有未提交改动时明确告知丢失并以 force=true 删除。
func TestDeleteWorktreeSessionDirtyNeedsForce(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.sessions = []backend.SessionMeta{worktreeSessionMeta("s-wt")}
	fake.worktreeStatuses = map[string]backend.WorktreeStatus{
		"s-wt": {MainBranch: "main", Dirty: true, DirtyFiles: 3, HasChanges: true},
	}
	app.refreshSessions()
	app.deleteSessionAction("s-wt", "隔离任务")
	if !app.confirm.open || app.confirm.pending == nil {
		t.Fatal("删除隔离会话应弹确认")
	}
	if !strings.Contains(app.confirm.pending.body, "3 个未提交改动") || !strings.Contains(app.confirm.pending.body, "将丢失") {
		t.Errorf("确认文案未提示未提交改动丢失: %q", app.confirm.pending.body)
	}
	app.resolveConfirm(true)
	if len(fake.deletedSessions) != 1 || fake.deletedSessions[0] != "s-wt" {
		t.Fatalf("应删除会话: %v", fake.deletedSessions)
	}
	if len(fake.deleteForces) != 1 || !fake.deleteForces[0] {
		t.Errorf("脏 worktree 应以 force=true 删除: %v", fake.deleteForces)
	}

	// 干净 worktree 使用 force=false。
	fake.sessions = []backend.SessionMeta{worktreeSessionMeta("s-wt")}
	fake.deletedSessions = nil
	fake.deleteForces = nil
	fake.worktreeStatuses = map[string]backend.WorktreeStatus{
		"s-wt": {MainBranch: "main", HasChanges: true},
	}
	app.refreshSessions()
	app.deleteSessionAction("s-wt", "隔离任务")
	app.resolveConfirm(true)
	if len(fake.deleteForces) != 1 || fake.deleteForces[0] {
		t.Errorf("干净 worktree 应以 force=false 删除: %v", fake.deleteForces)
	}
}

// 新建任务弹窗实时查询工作区 Git 状态，不依赖列表缓存。
func TestOpenNewTaskDialogRefreshesIsGit(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.workspaces = []backend.Workspace{{ID: "ws-1", Name: "项目", Path: "/work/plain", IsGit: false}}
	app.workspace.list = fake.Workspaces()
	fake.workspaces[0].IsGit = true // 模拟用户在外部把目录变成 Git 仓库
	app.openNewTaskDialog("ws-1")
	if !app.workspace.taskOpen || app.workspace.taskIsolate {
		t.Fatalf("应实时识别为 Git 且默认不隔离: open=%v isolate=%v", app.workspace.taskOpen, app.workspace.taskIsolate)
	}
}

// 没有当前会话时快速提交返回明确错误，不再隐式新建会话。
func TestSubmitTextOnlyRequiresActiveSession(t *testing.T) {
	app, fake := newTestApp("chat")
	app.session.sessionID = ""
	app.session.sessions = nil
	fake.sessions = nil
	err := app.submitTextOnly("快速提问")
	var e *errcode.Error
	if !errors.As(err, &e) || e.Code() != errcode.ErrNoActiveSession {
		t.Fatalf("无当前会话应返回 ErrNoActiveSession: %v", err)
	}
	if len(fake.sessions) != 0 {
		t.Errorf("不应隐式创建会话: %+v", fake.sessions)
	}
}
