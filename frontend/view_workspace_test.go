package frontend

import (
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"desktop-agent/backend"
)

// 侧栏直接提供工作区与任务的删除入口，二次确认前不执行删除。
func TestSidebarInlineDeleteActions(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.sessions = []backend.SessionMeta{{
		ID: "s-only", Title: "唯一任务", WorkspaceID: "ws-1", WorkDir: "/work/default",
	}}
	app.workspace.list = fake.workspaces
	app.refreshSessions()
	app.session.sessionID = "s-only"
	nav := ui.NewTester(app.leftNav, 320, 720)
	expectLabel(t, nav, "管理", false)

	// 工作区右侧按钮：复制路径、打开路径在新建任务 + 左侧，移除工作区 − 在最右。
	var plusX, copyX, openX, minusX float32
	var okPlus, okCopy, okOpen, okMinus bool
	for _, info := range nav.AccessAll() {
		name := info.Name + " " + info.Description
		if strings.Contains(name, "新建任务") {
			plusX, okPlus = info.Bounds.X, true
		}
		if strings.Contains(name, "复制路径") {
			copyX, okCopy = info.Bounds.X, true
		}
		if strings.Contains(name, "打开路径") && !strings.Contains(name, "失败") {
			openX, okOpen = info.Bounds.X, true
		}
		if strings.Contains(name, "移除工作区") {
			minusX, okMinus = info.Bounds.X, true
		}
	}
	if !okPlus || !okCopy || !okOpen || !okMinus {
		t.Fatalf("工作区操作按钮缺失: plus=%v copy=%v open=%v minus=%v texts=%v",
			okPlus, okCopy, okOpen, okMinus, nav.Texts())
	}
	if copyX >= openX || openX >= plusX || plusX >= minusX {
		t.Errorf("按钮顺序应为 复制、打开、+、−: copy=%v open=%v plus=%v minus=%v", copyX, openX, plusX, minusX)
	}

	if err := nav.Click("移除工作区"); err != nil {
		t.Fatalf("点击移除工作区: %v", err)
	}
	if !app.confirm.open || app.confirm.pending == nil {
		t.Fatal("移除工作区应弹二次确认")
	}
	app.resolveConfirm(false)

	if err := nav.Click("删除任务"); err != nil {
		t.Fatalf("点击删除任务: %v", err)
	}
	if !app.confirm.open || app.confirm.pending == nil {
		t.Fatal("删除任务应弹二次确认")
	}
	if len(fake.sessions) != 1 {
		t.Fatalf("未确认前不应删除任务: %+v", fake.sessions)
	}
}

// 添加文件夹工作区：成功刷新列表并提示；失败就地提示且不改动列表。
func TestCreateWorkspaceSuccessAndFailure(t *testing.T) {
	app, fake := newTestApp("settings")
	app.createWorkspace("/work/new")
	if app.workspace.busy {
		t.Error("完成后 busy 应复位")
	}
	if len(app.workspace.list) != 2 {
		t.Fatalf("添加后工作区列表 = %+v", app.workspace.list)
	}
	if !app.notice.noticeOK || !strings.Contains(app.notice.notice, "已添加工作区") {
		t.Errorf("成功回执 = %q ok=%v", app.notice.notice, app.notice.noticeOK)
	}

	fake.wsErr = errors.New("目录不存在")
	app.createWorkspace("/work/missing")
	if app.notice.noticeOK || !strings.Contains(app.notice.notice, "添加工作区失败") {
		t.Errorf("失败回执 = %q ok=%v", app.notice.notice, app.notice.noticeOK)
	}
	if len(app.workspace.list) != 2 {
		t.Errorf("失败不应改动列表: %+v", app.workspace.list)
	}
}

// 工作区列表按工作区分组展示任务，并直接显示待确认/运行中/隔离徽标。
func TestTaskSidebarGroupsSessionsAndShowsBadges(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.workspaces = []backend.Workspace{
		{ID: "ws-a", Name: "项目 A", Path: "/work/a"},
		{ID: "ws-b", Name: "项目 B", Path: "/work/b", IsGit: true},
	}
	fake.sessions = []backend.SessionMeta{
		{ID: "s-a1", Title: "任务一", WorkspaceID: "ws-a", WorkDir: "/work/a"},
		{ID: "s-b1", Title: "隔离任务", WorkspaceID: "ws-b", WorkDir: "/work/b/.worktrees/s-b1", Worktree: &backend.WorktreeMeta{Branch: "task/s-b1"}},
	}
	app.refreshSessions()
	app.workspace.list = fake.workspaces
	app.session.running["s-a1"] = true
	app.permPending["s-a1"] = &pendingPermission{req: backend.PermissionRequest{Tool: "bash"}}

	app.nav = "skills"
	nav := ui.NewTester(app.leftNav, 320, 720)
	expectLabel(t, nav, "对话", false)
	expectLabel(t, nav, "项目 A", true)
	expectLabel(t, nav, "项目 B", true)
	expectLabel(t, nav, "任务一", true)
	expectLabel(t, nav, "隔离任务", true)
	expectLabel(t, nav, "待确认", true)
	expectLabel(t, nav, "隔离", true)

	// 点击后台任务切换到对应会话并进入对话内容。
	if err := nav.Click("隔离任务"); err != nil {
		t.Fatalf("点击任务: %v", err)
	}
	if app.session.sessionID != "s-b1" {
		t.Errorf("点击任务后当前会话 = %q, want s-b1", app.session.sessionID)
	}
	if app.nav != "chat" {
		t.Errorf("点击任务后应显示对话内容，nav=%q", app.nav)
	}
}

