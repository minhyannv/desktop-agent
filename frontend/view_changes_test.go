package frontend

import (
	"strings"
	"testing"
	"time"

	"desktop-agent/backend"
)

// 对话页内嵌「本会话变更」条：可折叠、可展开 diff、可确认后回滚；
// 独立「文件变更」侧栏入口已移除。
func TestChatChangesSectionExpandDiffAndRollback(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.sessionID = "s1"
	app.session.sessionID = "s1"
	fake.fileChanges = []backend.FileChange{{
		ID:           "c1",
		SessionID:    "s1",
		Path:         "a.txt",
		Op:           "edit",
		Time:         time.Now().UnixMilli(),
		BeforeExists: true,
		BeforeSize:   3,
		AfterSize:    3,
		Diff:         "-old\n+new\n",
	}}
	app.applyStateSnapshots(app.fetchStateSnapshots("chat"))

	tt := renderChatView(app, 900, 760)
	expectLabel(t, tt, "收起变更 · 1 项", true)
	expectLabel(t, tt, "最近：a.txt", true)
	expectLabel(t, tt, "文件变更", false)
	expectLabel(t, tt, "-old\n+new\n", false)

	// 折叠后只保留摘要行，列表与 diff 入口隐藏。
	if err := tt.Click("收起变更 · 1 项"); err != nil {
		t.Fatalf("点击折叠变更失败: %v", err)
	}
	tt = renderChatView(app, 900, 760)
	expectLabel(t, tt, "本会话变更 · 1 项", true)
	expectLabel(t, tt, "查看 diff", false)

	if err := tt.Click("本会话变更 · 1 项"); err != nil {
		t.Fatalf("点击展开变更失败: %v", err)
	}
	tt = renderChatView(app, 900, 760)
	if err := tt.Click("查看 diff"); err != nil {
		t.Fatalf("点击查看 diff 失败: %v", err)
	}
	tt = renderChatView(app, 900, 760)
	expectLabel(t, tt, "-old\n+new\n", true)

	// 回滚先二次确认，确认后才调用后端并刷新当前会话列表。
	if err := tt.Click("回滚"); err != nil {
		t.Fatalf("点击回滚失败: %v", err)
	}
	if app.confirm.pending == nil {
		t.Fatal("回滚应弹出二次确认")
	}
	if len(fake.rollbackChangeCalls) != 0 {
		t.Fatalf("确认前不应调用后端回滚: %v", fake.rollbackChangeCalls)
	}
	app.resolveConfirm(true)
	if len(fake.rollbackChangeCalls) != 1 || fake.rollbackChangeCalls[0] != "c1" {
		t.Fatalf("确认后应回滚 c1: %v", fake.rollbackChangeCalls)
	}
	if len(app.snapshots.changes) != 0 {
		t.Fatalf("回滚后当前会话变更应刷新为空: %+v", app.snapshots.changes)
	}
	if !strings.Contains(app.notice.notice, "已回滚") || !app.notice.noticeOK {
		t.Fatalf("回滚成功应有提示: %+v", app.notice)
	}
}

// 回滚失败提示错误，并保留列表等待轮询对齐。
func TestChatChangesRollbackFailureNotice(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.rollbackChangeErr = errFakeRollback
	app.snapshots.changes = []backend.FileChange{{ID: "c1", Path: "a.txt", Op: "write"}}
	app.changeExpanded = map[string]bool{}
	tt := renderChatView(app, 900, 760)
	if err := tt.Click("回滚"); err != nil {
		t.Fatalf("点击回滚失败: %v", err)
	}
	app.resolveConfirm(true)
	if app.notice.notice == "" || app.notice.noticeOK || !strings.Contains(app.notice.notice, "回滚失败") {
		t.Fatalf("回滚失败应给出警示提示: %+v", app.notice)
	}
	if len(app.snapshots.changes) != 1 {
		t.Fatalf("回滚失败不应清空本地列表: %+v", app.snapshots.changes)
	}
}

var errFakeRollback = fakeError("文件在变更后已被修改")

type fakeError string

func (e fakeError) Error() string { return string(e) }
