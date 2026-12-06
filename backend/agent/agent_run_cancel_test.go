package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"desktop-agent/backend/config"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/mcp"
	"desktop-agent/backend/memory"
	"desktop-agent/backend/plan"
	"desktop-agent/backend/recovery"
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
// 主 LLM 指向 llmURL，记忆辅助 LLM 指向 memURL（空记忆目录下 LoadMemories
// 不会发请求，只有回合末的 ExtractMemories 会——正是测试需要的注入缝）。
func buildRunTestAgent(t *testing.T, llmURL, memURL string) *Agent {
	t.Helper()
	dataDir := t.TempDir()
	cfg := config.LoadConfigFrom(filepath.Join(dataDir, "config.json"))
	if err := cfg.SetModels([]config.ModelConfig{{Name: "test", BaseURL: llmURL, APIKey: "test"}}, "test"); err != nil {
		t.Fatal(err)
	}
	ag := &Agent{
		cfg:             cfg,
		hooks:           hooks.NewHookSystem(),
		catalog:         skill.NewSkillCatalog(filepath.Join(dataDir, "skills")),
		memory:          memory.NewMemorySystem(filepath.Join(dataDir, ".memory"), filepath.Join(dataDir, ".memory", "MEMORY.md"), NewLLMClient(memURL, "test"), "test"),
		todos:           plan.NewStore(),
		sessions:        session.NewStore(filepath.Join(dataDir, "sessions")),
		tools:           tools.NewToolRegistry(),
		mcpManager:      mcp.NewMCPManager(cfg, context.Background()),
		recoveryState:   &recovery.State{},
		memExtractTurns: 1, // 首回合末即提取：取消信号经记忆端点注入回合收尾窗口
	}
	ag.streamDisabled.Store(true) // 测试服务器返回 plain JSON：直接走非流式路径
	return ag
}

// 取消信号落在「最终答案已入历史、回合收尾未完成」的窗口内（这里从回合末
// 记忆提取的辅助 LLM 端点注入）时，回合状态不得被覆盖为 cancelled：
// 否则 cron 任务实质完成却会被记成「已手动取消」，输出清空、结果邮件不发。
func TestRunCancelledAfterFinalAnswerKeepsDone(t *testing.T) {
	// 记忆辅助端点：收到请求即取消回合 ctx（恰好落在收尾窗口内）
	var ctxCancel context.CancelFunc
	var memHits atomic.Int32
	memSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if memHits.Add(1) == 1 {
			ctxCancel()
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatCompletionJSON("[]"))
	}))
	defer memSrv.Close()

	mainSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatCompletionJSON("任务完成"))
	}))
	defer mainSrv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctxCancel = cancel

	ag := buildRunTestAgent(t, mainSrv.URL, memSrv.URL)
	ag.bindSession(session.NewSessionID(), nil, nil)

	done := make(chan struct{})
	go func() {
		ag.Run(ctx, "跑一个任务")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("Run 未在 30s 内返回")
	}

	turns := ag.HistoryTurns()
	if len(turns) != 1 {
		t.Fatalf("回合数=%d, want 1", len(turns))
	}
	if turns[0].Result != "done" {
		t.Errorf("回合状态=%q, want done：最终答案已入历史，收尾窗口内的取消不得改判", turns[0].Result)
	}
}

// 对照：取消落在回合中途（首轮 LLM 调用前已取消）时，状态仍应为 cancelled。
func TestRunCancelledMidTurnStaysCancelled(t *testing.T) {
	mainSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatCompletionJSON("不应到达"))
	}))
	defer mainSrv.Close()

	memSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatCompletionJSON("[]"))
	}))
	defer memSrv.Close()

	ag := buildRunTestAgent(t, mainSrv.URL, memSrv.URL)
	ag.bindSession(session.NewSessionID(), nil, nil)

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
