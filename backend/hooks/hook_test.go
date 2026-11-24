package hooks

import (
	"context"
	"testing"
)

// 权限询问必须尊重回合 ctx：Stop/Shutdown 后要么不弹窗，
// 要么即使 UI 返回允许也降级为拒绝，绝不执行用户已停止的操作。
func TestAskPermissionHonorsCanceledContext(t *testing.T) {
	t.Run("取消后不调用 asker", func(t *testing.T) {
		h := NewHookSystem()
		called := false
		h.SetAsker(func(context.Context, PermissionRequest) PermissionDecision {
			called = true
			return PermissionAllowOnce
		})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if dec := h.askPermission(PermissionRequest{Ctx: ctx, Scope: "bash:rm"}); dec != PermissionDeny {
			t.Errorf("已取消应拒绝，dec=%v", dec)
		}
		if called {
			t.Error("已取消时不应再弹窗")
		}
	})

	t.Run("asker 阻塞直到 ctx 取消", func(t *testing.T) {
		h := NewHookSystem()
		h.SetAsker(func(ctx context.Context, req PermissionRequest) PermissionDecision {
			<-ctx.Done()
			return PermissionAllowOnce // 模拟 UI 慢一步返回了允许
		})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if dec := h.askPermission(PermissionRequest{Ctx: ctx, Scope: "bash:rm"}); dec != PermissionDeny {
			t.Errorf("取消优先于迟到允许，dec=%v", dec)
		}
	})

	t.Run("正常路径允许", func(t *testing.T) {
		h := NewHookSystem()
		h.SetAsker(func(context.Context, PermissionRequest) PermissionDecision {
			return PermissionAllowOnce
		})
		if dec := h.askPermission(PermissionRequest{
			Ctx: context.Background(), Scope: "bash:git status",
		}); dec != PermissionAllowOnce {
			t.Errorf("正常允许应透传，dec=%v", dec)
		}
	})
}
