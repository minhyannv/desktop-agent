package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"desktop-agent/backend/config"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/mcp"
	"desktop-agent/backend/memory"
	"desktop-agent/backend/plan"
	"desktop-agent/backend/session"
	"desktop-agent/backend/skill"
	"desktop-agent/backend/tools"
)

// chatCompletionJSON 构造一个最小合法的 chat.completion 响应体。
func chatCompletionJSON(content string) string {
	return fmt.Sprintf(`{"id":"c1","object":"chat.completion","created":1,"model":"m",`+
		`"choices":[{"index":0,"finish_reason":"stop",`+
		`"message":{"role":"assistant","content":%q}}],"usage":{}}`, content)
}

// buildRunTestAgent 构造一个可跑完整 Run 循环的最小 Agent：
// 依赖装配与组装根（backend.Setup）同构，主 LLM 指向 llmURL。
// 空记忆库下 LoadMemories 直接返回空，不会发请求。
func buildRunTestAgent(t *testing.T, llmURL string) *Agent {
	t.Helper()
	dataDir := t.TempDir()
	cfg := config.LoadConfigFrom(filepath.Join(dataDir, "config.json"))
	if err := cfg.SetModels([]config.ModelConfig{{Name: "test", BaseURL: llmURL, APIKey: "test"}}, "test"); err != nil {
		t.Fatal(err)
	}
	// Windows 上 memory.db 句柄不释放会卡住 TempDir 清理，测试结束必须 Close。
	memSys := memory.NewMemorySystem(filepath.Join(dataDir, ".memory"))
	t.Cleanup(memSys.Close)
	ag := NewAgent(Params{
		Cfg:      cfg,
		Tools:    tools.NewToolRegistry(),
		Hooks:    hooks.NewHookSystem(),
		Catalog:  skill.NewSkillCatalog(filepath.Join(dataDir, "skills")),
		Memory:   memSys,
		WorkDir:  dataDir,
		DataDir:  dataDir,
		MCP:      mcp.NewMCPManager(cfg, context.Background()),
		Todos:    plan.NewStore(),
		Sessions: session.NewStore(filepath.Join(dataDir, "sessions")),
	})
	ag.streamDisabled.Store(true) // 测试服务器返回 plain JSON：直接走非流式路径
	return ag
}

// 正常完成路径：主 LLM 直接给出最终答案，回合应落档为 done。
// 后台记忆提取已删除，本测试同时守住「Run 全循环端到端可用」的回归底线。
func TestRunCompletesWithDone(t *testing.T) {
	mainSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatCompletionJSON("任务完成"))
	}))
	defer mainSrv.Close()

	ag := buildRunTestAgent(t, mainSrv.URL)
	ag.Run(context.Background(), "跑一个任务")

	turns := ag.HistoryTurns()
	if len(turns) != 1 {
		t.Fatalf("回合数=%d, want 1", len(turns))
	}
	if turns[0].Result != "done" {
		t.Errorf("回合状态=%q, want done", turns[0].Result)
	}
}

// finalized 并发契约（单元级锁定，契约实现见 turn_state.go）：
// 最终答案已入历史（finalized）后，收尾窗口内到达的取消不得把 done 改判成
// cancelled——否则 cron 任务实质完成却会被记成「已手动取消」，输出清空、
// 结果邮件不发。回合内已明确的终态（error/max_tokens/blocked）同样不允许
// 被取消抹掉。原端到端注入缝（回合末记忆提取辅助 LLM）已随后台提取删除，
// 该窗口内不再有 I/O，改由本测试直接锁契约。
func TestCancellationReclassifiesContract(t *testing.T) {
	// finalized 后取消：不改判
	st := &turnState{status: turnDone, finalized: true}
	if st.cancellationReclassifies(context.Canceled) {
		t.Error("finalized 后取消仍改判：完成回合会被误记为已手动取消")
	}
	// 未 finalized 的 done：中途取消必须如实改判
	st = &turnState{status: turnDone}
	if !st.cancellationReclassifies(context.Canceled) {
		t.Error("中途取消未改判：cancelled 状态会丢失")
	}
	// 无取消信号不改判
	if (&turnState{status: turnDone}).cancellationReclassifies(nil) {
		t.Error("无取消信号却改判")
	}
	// 回合内已明确的终态不被取消改判
	for _, status := range []string{turnError, turnMaxTokens, turnBlocked} {
		if (&turnState{status: status}).cancellationReclassifies(context.Canceled) {
			t.Errorf("终态 %q 被取消改判", status)
		}
	}
}

// 对照：取消落在回合中途（首轮 LLM 调用前已取消）时，状态仍应为 cancelled。
func TestRunCancelledMidTurnStaysCancelled(t *testing.T) {
	mainSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatCompletionJSON("不应到达"))
	}))
	defer mainSrv.Close()

	ag := buildRunTestAgent(t, mainSrv.URL)

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 回合开始前已取消：中途取消路径

	ag.Run(ctx, "跑一个任务")

	turns := ag.HistoryTurns()
	if len(turns) != 1 {
		t.Fatalf("回合数=%d, want 1", len(turns))
	}
	if turns[0].Result != "cancelled" {
		t.Errorf("回合状态=%q, want cancelled：中途取消必须如实记录", turns[0].Result)
	}
}
