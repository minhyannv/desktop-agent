package hooks

import (
	"context"
	"testing"
)

// ask_user 的通道语义：无人值守直接降级、ctx 取消优先于答复、
// 正常答复原样回传。与权限确认分开，不能复用 PermissionAsker。

func TestAskUserNoChannel(t *testing.T) {
	ans, ok := NewHookSystem().AskUser(context.Background(), UserQuestion{Question: "选哪个？", Options: []string{"甲", "乙"}})
	if ok {
		t.Fatal("没有通道时 ok 必须为 false")
	}
	if !ans.Cancelled || ans.Choice != "" {
		t.Errorf("无通道答复 = %+v, want 未作答", ans)
	}
}

func TestAskUserReturnsChoice(t *testing.T) {
	h := NewHookSystem()
	h.SetUserAsker(func(_ context.Context, q UserQuestion) UserAnswer {
		if q.Question != "选哪个？" || len(q.Options) != 2 {
			t.Errorf("通道收到的问题 = %+v", q)
		}
		return UserAnswer{Choice: q.Options[0]}
	})
	ans, ok := h.AskUser(context.Background(), UserQuestion{Question: "选哪个？", Options: []string{"甲", "乙"}})
	if !ok || ans.Cancelled || ans.Choice != "甲" {
		t.Fatalf("答复 = %+v, ok=%v", ans, ok)
	}
}

func TestAskUserCancelWinsOverAnswer(t *testing.T) {
	h := NewHookSystem()
	h.SetUserAsker(func(_ context.Context, _ UserQuestion) UserAnswer {
		return UserAnswer{Choice: "甲"}
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ans, ok := h.AskUser(ctx, UserQuestion{Question: "选哪个？", Options: []string{"甲", "乙"}})
	if ok {
		t.Fatal("ctx 已取消时 ok 必须为 false（工具应降级而不是发问）")
	}
	if !ans.Cancelled {
		t.Errorf("取消答复 = %+v, want 未作答", ans)
	}
}

// SetUserAsker(nil) 后仍报告有通道，说明通道未清干净。
func TestAskUserChannelCanBeCleared(t *testing.T) {
	h := NewHookSystem()
	h.SetUserAsker(func(_ context.Context, _ UserQuestion) UserAnswer {
		return UserAnswer{Choice: "甲"}
	})
	h.SetUserAsker(nil)
	_, ok := h.AskUser(context.Background(), UserQuestion{Options: []string{"甲", "乙"}})
	if ok {
		t.Fatal("SetUserAsker(nil) 后仍报告有通道")
	}
}
