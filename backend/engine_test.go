package backend

import (
	"context"
	"testing"
)

// Shutdown 必须先关门再 cancel/Wait；关门后任何新回合派发都应被拒绝。
func TestTurnEngineRejectsSubmitAfterBeginShutdown(t *testing.T) {
	e := NewTurnEngine(TurnDeps{Ctx: context.Background()})
	if !e.tryLockOpen() {
		t.Fatal("正常状态应允许开回合")
	}
	e.mu.Unlock()

	e.BeginShutdown()
	if e.tryLockOpen() {
		e.mu.Unlock()
		t.Fatal("BeginShutdown 后不应再获得回合锁")
	}
	if e.Submit("hello") {
		t.Error("Shutdown 后 Submit 必须返回 false")
	}
}

// BeginShutdown 与 inflight.Add 必须在同一道门内：关门后即使调用方
// 已持有回合锁，也不能再派发新回合。
func TestTurnEngineDispatchRejectsAfterShutdown(t *testing.T) {
	e := NewTurnEngine(TurnDeps{Ctx: context.Background()})
	e.BeginShutdown()

	e.mu.Lock()
	dispatched := e.dispatchLocked("hello")
	e.mu.Unlock()

	if dispatched {
		t.Fatal("Shutdown 后 dispatchLocked 不应派发回合")
	}
}