// 每个工作区下的任务列表可单独折叠，不影响其他工作区。
func TestTaskSidebarCollapsesSessionsPerWorkspace(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.workspaces = []backend.Workspace{
		{ID: "ws-a", Name: "项目 A", Path: "/work/a"},
		{ID: "ws-b", Name: "项目 B", Path: "/work/b"},
	}
	fake.sessions = []backend.SessionMeta{
		{ID: "s-a1", Title: "任务 A1", WorkspaceID: "ws-a", WorkDir: "/work/a"},
		{ID: "s-b1", Title: "任务 B1", WorkspaceID: "ws-b", WorkDir: "/work/b"},
	}
	app.workspace.list = fake.workspaces
	app.refreshSessions()
	app.nav = "skills"
	nav := ui.NewTester(app.leftNav, 320, 720)
	expectLabel(t, nav, "任务 A1", true)
	expectLabel(t, nav, "任务 B1", true)

	if err := nav.Click("项目 A"); err != nil {
		t.Fatalf("点击工作区折叠: %v", err)
	}
	expectLabel(t, nav, "任务 A1", false)
	expectLabel(t, nav, "任务 B1", true)
	if !app.workspace.collapsedTasks["ws-a"] || app.workspace.collapsedTasks["ws-b"] {
		t.Fatalf("折叠状态异常: %+v", app.workspace.collapsedTasks)
	}

	if err := nav.Click("项目 A"); err != nil {
		t.Fatalf("再次点击展开: %v", err)
	}
	expectLabel(t, nav, "任务 A1", true)
	if app.workspace.collapsedTasks["ws-a"] {
		t.Fatal("再次点击应展开任务列表")
	}
}

// 未选择任务时不渲染对话与输入区，只提示先添加工作区或新建任务。
func TestNoSessionShowsGuideInsteadOfChat(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.sessions = nil
	fake.workspaces = nil
	app.workspace.list = nil
	app.refreshSessions()
	tt := renderChatView(app, 1000, 700)
	expectLabel(t, tt, "先添加本机工作区", true)
	expectLabel(t, tt, "有什么可以帮你？", false)

	app.workspace.list = []backend.Workspace{{ID: "ws-1", Name: "项目", Path: "/work/p"}}
	tt = renderChatView(app, 1000, 700)
	expectLabel(t, tt, "选择或新建任务", true)
	expectLabel(t, tt, "在左侧工作区点击 + 新建任务", true)
}

// 输入框底部模型右侧展示工作区文件夹名，悬浮显示完整路径；隔离任务仍展示所属工作区。
func TestChatFooterShowsWorkspacePath(t *testing.T) {
	app, _ := newTestApp("chat")
	tt := renderChatView(app, 1000, 700)
	// 可见文案只显示文件夹名，完整路径保留在悬浮提示中。
	expectLabel(t, tt, "default", true)

	app.session.sessions[0].Worktree = &backend.WorktreeMeta{
		RepoRoot: "/work/default", Path: "/cache/worktrees/s-test", Branch: "desktop-agent/s-test",
	}
	app.session.sessions[0].WorkDir = "/cache/worktrees/s-test"
	tt = renderChatView(app, 1000, 700)
	expectLabel(t, tt, "default", true)
	if _, ok := tt.Find("/cache/worktrees/s-test"); ok {
		t.Errorf("隔离任务不应把 worktree 路径当作工作区名展示")
	}
}

