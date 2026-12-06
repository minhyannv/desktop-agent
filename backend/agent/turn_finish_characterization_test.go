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

// 回合收尾 defer 的表征测试：锁住 finishTurn 的**现状**，包括其中三个
// 已知缺陷（审查清单 C1/C2/C3）。断言的是「现在实际怎么做」，不是
// 「理想中应该怎么做」——修缺陷时要单开 fix: commit 并同步改这里的断言。
//
// C1 blocked + 取消：同一个 defer 里两条条件互相改写，被拦截的输入反而落档。
// C2 error / max_tokens + 取消：状态被无条件覆盖成 cancelled，错误文本仍在。
// C3 blocked 不落档 → LastTurnOutcome 回读上一次触发的摘要。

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
		{"C1 blocked+取消 反而落档", turnBlocked, "敏感词拦截", false, true, 1, turnCancelled},
		{"C2 error+取消 状态丢失", turnError, "LLM 调用失败", false, true, 1, turnCancelled},
		{"C2 max_tokens+取消 状态丢失", turnMaxTokens, "max_tokens: recovery limit reached", false, true, 1, turnCancelled},
		{"done+取消（未 finalized）也改判", turnDone, "", false, true, 1, turnCancelled},
		{"finalized 后取消不改判（B 类契约）", turnDone, "", true, true, 1, turnDone},
		{"未知状态只要不是 blocked 就落档", "weird", "", false, false, 1, "weird"},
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
			// 状态被覆盖时错误文本原样保留，这是 C2 的可观察特征。
			if turns[0].Error != c.errText {
				t.Errorf("落档错误文本=%q, want %q", turns[0].Error, c.errText)
			}
		})
	}
}

// TestRunBlockedWithCancelledContextPersists 端到端复现 C1：
// 提交拦截发生在回合最前面，但已取消的 ctx 让收尾 defer 把 blocked 改写成
// cancelled，于是本不该留痕的输入被落档。
func TestRunBlockedWithCancelledContextPersists(t *testing.T) {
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
	if len(turns) != 1 {
		t.Fatalf("C1 现状：应落 1 条摘要, got %d", len(turns))
	}
	if turns[0].Result != turnCancelled {
		t.Errorf("C1 现状：状态被覆盖成 %q, want cancelled", turns[0].Result)
	}
	if turns[0].Error != "敏感词拦截" {
		t.Errorf("拦截原因=%q, 应保留在 errText", turns[0].Error)
	}
}

// TestRunErrorWithCancelledContextLosesStatus 端到端复现 C2：
// 未配置模型在 prepareTurn 里以 error 终止，已取消的 ctx 让收尾 defer
// 把状态覆盖成 cancelled，错误文本虽在，错误态却丢了。
func TestRunErrorWithCancelledContextLosesStatus(t *testing.T) {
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
		t.Fatalf("C2 现状：应落 1 条摘要, got %d", len(turns))
	}
	if turns[0].Result != turnCancelled {
		t.Errorf("C2 现状：error 被覆盖成 %q, want cancelled", turns[0].Result)
	}
	if !strings.Contains(turns[0].Error, "尚未配置模型") {
		t.Errorf("C2 现状：错误文本应保留, got %q", turns[0].Error)
	}
}

// TestBlockedTurnReusesPreviousOutcome 复现 C3 的根因：
// blocked 不落档，HistoryTurns 长度不变，LastTurnOutcome 于是回读到
// 上一次触发的摘要。cron 执行器据此把「本次被拦截」归档成 completed，
// 并携带上一次的最终回复。
func TestBlockedTurnReusesPreviousOutcome(t *testing.T) {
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
	blocked.Store(true)
	ag.Run(context.Background(), "第二次被拦")

	turns := ag.HistoryTurns()
	if len(turns) != 1 {
		t.Fatalf("C3 现状：第二次不应新增摘要, got %d 条", len(turns))
	}
	result, errText, ok := ag.LastTurnOutcome()
	if !ok || result != turnDone || errText != "" {
		t.Errorf("C3 现状：LastTurnOutcome 应回读第一次的 done, got (%q,%q,%v)", result, errText, ok)
	}
	if got := ag.LastAssistantText(); got != "第一次的最终回复" {
		t.Errorf("C3 现状：FinalText 应为上一次回复 %q, got %q", "第一次的最终回复", got)
	}
}
