package frontend

import (
	"testing"

	"desktop-agent/backend"
)

// 后台会话的事件必须路由到自己的视图，不污染当前会话、不自动切换，
// 完成后标记未读并发送可点击直达该会话的系统通知。
func TestBackgroundSessionEventsRouteAndNotify(t *testing.T) {
	app, fake := newTestApp("chat")
	bg := backend.SessionMeta{ID: "s-bg", Title: "后台任务", WorkspaceID: "ws-1", WorkDir: "/work/default"}
	fake.sessions = append(fake.sessions, bg)
	app.session.sessions = append(app.session.sessions, bg)

	var notified struct {
		title, body, id string
		onClick         func()
	}
	app.desktop.away = func() bool { return true }
	app.desktop.notify = func(title, body, id string, onClick func()) {
		notified.title, notified.body, notified.id, notified.onClick = title, body, id, onClick
	}

	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnStart, SessionID: "s-bg", Text: "后台跑一下"})
	if app.session.sessionID != "s-test" {
		t.Fatalf("后台事件不应切换当前会话，当前=%q", app.session.sessionID)
	}
	if !app.session.running["s-bg"] {
		t.Fatal("后台会话应处于运行中")
	}
	if len(app.chat.entries) != 0 {
		t.Fatalf("后台事件不应写入当前会话视图，entries=%d", len(app.chat.entries))
	}

	app.handleEvent(backend.AgentEvent{Kind: backend.EventTextCommit, SessionID: "s-bg", Text: "后台结果"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnEnd, SessionID: "s-bg"})

	bgView := app.viewFor("s-bg")
	if len(bgView.entries) == 0 || bgView.entries[0].turn == nil || bgView.entries[0].turn.final != "后台结果" {
		t.Fatalf("后台事件应写入目标会话视图: %+v", bgView.entries)
	}
	if app.session.running["s-bg"] {
		t.Fatal("回合结束后应清除运行中标记")
	}
	if !app.session.unread["s-bg"] {
		t.Fatal("后台完成后应标记未读")
	}
	if notified.id != "desktop-agent-turn-s-bg" || notified.body != "后台结果" || notified.onClick == nil {
		t.Fatalf("应发送指向后台会话的通知: %+v", notified)
	}
	notified.onClick()
	if app.session.sessionID != "s-bg" {
		t.Fatalf("点击通知应切到后台会话，当前=%q", app.session.sessionID)
	}
}
