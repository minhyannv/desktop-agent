package compact

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
)

// stubClientWith 返回固定状态码与响应体的 LLM 客户端。
func stubClientWith(t *testing.T, status int, body string) openai.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	return openai.NewClient(option.WithBaseURL(srv.URL), option.WithMaxRetries(0))
}

func userText(m openai.ChatCompletionMessageParamUnion) string {
	if m.OfUser == nil || !m.OfUser.Content.OfString.Valid() {
		return ""
	}
	return m.OfUser.Content.OfString.Value
}

func TestEstimateSizeGrowsWithContent(t *testing.T) {
	small := []openai.ChatCompletionMessageParamUnion{openai.UserMessage("hi")}
	big := []openai.ChatCompletionMessageParamUnion{openai.UserMessage(strings.Repeat("x", 1000))}
	if EstimateSize(big) <= EstimateSize(small) {
		t.Errorf("估算大小未随内容增长: small=%d big=%d", EstimateSize(small), EstimateSize(big))
	}
}

func TestMicroOnlyCompactsOldLargeToolResults(t *testing.T) {
	long := strings.Repeat("x", 200)
	msgs := []openai.ChatCompletionMessageParamUnion{
		openai.UserMessage("start"),
		openai.ToolMessage(long, "c1"),
		openai.ToolMessage("short", "c2"), // 旧但短，不该被动。
		openai.ToolMessage(long, "c3"),
		openai.ToolMessage(long, "c4"), // 最近 KeepRecent 条，不该被动。
		openai.ToolMessage(long, "c5"),
		openai.ToolMessage(long, "c6"),
	}
	out := Micro(msgs)

	for _, i := range []int{1, 3} {
		if !strings.Contains(toolContent(out[i]), "compacted") {
			t.Errorf("旧的超长结果 @%d 未替换为占位符: %q", i, toolContent(out[i]))
		}
	}
	if got := toolContent(out[2]); got != "short" {
		t.Errorf("旧的短结果被误改: %q", got)
	}
	for _, i := range []int{4, 5, 6} {
		if got := toolContent(out[i]); got != long {
			t.Errorf("最近 %d 条结果 @%d 被改写", KeepRecent, i)
		}
	}
	// 契约：Micro 不修改入参，返回新切片承载压缩结果。
	if got := toolContent(msgs[1]); got != long {
		t.Errorf("Micro 不应原地改写入参: %q", got)
	}
}

