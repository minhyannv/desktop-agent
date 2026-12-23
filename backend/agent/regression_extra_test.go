package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"desktop-agent/backend/hooks"
	"desktop-agent/backend/session"
	"desktop-agent/backend/tools"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
)

// 取消/失败且未产生本回合最终答复的回合，TurnSummary.Final 不得借用上一回合的助手文本。
func TestSaveSessionFinalOnlyFromFinalizedTurn(t *testing.T) {
	srv := finalAnswerServer()
	defer srv.Close()
	ag, _, _ := buildRunTestAgentWith(t, srv.URL)
	ag.bindSession(session.NewSessionID(), nil, nil)
	ag.msgsAppend(openai.AssistantMessage("上一回合答复"))
	st := &turnState{status: turnError, errText: "boom", finalized: false}
	ag.finishTurn(context.Background(), st, "第二次")
	turns := ag.HistoryTurns()
	if len(turns) != 1 || turns[0].Final != "" {
		t.Fatalf("非 finalized 回合 Final 应为空: %+v", turns)
	}
}

// 子代理 finish_reason=length：先升级 max_tokens 重试，仍截断则保留正文并续写，不把半截文本当最终答复。
func TestSubagentLengthEscalatesAndContinues(t *testing.T) {
	call := 0
	var maxTokensSeen []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call++
		var body struct {
			MaxTokens int `json:"max_tokens"`
			Messages  []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		maxTokensSeen = append(maxTokensSeen, body.MaxTokens)
		// 请求消息中不得出现连续两条 user 消息。
		lastRole := ""
		for _, m := range body.Messages {
			if m.Role == "user" && lastRole == "user" {
				t.Errorf("请求出现连续 user 消息: %+v", body.Messages)
			}
			lastRole = m.Role
		}
		w.Header().Set("Content-Type", "application/json")
		switch call {
		case 1:
			fmt.Fprint(w, `{"id":"c1","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"finish_reason":"length","message":{"role":"assistant","content":"partial-1"}}],"usage":{}}`)
		case 2:
			fmt.Fprint(w, `{"id":"c2","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"finish_reason":"length","message":{"role":"assistant","content":"partial-2"}}],"usage":{}}`)
		default:
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"id":"c3","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"final answer"}}],"usage":{}}`)
		}
	}))
	defer srv.Close()
	ag := newLiteralAgentForURL(t, srv.URL)
	result := ag.spawnSubagent(context.Background(), "长任务")
	if result != "final answer" {
		t.Fatalf("子代理结果 = %q, want final answer", result)
	}
	if len(maxTokensSeen) != 3 || maxTokensSeen[0] != 8000 || maxTokensSeen[1] != 65536 {
		t.Errorf("max_tokens 升级不符: %v", maxTokensSeen)
	}
}

// 子代理工具白名单在 PreToolUse hook 之前生效：白名单外工具不触发任何 hook。
func TestSubagentWhitelistRejectedBeforeHooks(t *testing.T) {
	h := hooks.NewHookSystem()
	called := 0
	h.RegisterPreToolUse(func(*hooks.ToolCallCtx) string {
		called++
		return ""
	})
	ag := &Agent{hooks: h, subTools: tools.NewToolRegistry()}
	out := ag.runSubagentToolCall(context.Background(), "sub-1",
		fakeToolCall("write_file", `{"path":"a.txt","content":"x"}`), ag.subTools, nil, []string{"read_file"})
	if !strings.Contains(out, "not available to this subagent") {
		t.Fatalf("白名单外工具应被拒绝: %q", out)
	}
	if called != 0 {
		t.Errorf("白名单外工具不应触发 PreToolUse hook，called=%d", called)
	}
}

// 续写提示与末尾 user 消息合并且不产生连续 user。
func TestAppendContinuationPromptMergesUser(t *testing.T) {
	ag := &Agent{}
	ag.bindSession(session.NewSessionID(), nil, nil)
	ag.msgsAppend(openai.UserMessage("hello"))
	ag.appendContinuationPrompt()
	msgs := ag.msgsSnapshot()
	if len(msgs) != 1 || msgs[0].OfUser == nil {
		t.Fatalf("应合并进已有 user 消息: %+v", msgs)
	}
	if !strings.Contains(msgs[0].OfUser.Content.OfString.Value, "hello") ||
		!strings.Contains(msgs[0].OfUser.Content.OfString.Value, "cut off") {
		t.Errorf("合并后的 user 内容不符: %q", msgs[0].OfUser.Content.OfString.Value)
	}
}

// 末尾多模态 user（图片/音频）续写时也应合并进文本部分，保留媒体 parts。
func TestAppendContinuationPromptMergesMultimodalUser(t *testing.T) {
	ag := &Agent{}
	ag.bindSession(session.NewSessionID(), nil, nil)
	mm, _ := buildUserMessage("看这张图", []Attachment{
		{Name: "pic.png", ImageDataURL: "data:image/png;base64,AAAA"},
	}, true, false)
	ag.msgsAppend(mm)
	ag.appendContinuationPrompt()
	msgs := ag.msgsSnapshot()
	if len(msgs) != 1 || msgs[0].OfUser == nil {
		t.Fatalf("应合并进已有 user 消息: %+v", msgs)
	}
	parts := msgs[0].OfUser.Content.OfArrayOfContentParts
	if len(parts) != 2 || parts[1].OfImageURL == nil {
		t.Fatalf("图片部分应保留: %+v", parts)
	}
	if parts[0].OfText == nil || !strings.Contains(parts[0].OfText.Text, "看这张图") ||
		!strings.Contains(parts[0].OfText.Text, "cut off") {
		t.Errorf("多模态文本部分合并结果不符: %+v", parts[0].OfText)
	}
}

func newLiteralAgentForURL(t *testing.T, url string) *Agent {
	t.Helper()
	client := openai.NewClient(option.WithBaseURL(url), option.WithAPIKey("test"), option.WithUnsafeAllowHTTP())
	return &Agent{llm: ModelSelector{client: client, model: "m"}, hooks: hooks.NewHookSystem(), subTools: tools.NewToolRegistry()}
}
