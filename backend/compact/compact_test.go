package compact

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
)

// 构造带 N 个 tool_calls 的 assistant 消息（并行工具调用批次）。
func batchAssistant(n int) openai.ChatCompletionMessageParamUnion {
	m := openai.ChatCompletionMessageParamUnion{OfAssistant: &openai.ChatCompletionAssistantMessageParam{}}
	for i := 0; i < n; i++ {
		m.OfAssistant.ToolCalls = append(m.OfAssistant.ToolCalls, openai.ChatCompletionMessageToolCallUnionParam{
			OfFunction: &openai.ChatCompletionMessageFunctionToolCallParam{
				ID: "call_" + string(rune('a'+i)),
				Function: openai.ChatCompletionMessageFunctionToolCallFunctionParam{
					Name:      "bash",
					Arguments: "{}",
				},
			},
		})
	}
	return m
}

// 批次完整性校验：每个带 tool_calls 的 assistant 的所有 tool_call_id
// 必须能找到紧随的 tool result，不允许孤儿 tool_use 或孤儿 tool_result。
func assertNoOrphans(t *testing.T, msgs []openai.ChatCompletionMessageParamUnion, where string) {
	t.Helper()
	for i, m := range msgs {
		if messageHasToolCalls(m) {
			need := map[string]bool{}
			for _, tc := range m.OfAssistant.ToolCalls {
				need[tc.OfFunction.ID] = true
			}
			for j := i + 1; j < len(msgs) && isToolResultMessage(msgs[j]); j++ {
				delete(need, msgs[j].OfTool.ToolCallID)
			}
			for id := range need {
				t.Errorf("%s: 孤儿 tool_use %s（assistant@%d 无对应 result）", where, id, i)
			}
		}
		if isToolResultMessage(m) {
			found := false
			for j := i - 1; j >= 0; j-- {
				if messageHasToolCalls(msgs[j]) {
					for _, tc := range msgs[j].OfAssistant.ToolCalls {
						if tc.OfFunction.ID == m.OfTool.ToolCallID {
							found = true
						}
					}
					break // 只看最近的 assistant 批次
				}
				if msgs[j].OfUser != nil {
					break
				}
			}
			if !found {
				t.Errorf("%s: 孤儿 tool_result %s（message@%d 无配对 tool_use）", where, m.OfTool.ToolCallID, i)
			}
		}
	}
}

// Snip 切点落在多 tool_calls 批次中间时，批次必须整体保留或整体移出。
func TestSnipBatchBoundary(t *testing.T) {
	// 批次 a(3 calls)+r1+r2+r3 骑在头部切点上（headEnd=3 落在 r1）。
	msgs := []openai.ChatCompletionMessageParamUnion{
		openai.UserMessage("hello"), openai.UserMessage("task"),
		batchAssistant(3), openai.ToolMessage("ok", "call_a"), openai.ToolMessage("ok", "call_b"), openai.ToolMessage("ok", "call_c"),
		openai.UserMessage("next"), openai.UserMessage("more"), openai.UserMessage("last"), openai.UserMessage("end"),
	}
	out := SnipWithArchive(msgs, 6, "", nil)
	assertNoOrphans(t, out, "snip-head")

	// 批次骑在尾部切点上（tailStart 落在 r2）。
	msgs2 := []openai.ChatCompletionMessageParamUnion{
		openai.UserMessage("m1"), openai.UserMessage("m2"), openai.UserMessage("m3"), openai.UserMessage("m4"), openai.UserMessage("m5"), openai.UserMessage("m6"),
		batchAssistant(3), openai.ToolMessage("ok", "call_a"), openai.ToolMessage("ok", "call_b"), openai.ToolMessage("ok", "call_c"),
		openai.UserMessage("tail"), openai.UserMessage("end"),
	}
	out2 := SnipWithArchive(msgs2, 6, "", nil)
	assertNoOrphans(t, out2, "snip-tail")
}