func TestPersistLargeOutputThresholdAndSanitizedID(t *testing.T) {
	dir := t.TempDir()
	small := "tiny"
	if got := PersistLargeOutput(dir, "id1", small); got != small {
		t.Errorf("小输出应原样返回, got %q", got[:min(len(got), 40)])
	}
	if files, _ := os.ReadDir(dir); len(files) != 0 {
		t.Fatalf("小输出不该落盘, 目录里有 %d 个文件", len(files))
	}

	big := strings.Repeat("y", PersistThreshold+100)
	out := PersistLargeOutput(dir, "../../etc/passwd", big)
	if !strings.Contains(out, "<persisted-output>") || !strings.Contains(out, "Preview:") {
		t.Errorf("大输出未返回占位引用: %q", out[:min(len(out), 120)])
	}
	if strings.Contains(out, strings.Repeat("y", 2001)) {
		t.Error("preview 未截断到 2000 字符")
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatalf("落盘文件数=%d err=%v, want 1", len(files), err)
	}
	// toolUseID 来自 LLM，含 ../ 时必须被规整，不得写到目录外。
	if strings.Contains(files[0].Name(), "..") || strings.ContainsAny(files[0].Name(), `/\`) {
		t.Errorf("文件名未规整: %q", files[0].Name())
	}
	data, err := os.ReadFile(filepath.Join(dir, files[0].Name()))
	if err != nil || string(data) != big {
		t.Errorf("落盘内容不符: len=%d err=%v", len(data), err)
	}

	// 同一 ID 重复调用：os.Stat 命中即跳过，不重复写。
	_ = PersistLargeOutput(dir, "../../etc/passwd", big)
	files2, _ := os.ReadDir(dir)
	if len(files2) != 1 {
		t.Errorf("同 ID 重复落盘: 文件数=%d, want 1", len(files2))
	}
}

func TestToolResultBudgetOnlyTrimsTrailingBatch(t *testing.T) {
	dir := t.TempDir()
	big := strings.Repeat("z", PersistThreshold+500)

	t.Run("无末尾批次", func(t *testing.T) {
		msgs := []openai.ChatCompletionMessageParamUnion{
			openai.UserMessage("u"), openai.ToolMessage(big, "t"), openai.UserMessage("end"),
		}
		out := ToolResultBudget(dir, msgs, 1)
		if toolContent(out[1]) != big {
			t.Error("末尾不是 tool 消息时不应改动任何结果")
		}
	})

	t.Run("预算充足", func(t *testing.T) {
		msgs := []openai.ChatCompletionMessageParamUnion{
			openai.UserMessage("u"), openai.ToolMessage("ok", "t"),
		}
		out := ToolResultBudget(dir, msgs, BudgetMaxBytes)
		if toolContent(out[1]) != "ok" {
			t.Error("未超预算时不应改动结果")
		}
	})

	t.Run("只压缩末尾连续批次", func(t *testing.T) {
		msgs := []openai.ChatCompletionMessageParamUnion{
			openai.UserMessage("u1"),
			openai.ToolMessage(big, "old"), // 前面还有 user，不属于末尾批次。
			openai.UserMessage("u2"),
			openai.ToolMessage(big, "t1"),
			openai.ToolMessage(big, "t2"),
		}
		out := ToolResultBudget(dir, msgs, 1)
		if got := toolContent(out[1]); got != big {
			t.Error("非末尾批次的大结果被误改")
		}
		for _, i := range []int{3, 4} {
			if !strings.Contains(toolContent(out[i]), "<persisted-output>") {
				t.Errorf("末尾批次 @%d 未落盘替换", i)
			}
		}
	})
}

func TestWriteTranscriptProducesJSONL(t *testing.T) {
	dir := t.TempDir()
	msgs := []openai.ChatCompletionMessageParamUnion{
		openai.UserMessage("第一条"), openai.UserMessage("第二条"),
	}
	path := WriteTranscript(dir, msgs)
	if path == "" {
		t.Fatal("写入成功应返回 transcript 路径")
	}
	if filepath.Dir(path) != dir {
		t.Errorf("transcript 落在目录外: %q", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读回失败: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != len(msgs) {
		t.Fatalf("jsonl 行数=%d, want %d", len(lines), len(msgs))
	}
	for i, line := range lines {
		if !json.Valid([]byte(line)) {
			t.Errorf("第 %d 行不是合法 JSON: %q", i, line)
		}
	}
}

func TestSummarizeRejectsBadResponses(t *testing.T) {
	msgs := []openai.ChatCompletionMessageParamUnion{openai.UserMessage("hi")}
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{"HTTP 错误", 500, `{"error":{"message":"boom","type":"server_error"}}`},
		{"空 choices", 200, `{"choices":[]}`},
		{"空摘要文本", 200, `{"choices":[{"message":{"content":""}}]}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Summarize(context.Background(), ClientChatCompletion(stubClientWith(t, c.status, c.body)), "m", "", msgs)
			if err == nil {
				t.Error("异常响应必须返回错误，不能把空内容当摘要")
			}
		})
	}
	t.Run("正常摘要", func(t *testing.T) {
		text, err := Summarize(context.Background(), ClientChatCompletion(summaryStubClient(t)), "m", "", msgs)
		if err != nil || text != "earlier conversation summary" {
			t.Errorf("正常摘要=%q err=%v", text, err)
		}
	})
}