// 新建任务弹窗：Git 工作区分支隔离开关默认关闭，可按需开启；普通目录提示共享目录风险。
func TestNewTaskDialogGitIsolationDefaultOff(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.sessions = nil
	fake.workspaces = []backend.Workspace{
		{ID: "ws-git", Name: "仓库", Path: "/work/repo", IsGit: true},
		{ID: "ws-plain", Name: "普通目录", Path: "/work/plain"},
	}
	app.workspace.list = fake.workspaces

	app.openNewTaskDialog("ws-git")
	if !app.workspace.taskOpen || app.workspace.taskIsolate {
		t.Fatalf("Git 工作区新建任务默认不应隔离: open=%v isolate=%v", app.workspace.taskOpen, app.workspace.taskIsolate)
	}
	tt := ui.NewTester(app.view, 1000, 700)
	expectLabel(t, tt, "在独立 worktree 中运行", true)
	// 保持默认不隔离创建：共享目录会话且不带 worktree。
	app.createSession("ws-git", false)
	if app.workspace.taskOpen {
		t.Error("创建成功后应关闭新建任务弹窗")
	}
	if len(fake.sessions) != 1 {
		t.Fatalf("应创建一个会话: %+v", fake.sessions)
	}
	if fake.sessions[0].Worktree != nil || fake.sessions[0].WorkspaceID != "ws-git" {
		t.Errorf("默认不隔离时不应创建 worktree: %+v", fake.sessions[0])
	}
	if app.session.sessionID != fake.sessions[0].ID {
		t.Errorf("创建后应切到新会话: %q want %q", app.session.sessionID, fake.sessions[0].ID)
	}

	app.openNewTaskDialog("ws-plain")
	if !app.workspace.taskOpen || app.workspace.taskIsolate {
		t.Fatalf("普通目录不应默认隔离: open=%v isolate=%v", app.workspace.taskOpen, app.workspace.taskIsolate)
	}
	tt = ui.NewTester(app.view, 1000, 700)
	expectLabel(t, tt, "该工作区不是 Git 仓库：新任务共享同一目录并行执行，修改可能互相影响。", true)
}

// 默认隔离创建：会话带 worktree 元数据，主目录保持原路径。
func TestCreateSessionIsolatedUsesWorktree(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.sessions = nil
	fake.workspaces = []backend.Workspace{{ID: "ws-git", Name: "仓库", Path: "/work/repo", IsGit: true}}
	app.workspace.list = fake.workspaces
	app.createSession("ws-git", true)
	if len(fake.sessions) != 1 {
		t.Fatalf("应创建一个会话: %+v", fake.sessions)
	}
	meta := fake.sessions[0]
	if meta.Worktree == nil || meta.WorkDir == "/work/repo" || meta.WorkDir == "" {
		t.Errorf("隔离会话应有独立 worktree 目录: %+v", meta)
	}
}

// 移除工作区走确认流程并刷新列表。
func TestRemoveWorkspaceWithConfirm(t *testing.T) {
	app, _ := newTestApp("settings")
	app.confirmRemoveWorkspace(app.workspace.list[0])
	if !app.confirm.open || app.confirm.pending == nil {
		t.Fatal("移除工作区应弹二次确认")
	}
	app.resolveConfirm(true)
	if len(app.workspace.list) != 0 {
		t.Errorf("确认移除后列表应为空: %+v", app.workspace.list)
	}
}

// worktree 任务可查看差异并确认合并分支。
func TestWorktreeDiffAndMergeAction(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.sessions = []backend.SessionMeta{{
		ID: "s-wt", Title: "隔离任务", WorkspaceID: "ws-1", WorkDir: "/worktrees/s-wt",
		Worktree: &backend.WorktreeMeta{RepoRoot: "/work/repo", Path: "/worktrees/s-wt", Branch: "task/s-wt"},
	}}
	fake.worktreeDiffs = map[string]string{"s-wt": "diff --git a/a.txt b/a.txt\n+hello"}
	app.refreshSessions()
	app.openSessionByID("s-wt")

	app.openWorktreeDiff("s-wt", "task/s-wt")
	if !app.workspace.diffOpen || app.workspace.diffText == "" {
		t.Fatalf("差异弹窗未加载: open=%v text=%q err=%q", app.workspace.diffOpen, app.workspace.diffText, app.workspace.diffErr)
	}
	tt := ui.NewTester(app.view, 1000, 700)
	expectLabel(t, tt, "diff --git a/a.txt b/a.txt\n+hello", true)
	expectLabel(t, tt, "Worktree 差异 · task/s-wt", true)

	app.mergeWorktreeAction("s-wt", "task/s-wt")
	if !app.confirm.open {
		t.Fatal("合并前应二次确认")
	}
	app.resolveConfirm(true)
	if len(fake.mergedWorktrees) != 1 || fake.mergedWorktrees[0] != "s-wt" {
		t.Errorf("MergeWorktree 调用 = %v", fake.mergedWorktrees)
	}
	if !app.notice.noticeOK || !strings.Contains(app.notice.notice, "已合并分支") {
		t.Errorf("合并成功回执 = %q ok=%v", app.notice.notice, app.notice.noticeOK)
	}
}
