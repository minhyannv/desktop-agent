package frontend

import (
	"testing"

	"desktop-agent/backend"
)

// 并发 pending 计数：第一个完成不解除第二个的 pending；minVersion 单调不回退；markCommitted 不清并发 pending。
func TestVersionWatermarkConcurrentPendingAndMonotonic(t *testing.T) {
	var w versionWatermark
	w.beginPending()
	w.beginPending()
	w.settle(100) // 第 1 个完成，第 2 个仍在飞
	if w.allows(100) || w.allows(200) {
		t.Fatal("还有后台变更未返回时不应允许快照覆盖乐观态")
	}
	w.settle(80) // 第 2 个更晚完成但携带较低 postVersion：minVersion 不得回退到 80
	if w.minVersion != 100 || w.allows(95) || !w.allows(100) {
		t.Fatalf("minVersion 必须单调不减（保持 100），got min=%d allows95=%v allows100=%v", w.minVersion, w.allows(95), w.allows(100))
	}
	w.clear()
	w.beginPending()
	w.markCommitted(50)
	if w.allows(60) {
		t.Fatal("markCommitted 不得清除在途 beginPending 的 pending 闸门")
	}
	w.markCommitted(30) // 更老的事件版本不能把下界拉低到 30
	if w.minVersion != 50 {
		t.Fatalf("markCommitted 也应保持 minVersion 单调不减，got %d", w.minVersion)
	}
}

// EventTextCommit 定稿替换 tr.final，使实时展示与落盘的 TurnSummary.Final（最后定稿答复）口径一致。
func TestEventTextCommitKeepsFinalConsistentWithPersisted(t *testing.T) {
	app, _ := newTestApp("chat")
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnStart, Text: "q"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTextCommit, StreamID: "s1", Text: "中间讲解：先查一下"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTextCommit, StreamID: "s2", Text: "最终答复"})
	if app.chat.currentTurn == nil || app.chat.currentTurn.final != "最终答复" {
		t.Fatalf("tr.final 应为最新定稿文本而非多段累加，got %+v", app.chat.currentTurn)
	}
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnEnd})
	// 收尾后 TurnEnd 不得把最终答复丢掉或重复追加。
	if app.chat.entries[0].turn == nil || app.chat.entries[0].turn.final != "最终答复" {
		t.Fatalf("收尾后 final 应仍为最终答复，got %+v", app.chat.entries[0])
	}
}
