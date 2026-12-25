package backend

import (
	"testing"

	"desktop-agent/backend/agent"
)

// 纯流式文本/思考 delta 不应推进全局 StateVersion（否则前端 seqlock v1==v2 在流式期间反复丢快照）。
func TestStreamDeltaEventsDoNotBumpStateVersion(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)
	v0 := sys.StateVersion()
	var got AgentEvent
	sys.SetOnEvent(func(ev AgentEvent) { got = ev })

	sys.agent.Emit(agent.AgentEvent{Kind: agent.EventTextDelta, StreamID: "s1", Text: "tok1"})
	v1 := sys.StateVersion()
	if v1 != v0 {
		t.Fatalf("EventTextDelta 不应推进全局 StateVersion: before=%d after=%d", v0, v1)
	}
	if got.Version != v1 {
		t.Fatalf("流式事件仍应携带当前版本号供参考: got=%d want=%d", got.Version, v1)
	}

	sys.agent.Emit(agent.AgentEvent{Kind: agent.EventReasoningDelta, StreamID: "s1", Text: "think"})
	if gotV := sys.StateVersion(); gotV != v1 {
		t.Fatalf("EventReasoningDelta 也不应推进 StateVersion: before=%d after=%d", v1, gotV)
	}

	// 改变可观察状态的事件仍然推进版本并带新版本号。
	sys.agent.Emit(agent.AgentEvent{Kind: agent.EventTurnEnd})
	if gotV := sys.StateVersion(); gotV <= v1 || got.Version != gotV {
		t.Fatalf("状态变更事件应推进 StateVersion 并携带新版本: stateV=%d ev.Version=%d v1=%d", gotV, got.Version, v1)
	}
}
