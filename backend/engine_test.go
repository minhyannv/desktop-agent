package backend

import (
	"context"
	"testing"
	"time"

	"desktop-agent/backend/agent"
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
	dispatched := e.dispatchLocked("hello", "hello", nil)
	e.mu.Unlock()

	if dispatched {
		t.Fatal("Shutdown 后 dispatchLocked 不应派发回合")
	}
}

// 带图片附件的提交必须原样把附件交给执行函数，不存在静默降级为纯文本的路径。
func TestSubmitWithAttachmentsNeverDropsAttachments(t *testing.T) {
	gotIn := ""
	gotAtts := -1
	e := NewTurnEngine(TurnDeps{
		Ctx: context.Background(),
		RunTurn: func(_ context.Context, input string, atts []agent.Attachment) {
			gotIn = input
			gotAtts = len(atts)
		},
	})
	atts := []agent.Attachment{{Name: "pic.png", ImageDataURL: "data:image/png;base64,AAAA"}}
	if !e.SubmitWithAttachments("看这张图", atts) {
		t.Fatal("SubmitWithAttachments 应成功")
	}
	e.Wait(time.Second)
	if gotIn != "看这张图" || gotAtts != 1 {
		t.Fatalf("附件未被透传给执行函数: input=%q len(atts)=%d", gotIn, gotAtts)
	}
}

// displaySpyAgent 记录引擎转交的「模型输入/原始展示输入」与引导输入（测试斜杠展开链路用）。
type displaySpyAgent struct {
	done                  chan struct{}
	gotInput, gotDisplay  string
	steerInput, steerDisp string
}

func (s *displaySpyAgent) RunWithAttachments(context.Context, string, []agent.Attachment) {}
func (s *displaySpyAgent) RunWithDisplay(_ context.Context, input, display string, _ []agent.Attachment) {
	s.gotInput, s.gotDisplay = input, display
	if s.done != nil {
		close(s.done)
	}
}
func (s *displaySpyAgent) Steer(string) error { return nil }
func (s *displaySpyAgent) SteerDisplay(input, display string) error {
	s.steerInput, s.steerDisp = input, display
	return nil
}
func (s *displaySpyAgent) OpenSteering() {}
