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
	backend.EventTurnInput,
	backend.EventToolStart,
	backend.EventToolEnd,
	backend.EventTextDelta,
	backend.EventTextCommit,
	backend.EventReasoningDelta,
	backend.EventReasoningCommit,
	backend.EventError,
	backend.EventTurnCancel,
	backend.EventTurnEnd,
	backend.EventCronFire,
	backend.EventCronEnd,
	backend.EventMCPChanged,
	backend.EventSubStart,
	backend.EventSubTurn,
	backend.EventSubToolStart,
	backend.EventSubToolEnd,
	backend.EventSubEnd,
	backend.EventCompactStart,
	backend.EventCompactEnd,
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

// TestHandleEventNoticeKindsProduceSystemLines 锁住 2 个压缩 notice 事件的归属：
// 上下文压缩提示必须落系统行，不能分派到回合或子代理处理器。
func TestHandleEventNoticeKindsProduceSystemLines(t *testing.T) {
	app, _ := newTestApp("chat")
	for _, kind := range []string{
		backend.EventCompactStart, backend.EventCompactEnd,
	} {
		before := len(app.chat.entries)
		app.handleEvent(backend.AgentEvent{Kind: kind})
		if len(app.chat.entries) != before+1 {
			t.Errorf("%s 应追加 1 条系统行, got %d 条新增", kind, len(app.chat.entries)-before)
		}
	}
}

// TestHandleEventUnknownKindWarns 断言未知事件留下带 kind / tool 的告警，
// 便于定位「新增事件忘记接线」或协议串号。
func TestHandleEventUnknownKindWarns(t *testing.T) {
	buf := captureWarnings(t)
	app, _ := newTestApp("chat")
	app.handleEvent(backend.AgentEvent{Kind: "future_event", Tool: "some_tool"})
	logs := buf.String()
	if !strings.Contains(logs, "unhandled agent event") {
		t.Fatalf("未知事件必须告警, got %q", logs)
	}
	if !strings.Contains(logs, "future_event") || !strings.Contains(logs, "some_tool") {
		t.Errorf("告警应带 kind 与 tool 便于定位, got %q", logs)
	}
}
