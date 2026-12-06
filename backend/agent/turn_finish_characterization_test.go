package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"desktop-agent/backend/config"
	"desktop-agent/backend/session"
)

// 回合收尾 defer 的状态矩阵与端到端回归。C1/C2/C3 已修复，这里断言的是
// **修复后的期望行为**。
//
// C1 blocked + 取消：终态优先，被拦截的输入不再落档。
// C2 error / max_tokens + 取消：状态不再被覆盖成 cancelled，错误文本保留。
// C3 blocked 不落档，但结局快照仍记录本回合，不再回读上一次触发的状态与回复。

// TestFinishTurnStatusPrecedence 直接覆盖收尾 defer 的状态判定矩阵。
// 每个用例用独立 Agent，避免会话摘要互相污染。
func TestFinishTurnStatusPrecedence(t *testing.T) {
	cases := []struct {
		name       string
		status     string
		errText    string
		finalized  bool
		canceled   bool
		wantTurns  int
		wantResult string
	}{
		{"done 正常落档", turnDone, "", false, false, 1, turnDone},
		{"blocked 不落档", turnBlocked, "敏感词拦截", false, false, 0, ""},
		{"blocked+取消 仍不落档（C1 已修）", turnBlocked, "敏感词拦截", false, true, 0, ""},
		{"error+取消 保留错误态（C2 已修）", turnError, "LLM 调用失败", false, true, 1, turnError},
		{"max_tokens+取消 保留状态（C2 已修）", turnMaxTokens, "max_tokens: recovery limit reached", false, true, 1, turnMaxTokens},
		{"done+取消（未 finalized）仍改判", turnDone, "", false, true, 1, turnCancelled},
		{"finalized 后取消不改判（B 类契约）", turnDone, "", true, true, 1, turnDone},
		{"未知状态只要不是 blocked 就落档", "weird", "", false, false, 1, "weird"},
		{"未知状态+取消 也不被覆盖", "weird", "", false, true, 1, "weird"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			memSrv, _ := newMemoryCounter()
			defer memSrv.Close()
			mainSrv := finalAnswerServer() // finishTurn 不发 LLM，仅满足构造参数
			defer mainSrv.Close()

			ag := buildRunTestAgent(t, mainSrv.URL, memSrv.URL)
			ag.bindSession(session.NewSessionID(), nil, nil)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if c.canceled {
				cancel()
			}

			st := &turnState{status: c.status, errText: c.errText, finalized: c.finalized}
			ag.finishTurn(ctx, st, "一条输入")

			turns := ag.HistoryTurns()
			if len(turns) != c.wantTurns {
				t.Fatalf("落档回合数=%d, want %d (turns=%+v)", len(turns), c.wantTurns, turns)
			}
			if c.wantTurns == 0 {
				return
			}
			if turns[0].Result != c.wantResult {
				t.Errorf("落档状态=%q, want %q", turns[0].Result, c.wantResult)
			}
			// 无论状态是否被改判，错误文本都原样落档。
			if turns[0].Error != c.errText {
				t.Errorf("落档错误文本=%q, want %q", turns[0].Error, c.errText)
			}
		})
	}
}

// TestRunBlockedWithCancelledContextDoesNotPersist 端到端守住 C1 的修复：
// 提交拦截发生在回合最前面，即使 ctx 已取消，收尾也不得把 blocked 改写，
// 被拦截的输入不应留痕。
func TestRunBlockedWithCancelledContextDoesNotPersist(t *testing.T) {
	memSrv, _ := newMemoryCounter()
	defer memSrv.Close()
	mainSrv, calls := newCountingFinalServer("不应到达")
	defer mainSrv.Close()

	ag := buildRunTestAgent(t, mainSrv.URL, memSrv.URL)
	ag.hooks.RegisterUserPromptSubmit(func(string) string { return "敏感词拦截" })
	ag.bindSession(session.NewSessionID(), nil, nil)

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 回合开始前已取消
	ag.Run(ctx, "被拦的输入")

	if got := calls.Load(); got != 0 {
		t.Errorf("被拦截输入仍触发了 %d 次 LLM 调用", got)
	}
	turns := ag.HistoryTurns()
	if len(turns) != 0 {
		t.Fatalf("被拦截输入不应落档, got %d 条: %+v", len(turns), turns)
	}
}