// ReactiveTailTrim 起点落在批次中间 result 上时，必须回退到批次 assistant。
func TestReactiveTailTrimBatchBoundary(t *testing.T) {
	// 13 条消息：start = 13-5 = 8，正好落在批次中间 result（r_b）上。
	msgs := []openai.ChatCompletionMessageParamUnion{
		openai.UserMessage("m1"), openai.UserMessage("m2"), openai.UserMessage("m3"),
		openai.UserMessage("m4"), openai.UserMessage("m5"), openai.UserMessage("m6"),
		batchAssistant(3),
		openai.ToolMessage("ok", "call_a"), openai.ToolMessage("ok", "call_b"), openai.ToolMessage("ok", "call_c"),
		openai.UserMessage("m7"), openai.UserMessage("m8"), openai.UserMessage("m9"),
	}
	out := ReactiveTailTrimWithArchive(msgs, "")
	assertNoOrphans(t, out, "reactiveTailTrim")
	if len(out) < 2 {
		t.Fatalf("tail = %d 条, want 说明行 + 至少 1 条消息", len(out))
	}
	// 批次回退后整个批次进 tail：assistant + 3 个 result 都在。
	if got := len(out); got != 8 { // 说明行 + assistant + 3 result + m7 + m8 + m9。
		t.Errorf("tail = %d 条, want 8（批次整体保留）", got)
	}
}

// summaryStubClient 构造摘要调用必然成功的 LLM 客户端：
// 指向返回固定摘要的本地桩服务器。
func summaryStubClient(t *testing.T) openai.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"earlier conversation summary"}}]}`)
	}))
	t.Cleanup(srv.Close)
	return openai.NewClient(option.WithBaseURL(srv.URL))
}

// ReactiveCompact 批次边界：tailStart 落在批次中间 result 时，
// 整个批次（assistant + 全部 result）必须移入 tail，不得产生孤儿；
// 批次整体已在 tail 内时保持不动。
func TestReactiveCompactBatchBoundary(t *testing.T) {
	client := summaryStubClient(t)

	// 15 条消息：tailStart = 15-5 = 10，落在批次中间 result（r_b）上。
	midBatch := []openai.ChatCompletionMessageParamUnion{
		openai.UserMessage("m1"), openai.UserMessage("m2"), openai.UserMessage("m3"),
		openai.UserMessage("m4"), openai.UserMessage("m5"), openai.UserMessage("m6"),
		openai.UserMessage("m7"), openai.UserMessage("m8"),
		batchAssistant(3),
		openai.ToolMessage("ok", "call_a"), openai.ToolMessage("ok", "call_b"), openai.ToolMessage("ok", "call_c"),
		openai.UserMessage("m12"), openai.UserMessage("m13"), openai.UserMessage("m14"),
	}
	out, trimmed := ReactiveCompact(context.Background(), nil, ClientChatCompletion(client), "stub-model", t.TempDir(), "", midBatch)
	if trimmed {
		t.Error("mid-batch: 摘要成功不应报告 trimmed")
	}
	assertNoOrphans(t, out, "reactiveCompact-mid-batch")
	// 批次整体回退进 tail：说明行 + assistant + 3 result + 3 条尾随消息。
	if len(out) != 8 {
		t.Errorf("mid-batch: len=%d, want 8（批次整体移入 tail）", len(out))
	}
	// 走的是 L4 摘要路径而非尾部裁剪退化。
	if u := out[0].OfUser; u == nil || u.Content.OfString.Valid() && !strings.Contains(u.Content.OfString.Value, "earlier conversation summary") {
		t.Errorf("mid-batch: 首条应为摘要消息，实际 %v", out[0])
	}

	// 15 条消息：tailStart = 10 恰好落在批次 assistant 上，批次整体已在 tail 内。
	wholeBatch := []openai.ChatCompletionMessageParamUnion{
		openai.UserMessage("m1"), openai.UserMessage("m2"), openai.UserMessage("m3"),
		openai.UserMessage("m4"), openai.UserMessage("m5"), openai.UserMessage("m6"),
		openai.UserMessage("m7"), openai.UserMessage("m8"), openai.UserMessage("m9"), openai.UserMessage("m10"),
		batchAssistant(3),
		openai.ToolMessage("ok", "call_a"), openai.ToolMessage("ok", "call_b"), openai.ToolMessage("ok", "call_c"),
		openai.UserMessage("m14"),
	}
	out2, trimmed2 := ReactiveCompact(context.Background(), nil, ClientChatCompletion(client), "stub-model", t.TempDir(), "", wholeBatch)
	if trimmed2 {
		t.Error("whole-batch: 摘要成功不应报告 trimmed")
	}
	assertNoOrphans(t, out2, "reactiveCompact-whole-batch")
	if len(out2) != 6 { // 说明行 + assistant + 3 result + m14。
		t.Errorf("whole-batch: len=%d, want 6（批次原样保留在 tail）", len(out2))
	}
}
