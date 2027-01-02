package backend

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openai/openai-go/v3"

	"desktop-agent/backend/cron"
	"desktop-agent/backend/sensitiveword"
	"desktop-agent/backend/session"
)

// TestCronRunJobBlockedDoesNotReusePreviousTrigger 锁住执行器的拦截语义：
// 会话里已有上一次成功触发的回复与摘要，本次触发被敏感词拦截（不落档）时，
// RunJob 必须返回本次的 blocked 与空 FinalText，不得把上一次结果当成完成归档或发邮件。
func TestCronRunJobBlockedDoesNotReusePreviousTrigger(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)
	sessions := session.NewStore(filepath.Join(t.TempDir(), "cron-sessions"))
	sys.cronSessions = sessions

	// 预置上一次触发：一条助手回复 + 一条 done 摘要。
	// job.ID="job1" 经 newAgent 映射为会话 ID "cron-job1"。
	const sessionID = "cron-job1"
	msgs := []openai.ChatCompletionMessageParamUnion{
		openai.UserMessage("第一次触发"),
		openai.AssistantMessage("第一次的最终回复"),
	}
	turns := []session.TurnSummary{{
		Items: []session.TurnItem{{Kind: session.TurnItemKindUser, Text: "第一次触发"}}, Final: "第一次的最终回复", Result: "done",
	}}
	if err := sessions.Save(sessionID, msgs, turns); err != nil {
		t.Fatal(err)
	}
	sessions.UpdateIndex(sessionID, "cron: 定时任务", 0)

	// 自定义敏感词：只命中本次 prompt。
	dict := filepath.Join(t.TempDir(), "sensitive-words.txt")
	if err := os.WriteFile(dict, []byte("内部代号xyz998\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sw := sensitiveword.New(dict)
	sw.SetEnabled(true)
	sys.sw = sw

	e := newAgentCronExecutor(sys)

	res := e.RunJob(context.Background(), cron.CronJob{ID: "job1", Prompt: "请处理内部代号xyz998", WorkspaceID: sys.Workspaces()[0].ID})

	if res.TurnStatus != "blocked" {
		t.Errorf("TurnStatus = %q, want blocked（旧实现会回读上次的 done）", res.TurnStatus)
	}
	if !strings.Contains(res.TurnErr, "内部代号xyz998") {
		t.Errorf("TurnErr = %q, 应包含本次拦截原因", res.TurnErr)
	}
	if res.FinalText != "" {
		t.Errorf("FinalText = %q, want 空（旧实现会带上一次的回复）", res.FinalText)
	}
}
