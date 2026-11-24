package backend

import (
	"context"
	"testing"
)

// Shutdown 必须先关门再 cancel/Wait；关门后任何新回合派发都应被拒绝。
func TestTurnEngineRejectsSubmitAfterBeginShutdown(t *testing.T) {
	e := NewTurnEngine(&System{Ctx: context.Background()})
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