// 失败安全：摘要失败时 CompactHistory 必须原样返回历史。
// 用错误占位文本替换整段对话会静默丢掉用户上下文，是最危险的回归。
func TestCompactHistoryFailureKeepsOriginal(t *testing.T) {
	// 需要超过 compactTailKeep 条消息才存在可压缩前缀。
	msgs := make([]openai.ChatCompletionMessageParamUnion, 0, compactTailKeep+2)
	for i := 0; i < compactTailKeep+2; i++ {
		msgs = append(msgs, openai.UserMessage(fmt.Sprintf("m%d", i)))
	}
	failed := CompactHistory(context.Background(), nil, ClientChatCompletion(stubClientWith(t, 500, `{"error":{"message":"boom","type":"server_error"}}`)),
		"m", t.TempDir(), "", msgs)
	if len(failed) != len(msgs) || userText(failed[0]) != "m0" {
		t.Errorf("摘要失败未保留原历史: %+v", failed)
	}
	if &failed[0] != &msgs[0] {
		t.Error("摘要失败应返回同一个切片（当前实现），而不是重建")
	}

	ok := CompactHistory(context.Background(), nil, ClientChatCompletion(summaryStubClient(t)), "m", t.TempDir(), "", msgs)
	if len(ok) != compactTailKeep+1 || !strings.Contains(userText(ok[0]), "[Compacted]") {
		t.Fatalf("摘要成功应为「[Compacted] + 最近 %d 条原文」, got %d 条", compactTailKeep, len(ok))
	}
	if userText(ok[len(ok)-1]) != fmt.Sprintf("m%d", len(msgs)-1) {
		t.Error("最近一轮消息必须原样保留，不能被摘要吞掉")
	}

	// 消息数不超过保留窗口：没有可压缩前缀，不调用摘要模型，原样返回。
	short := msgs[:compactTailKeep]
	kept := CompactHistory(context.Background(), nil, ClientChatCompletion(stubClientWith(t, 500, `{"error":{"message":"should not call"}}`)),
		"m", t.TempDir(), "", short)
	if len(kept) != len(short) {
		t.Errorf("无可压缩前缀时应原样返回, got %d 条", len(kept))
	}
}

// CompactPrefix 必须把末尾在飞的 assistant(tool_calls) 接回摘要之后，
// 否则随后 append 的 tool result 变成孤儿，下一轮请求被 API 400 拒绝。
func TestCompactPrefixReattachesInflightToolCalls(t *testing.T) {
	msgs := make([]openai.ChatCompletionMessageParamUnion, 0, compactTailKeep+3)
	for i := 0; i < compactTailKeep+2; i++ {
		msgs = append(msgs, openai.UserMessage(fmt.Sprintf("m%d", i)))
	}
	msgs = append(msgs, batchAssistant(2))
	out := CompactPrefix(context.Background(), nil, ClientChatCompletion(summaryStubClient(t)), "m", t.TempDir(), "", msgs)
	// 摘要 1 条 + 最近 compactTailKeep 条原文 + 在飞 assistant。
	if len(out) != compactTailKeep+2 {
		t.Fatalf("压缩后长度=%d, want %d（摘要 + 最近原文 + 在飞 assistant）", len(out), compactTailKeep+2)
	}
	if !strings.Contains(userText(out[0]), "[Compacted]") {
		t.Fatalf("首条应为压缩摘要, got %q", userText(out[0]))
	}
	if !messageHasToolCalls(out[len(out)-1]) {
		t.Fatal("在飞 assistant(tool_calls) 未接回")
	}
	withResults := append(out,
		openai.ToolMessage("ok", "call_a"), openai.ToolMessage("ok", "call_b"))
	assertNoOrphans(t, withResults, "compactPrefix")
}

func TestReactiveCompactFallsBackToTailTrim(t *testing.T) {
	msgs := make([]openai.ChatCompletionMessageParamUnion, 0, 10)
	for i := 0; i < 10; i++ {
		msgs = append(msgs, openai.UserMessage(fmt.Sprintf("m%d", i)))
	}
	out, trimmed := ReactiveCompact(context.Background(), nil, ClientChatCompletion(stubClientWith(t, 500, `{"error":{"message":"boom","type":"server_error"}}`)),
		"m", t.TempDir(), "", msgs)
	if !trimmed {
		t.Error("摘要失败退化尾部裁剪时应报告 trimmed")
	}
	if len(out) != reactiveTailKeep+1 {
		t.Errorf("退化后长度=%d, want %d（说明行 + 尾部）", len(out), reactiveTailKeep+1)
	}
	if !strings.Contains(userText(out[0]), "trimmed") {
		t.Errorf("首条应为尾部裁剪说明, got %q", userText(out[0]))
	}
	assertNoOrphans(t, out, "reactiveCompact-fallback")
}

