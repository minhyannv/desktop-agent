package frontend

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"desktop-agent/backend"
)

// allKnownEventKinds 必须与 backend/agent/events.go 的 AgentEventKind 常量
// 一一对应。新增事件类型时同步加到这里，否则完整性测试守护不到它。
var allKnownEventKinds = []string{
	backend.EventTurnStart,
	backend.EventToolStart,
	backend.EventToolEnd,
	backend.EventTextDelta,
	backend.EventTextCommit,
	backend.EventError,
	backend.EventTurnCancel,
	backend.EventTurnEnd,
	backend.EventCronFire,
	backend.EventCronEnd,
	backend.EventSubStart,
	backend.EventSubTurn,
	backend.EventSubToolStart,
	backend.EventSubToolEnd,
	backend.EventSubEnd,
	backend.EventCompactStart,
	backend.EventCompactEnd,
	backend.EventMemoryStart,
	backend.EventMemoryEnd,
}

// captureWarnings 临时接管默认 logger，用于断言告警是否产生。
func captureWarnings(t *testing.T) *bytes.Buffer {
	t.Helper()
	buf := &bytes.Buffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return buf
}

// TestHandleEventRoutesAllKnownKinds 守护分派表完整性：每种已知事件都必须
// 落到三个处理器之一，不能被当成未处理事件告警。新增事件忘记接线时会失败。
func TestHandleEventRoutesAllKnownKinds(t *testing.T) {
	buf := captureWarnings(t)
	app, _ := newTestApp("chat")
	for _, kind := range allKnownEventKinds {
		app.handleEvent(backend.AgentEvent{Kind: kind})
	}
	if strings.Contains(buf.String(), "unhandled agent event") {
		t.Errorf("有已知事件落到 default 分支: %s", buf.String())
	}
}

// TestHandleEventNoticeKindsProduceSystemLines 锁住 4 个 notice 事件的归属：
// 压缩与记忆提示必须落系统行，不能被改分派到回合或子代理处理器。
func TestHandleEventNoticeKindsProduceSystemLines(t *testing.T) {
	app, _ := newTestApp("chat")
	for _, kind := range []string{
		backend.EventCompactStart, backend.EventCompactEnd,
		backend.EventMemoryStart, backend.EventMemoryEnd,
	} {
		before := len(app.entries)
		app.handleEvent(backend.AgentEvent{Kind: kind})
		if len(app.entries) != before+1 {
			t.Errorf("%s 应追加 1 条系统行, got %d 条新增", kind, len(app.entries)-before)
		}
	}
}

// TestHandleEventUnknownKindIsSilent 锁住修复前的现状：未知事件被 default
// 塞给 handleNoticeEvent，后者的 switch 没有匹配分支，于是静默消失。
// 修分派表时翻转为「必须产生带 kind 的 warn」。
func TestHandleEventUnknownKindIsSilent(t *testing.T) {
	buf := captureWarnings(t)
	app, _ := newTestApp("chat")
	app.handleEvent(backend.AgentEvent{Kind: "future_event", Tool: "some_tool"})
	if strings.Contains(buf.String(), "unhandled") {
		t.Errorf("现状：未知事件应静默丢弃, got %q", buf.String())
	}
}
