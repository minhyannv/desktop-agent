package backend

import (
	"testing"

	"desktop-agent/backend/agent"
)

// 写操作门面与事件推进 StateVersion，纯读方法不推进版本（保证快照 seqlock 不自旋）。
func TestSystemStateVersionMonotonicAndReadsStable(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)
	v0 := sys.StateVersion()
	if err := sys.SetSensitiveWordEnabled(true); err != nil {
		t.Fatalf("SetSensitiveWordEnabled: %v", err)
	}
	v1 := sys.StateVersion()
	if v1 <= v0 {
		t.Fatalf("写操作应推进状态版本: before=%d after=%d", v0, v1)
	}

	// 快照采集期间会调用的只读接口不得改变状态版本，否则版本核对永远无法稳定。
	_ = sys.ListTools()
	_ = sys.ListCronJobs()
	_ = sys.CronRunning()
	_ = sys.ListSkills()
	_ = sys.Permissions()
	_ = sys.UsageStats()
	_ = sys.ModelHealth()
	_ = sys.MemoryEnabled()
	_ = sys.ListFileChanges()
	_ = sys.ListUserCommands()
	if got := sys.StateVersion(); got != v1 {
		t.Fatalf("纯读接口改变了状态版本: before=%d after=%d（会导致 seqlock 无法稳定）", v1, got)
	}

	// 事件携带发射时的服务端版本且严格递增。
	var got AgentEvent
	sys.SetOnEvent(func(ev AgentEvent) { got = ev })
	sys.agent.Emit(agent.AgentEvent{Kind: agent.EventCompactEnd})
	if got.Kind != EventCompactEnd || got.Version <= v1 {
		t.Fatalf("事件应携带大于之前的版本号: ev=%+v v1=%d", got, v1)
	}
}
