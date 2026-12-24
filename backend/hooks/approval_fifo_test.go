package hooks

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// 排队等待权限名额时取消 ctx：请求应立即返回拒绝，绝不排在前面弹窗后面继续触发询问。
func TestApprovalQueueDropsCancelledWhileWaiting(t *testing.T) {
	s := NewApprovalStore()
	firstEntered := make(chan struct{})
	releaseFirst := make(chan struct{})
	var calls atomic.Int32
	var mu sync.Mutex
	var order []string

	s.SetAsker(func(ctx context.Context, req PermissionRequest) PermissionDecision {
		if req.Scope == "first" {
			mu.Lock()
			order = append(order, "first")
			mu.Unlock()
			calls.Add(1)
			close(firstEntered)
			<-releaseFirst
			return PermissionAllowOnce
		}
		mu.Lock()
		order = append(order, req.Scope)
		mu.Unlock()
		calls.Add(1)
		return PermissionDeny
	})

	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	done1 := make(chan PermissionDecision, 1)
	go func() {
		done1 <- s.AskPermission(PermissionRequest{Ctx: ctx1, Scope: "first"}, nil)
	}()
	<-firstEntered

	// 第二个排队请求在队列里被取消：不应调用 asker。
	ctx2, cancel2 := context.WithCancel(context.Background())
	done2 := make(chan PermissionDecision, 1)
	go func() {
		done2 <- s.AskPermission(PermissionRequest{Ctx: ctx2, Scope: "second-cancelled"}, nil)
	}()
	// 第三个未取消请求应在 second 释放队列后按 FIFO 轮到它（不弹给已取消的 second）。
	done3 := make(chan PermissionDecision, 1)
	go func() {
		done3 <- s.AskPermission(PermissionRequest{Ctx: context.Background(), Scope: "third-alive"}, nil)
	}()

	time.Sleep(30 * time.Millisecond) // 给两个排队 goroutine 进入 select 的时间
	cancel2()
	close(releaseFirst)

	select {
	case got := <-done1:
		if got != PermissionAllowOnce {
			t.Errorf("first 应允许: %v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first 未及时完成")
	}
	select {
	case got := <-done2:
		if got != PermissionDeny {
			t.Errorf("排队内取消应返回拒绝: %v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("排队内取消的 second 未及时返回（可能死等 askMu）")
	}
	<-done3

	mu.Lock()
	gotOrder := append([]string(nil), order...)
	mu.Unlock()
	if len(gotOrder) != 2 || gotOrder[0] != "first" || gotOrder[1] != "third-alive" {
		t.Fatalf("取消的 second 不应触发 asker 或挤乱顺序: %v", gotOrder)
	}
}
