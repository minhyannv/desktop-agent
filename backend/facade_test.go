package backend

import (
	"context"
	"path/filepath"
	"testing"

	"desktop-agent/backend/config"
	"desktop-agent/backend/hooks"
)

// 门面只做 DTO 转换与通道转发；这里锁住 UI 注入的 UserAsker 能到达 hooks，
// 且 hooks 的 UserQuestion/UserAnswer 语义在转换中不丢。

func TestSetUserAskerReachesHookSystem(t *testing.T) {
	sys := &System{hooks: hooks.NewHookSystem()}
	var got hooks.UserQuestion
	sys.SetUserAsker(func(_ context.Context, q UserQuestion) UserAnswer {
		got = hooks.UserQuestion{Question: q.Question, Options: append([]string(nil), q.Options...)}
		return UserAnswer{Choice: q.Options[1]}
	})

	q := hooks.UserQuestion{Question: "选哪个？", Options: []string{"甲", "乙"}}
	ans, ok := sys.hooks.AskUser(context.Background(), q)
	if !ok {
		t.Fatal("门面转发的 UserAsker 未生效")
	}
	if ans.Cancelled || ans.Choice != "乙" {
		t.Errorf("答复 = %+v, want 选择乙", ans)
	}
	if got.Question != q.Question || len(got.Options) != 2 || got.Options[0] != "甲" {
		t.Errorf("DTO 转换后的问题 = %+v", got)
	}
}

// ask_user 不经过权限确认：弹窗已经是用户决策，不能问两次。
// 即便配置里被改成 ask（旧配置或误配），策略层也要兜住。
func TestAskUserNeverNeedsApproval(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	cfg := config.LoadConfigFrom(path)
	if err := cfg.SetPermission("ask_user", config.PermissionAsk); err != nil {
		t.Fatal(err)
	}
	if got := (permissionPolicy{cfg: cfg}).ToolMode("ask_user"); got != hooks.ModeAllow {
		t.Errorf("ask_user 审批模式 = %q, want allow", got)
	}
}
