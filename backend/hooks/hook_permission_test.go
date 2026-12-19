package hooks

import (
	"context"
	"strings"
	"testing"
)

// 无人值守调用（cron 及其子代理）即使全局注入 UI 询问通道也绝不弹窗，需确认时安全拒绝。
func TestUnattendedPermissionNeverAsks(t *testing.T) {
	h, asked := recordingHook(PermissionAllowOnce)
	hook := NewPermissionHook(h.Approvals(), fakePolicy{})
	tc := &ToolCallCtx{Name: "bash", Unattended: true, Ctx: context.Background(),
		Input: map[string]any{"command": "echo hi"}}
	if got := hook(tc); !strings.Contains(got, "unattended") {
		t.Fatalf("应给出无人值守拒绝原因, got %q", got)
	}
	if len(*asked) != 0 {
		t.Error("无人值守调用不应触发审批弹窗")
	}
	// 配置为「无需审批」时仍可放行，且不弹窗
	allowHook := NewPermissionHook(h.Approvals(), fakePolicy{toolModes: map[string]PermissionMode{"bash": ModeAllow}})
	if got := allowHook(tc); got != "" {
		t.Errorf("无需审批的无人值守调用应放行, got %q", got)
	}
	if len(*asked) != 0 {
		t.Error("无需审批时也不应弹窗")
	}
	// 普通交互调用仍然走询问通道
	tc.Unattended = false
	if got := hook(tc); got != "" {
		t.Errorf("交互调用应允许, got %q", got)
	}
	if len(*asked) != 1 {
		t.Error("交互调用应弹出一次审批")
	}
}
