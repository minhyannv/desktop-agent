package frontend

import (
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestSwitchWorkspaceUpdatesStateAndIgnoresStaleSnapshot(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.cfg.WorkDir = "/work/a"
	fake.recent = []string{"/work/old"}
	app.workspace.current = "/work/a"
	app.workspace.recent = []string{"/work/old"}
	app.workspace.open = true
	app.snapshotSeq.Store(3) // 模拟点击前已发起、序号为 3 的在途快照

	app.switchWorkspace("/work/b")
	if len(fake.switchCalls) != 1 || fake.switchCalls[0] != "/work/b" {
		t.Fatalf("SwitchWorkspace 调用 = %v, want [/work/b]", fake.switchCalls)
	}
	if app.workspace.current != "/work/b" || app.workspace.open {
		t.Errorf("切换成功应更新当前目录并关闭弹窗: current=%q open=%v", app.workspace.current, app.workspace.open)
	}
	if len(app.workspace.recent) != 2 || app.workspace.recent[0] != "/work/a" || app.workspace.recent[1] != "/work/old" {
		t.Errorf("最近目录 = %v, want [/work/a /work/old]", app.workspace.recent)
	}
	if !app.notice.noticeOK || !strings.Contains(app.notice.notice, "/work/b") {
		t.Errorf("成功回执 = %q ok=%v", app.notice.notice, app.notice.noticeOK)
	}

	// 发起于切换前的旧快照不得把当前/最近目录回滚。
	app.applyStateSnapshots(stateSnapshots{
		seq: 3, workDir: "/work/a", recentWorkspaces: []string{"/work/old"},
	})
	if app.workspace.current != "/work/b" || len(app.workspace.recent) != 2 || app.workspace.recent[0] != "/work/a" {
		t.Errorf("旧快照覆盖了本地切换态: current=%q recent=%v", app.workspace.current, app.workspace.recent)
	}
	// 切换后发起的新快照正常应用。
	app.applyStateSnapshots(stateSnapshots{
		seq: 4, workDir: "/work/b", recentWorkspaces: []string{"/work/a", "/work/old"},
	})
	if app.workspace.current != "/work/b" || len(app.workspace.recent) != 2 {
		t.Errorf("新快照应正常同步: current=%q recent=%v", app.workspace.current, app.workspace.recent)
	}
}

func TestSwitchWorkspaceFailureKeepsDialogAndShowsError(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.cfg.WorkDir = "/work/a"
	app.workspace.current = "/work/a"
	app.workspace.open = true
	fake.switchErr = errors.New("有回合正在运行，暂不能切换工作区")

	app.switchWorkspace("/work/b")
	if app.workspace.open != true {
		t.Error("切换失败应保留弹窗以就地展示原因")
	}
	if app.workspace.busy {
		t.Error("失败后 busy 应复位")
	}
	if app.workspace.current != "/work/a" || fake.cfg.WorkDir != "/work/a" {
		t.Errorf("失败不得改动当前目录: ui=%q backend=%q", app.workspace.current, fake.cfg.WorkDir)
	}
	if app.workspace.err == "" || !strings.Contains(app.workspace.err, "有回合正在运行") {
		t.Errorf("弹窗错误 = %q", app.workspace.err)
	}
	if app.notice.noticeOK || !strings.Contains(app.notice.notice, "切换工作目录失败") {
		t.Errorf("失败回执 = %q ok=%v", app.notice.notice, app.notice.noticeOK)
	}
}

func TestOpenWorkspaceDialogSyncsCurrentAndRecent(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.cfg.WorkDir = "/work/new"
	fake.recent = []string{"/work/old"}
	app.workspace.current = "/stale"
	app.snapshotSeq.Store(7)

	app.openWorkspaceDialog()
	if !app.workspace.open || app.workspace.current != "/work/new" {
		t.Errorf("打开弹窗状态不符: open=%v current=%q", app.workspace.open, app.workspace.current)
	}
	if len(app.workspace.recent) != 1 || app.workspace.recent[0] != "/work/old" {
		t.Errorf("最近目录 = %v, want [/work/old]", app.workspace.recent)
	}
	if app.workspace.seq != 7 {
		t.Errorf("打开时读取最新状态应推进 seq=7, got %d", app.workspace.seq)
	}
}

func TestWorkspaceSidebarOpensDialogAndRecentClickSwitches(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.cfg.WorkDir = "/work/a"
	fake.recent = []string{"/work/b"}
	app.workspace.current = "/work/a"
	app.workspace.recent = []string{"/work/b"}

	nav := ui.NewTester(app.leftNav, 320, 640)
	if !nav.HasText("a") || nav.HasText("/work/a") {
		t.Fatalf("侧栏工作目录应只展示末级目录名，texts=%v", nav.Texts())
	}
	if err := nav.Click("a"); err != nil {
		t.Fatalf("点击侧栏当前工作目录: %v", err)
	}
	if !app.workspace.open {
		t.Fatal("点击侧栏工作目录入口应打开切换弹窗")
	}

	tt := ui.NewTester(app.view, 1000, 700)
	if err := tt.Click("/work/b"); err != nil {
		t.Fatalf("点击最近目录: %v", err)
	}
	if app.workspace.current != "/work/b" || app.workspace.open {
		t.Errorf("点击最近目录应切换并关闭弹窗: current=%q open=%v", app.workspace.current, app.workspace.open)
	}
	if len(fake.switchCalls) != 1 || fake.switchCalls[0] != "/work/b" {
		t.Errorf("SwitchWorkspace 调用 = %v, want [/work/b]", fake.switchCalls)
	}
}