// 历史过长时摘要输入必须包含最新的消息，不能只截前 80000 字节（最旧部分）。
func TestSummarizeInputKeepsLatestMessages(t *testing.T) {
	msgs := make([]openai.ChatCompletionMessageParamUnion, 0, 400)
	for i := 0; i < 400; i++ {
		msgs = append(msgs, openai.UserMessage(fmt.Sprintf("m%d %s", i, strings.Repeat("x", 400))))
	}
	text := summarizeConversation(msgs)
	if !strings.Contains(text, "m399") {
		t.Error("摘要输入应包含最新一条消息")
	}
	if !strings.Contains(text, "最近的对话") {
		t.Error("头尾取样时应显式标注最近对话段")
	}
	if len(text) > summarizeHeadBytes+summarizeTailBytes+200 {
		t.Errorf("摘要输入未受预算约束: %d 字节", len(text))
	}
}

// PreCompact hook 的附加指示必须进入摘要模型请求。
func TestSummarizeWithInstructionsIncludesInstructions(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		body = string(data)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"summary"}}]}`)
	}))
	defer srv.Close()
	client := openai.NewClient(option.WithBaseURL(srv.URL))
	msgs := []openai.ChatCompletionMessageParamUnion{openai.UserMessage("hello")}
	if _, err := Summarize(context.Background(), ClientChatCompletion(client), "m", "keep API details", msgs); err != nil {
		t.Fatalf("Summarize 失败: %v", err)
	}
	if !strings.Contains(body, "Additional summary instructions") || !strings.Contains(body, "keep API details") {
		t.Fatalf("摘要请求未携带 PreCompact 附加指示: %s", body)
	}
}

// 有损裁剪前必须先把原文归档到 transcriptDir，并在占位提示里给出版本路径。
func TestLossyTrimArchivesOriginalTranscript(t *testing.T) {
	t.Run("MicroWithArchive", func(t *testing.T) {
		dir := t.TempDir()
		long := strings.Repeat("m", 200)
		msgs := []openai.ChatCompletionMessageParamUnion{
			openai.ToolMessage(long, "c1"),
			openai.ToolMessage(long, "c2"),
			openai.ToolMessage(long, "c3"),
			openai.ToolMessage(long, "c4"),
		}
		out := MicroWithArchive(msgs, dir)
		content := toolContent(out[0])
		if !strings.Contains(content, dir) {
			t.Fatalf("占位提示缺少归档路径: %q", content)
		}
		files, _ := os.ReadDir(dir)
		if len(files) != 1 {
			t.Fatalf("归档文件数=%d, want 1", len(files))
		}
		data, err := os.ReadFile(filepath.Join(dir, files[0].Name()))
		if err != nil || !strings.Contains(string(data), long) {
			t.Fatalf("归档内容缺少原文: err=%v len=%d", err, len(data))
		}
	})

	t.Run("SnipWithArchive", func(t *testing.T) {
		dir := t.TempDir()
		msgs := make([]openai.ChatCompletionMessageParamUnion, 0, 10)
		for i := 0; i < 10; i++ {
			msgs = append(msgs, openai.UserMessage(fmt.Sprintf("msg-%d", i)))
		}
		out := SnipWithArchive(msgs, 6, dir)
		if len(out) != 7 {
			t.Fatalf("snip 输出条数=%d, want 7", len(out))
		}
		note := userText(out[3])
		if !strings.Contains(note, dir) {
			t.Fatalf("占位提示缺少归档路径: %q", note)
		}
		files, _ := os.ReadDir(dir)
		if len(files) != 1 {
			t.Fatalf("归档文件数=%d, want 1", len(files))
		}
		data, err := os.ReadFile(filepath.Join(dir, files[0].Name()))
		if err != nil || !strings.Contains(string(data), "msg-9") {
			t.Fatalf("归档内容不完整: err=%v", err)
		}
	})

	t.Run("ReactiveTailTrimWithArchive", func(t *testing.T) {
		dir := t.TempDir()
		msgs := []openai.ChatCompletionMessageParamUnion{
			openai.UserMessage("m1"), openai.UserMessage("m2"), openai.UserMessage("m3"),
			openai.UserMessage("m4"), openai.UserMessage("m5"), openai.UserMessage("m6"),
		}
		out := ReactiveTailTrimWithArchive(msgs, dir)
		if len(out) != 6 {
			t.Fatalf("tail 输出条数=%d, want 6", len(out))
		}
		if note := userText(out[0]); !strings.Contains(note, dir) {
			t.Fatalf("占位提示缺少归档路径: %q", note)
		}
		files, _ := os.ReadDir(dir)
		if len(files) != 1 {
			t.Fatalf("归档文件数=%d, want 1", len(files))
		}
	})
}