// TestRunErrorWithCancelledContextKeepsStatus 端到端守住 C2 的修复：
// 未配置模型在 prepareTurn 里以 error 终止，已取消的 ctx 不得把状态覆盖成
// cancelled，错误态与错误文本都要保留。
func TestRunErrorWithCancelledContextKeepsStatus(t *testing.T) {
	memSrv, _ := newMemoryCounter()
	defer memSrv.Close()
	mainSrv, calls := newCountingFinalServer("不应到达")
	defer mainSrv.Close()

	ag := buildRunTestAgent(t, mainSrv.URL, memSrv.URL)
	ag.cfg = config.LoadConfigFrom(filepath.Join(t.TempDir(), "config.json"))
	ag.bindSession(session.NewSessionID(), nil, nil)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ag.Run(ctx, "你好")

	if got := calls.Load(); got != 0 {
		t.Errorf("未配置模型仍触发了 %d 次 LLM 调用", got)
	}
	turns := ag.HistoryTurns()
	if len(turns) != 1 {
		t.Fatalf("应落 1 条摘要, got %d", len(turns))
	}
	if turns[0].Result != turnError {
		t.Errorf("error 态应保留, got %q", turns[0].Result)
	}
	if !strings.Contains(turns[0].Error, "尚未配置模型") {
		t.Errorf("错误文本应保留, got %q", turns[0].Error)
	}
}

// TestBlockedTurnDoesNotReusePreviousOutcome 守住 C3 的修复：
// blocked 不落档，但本回合结局快照仍记录 blocked 与拦截原因；
// 最终回复必须是空串，绝不借用上一次触发的回复。
func TestBlockedTurnDoesNotReusePreviousOutcome(t *testing.T) {
	memSrv, _ := newMemoryCounter()
	defer memSrv.Close()
	firstSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(chatCompletionJSON("第一次的最终回复")))
	}))
	defer firstSrv.Close()

	var blocked atomic.Bool
	ag := buildRunTestAgent(t, firstSrv.URL, memSrv.URL)
	ag.hooks.RegisterUserPromptSubmit(func(string) string {
		if blocked.Load() {
			return "敏感词拦截"
		}
		return ""
	})
	ag.bindSession(session.NewSessionID(), nil, nil)

	ag.Run(context.Background(), "第一次触发")
	if got := ag.LastTurnFinalText(); got != "第一次的最终回复" {
		t.Errorf("第一次回合的最终回复 = %q, want %q", got, "第一次的最终回复")
	}

	blocked.Store(true)
	ag.Run(context.Background(), "第二次被拦")

	turns := ag.HistoryTurns()
	if len(turns) != 1 {
		t.Fatalf("第二次不应新增摘要, got %d 条", len(turns))
	}
	result, errText, ok := ag.LastTurnOutcome()
	if !ok || result != turnBlocked || errText != "敏感词拦截" {
		t.Errorf("本回合结局应为 (%q,%q,true), got (%q,%q,%v)",
			turnBlocked, "敏感词拦截", result, errText, ok)
	}
	if got := ag.LastTurnFinalText(); got != "" {
		t.Errorf("被拦截回合不应有最终回复, got %q", got)
	}
	// 历史本身仍保留第一次的回复（UI 回显用），只是下游不再借它当本回合结果。
	if got := ag.LastAssistantText(); got != "第一次的最终回复" {
		t.Errorf("历史最近回复 = %q, want %q", got, "第一次的最终回复")
	}
}
