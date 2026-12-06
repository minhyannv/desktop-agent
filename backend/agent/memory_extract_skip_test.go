package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"desktop-agent/backend/session"
	"desktop-agent/backend/tools"
)

// toolCallCompletionJSON 构造一轮只含单个 function tool_call 的响应体。
func toolCallCompletionJSON(callID, name, args string) string {
	return fmt.Sprintf(`{"id":"c1","object":"chat.completion","created":1,"model":"m",`+
		`"choices":[{"index":0,"finish_reason":"tool_calls",`+
		`"message":{"role":"assistant","content":"",`+
		`"tool_calls":[{"id":%q,"type":"function","function":{"name":%q,"arguments":%q}}]}}],`+
		`"usage":{}}`, callID, name, args)
}

// stubMemoryWriter 不落盘：本组测试只关心回合末是否触发后台提取。
// 记忆目录保持为空，LoadMemories 不会发请求，计数只来自 ExtractMemories。
type stubMemoryWriter struct{ err error }

func (s stubMemoryWriter) SaveMemory(filename, name, description, body string) (string, error) {
	return "stub.md", s.err
}
func (s stubMemoryWriter) DeleteMemory(filename string) error { return s.err }

// newMemoryCounter 返回只计数、始终回空数组的记忆辅助端点。
func newMemoryCounter() (*httptest.Server, *atomic.Int32) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatCompletionJSON("[]"))
	}))
	return srv, &hits
}

// toolThenFinalServer 第 1 次请求返回单个 tool_call，其余返回最终答案。
func toolThenFinalServer(toolName, args string) *httptest.Server {
	var calls atomic.Int32
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if calls.Add(1) == 1 {
			fmt.Fprint(w, toolCallCompletionJSON("call_1", toolName, args))
			return
		}
		fmt.Fprint(w, chatCompletionJSON("完成"))
	}))
}

func finalAnswerServer() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatCompletionJSON("完成"))
	}))
}

const memoryWriteUpsertArgs = `{"action":"upsert","name":"indent","description":"缩进偏好","body":"用 tabs"}`

// 显式写入成功的回合，后台 ExtractMemories 不得再基于压缩前旧快照重抽
// 同一件事：否则会同名覆盖精确内容、异名产生重复、或复活刚删除的记忆。
func TestMemoryWriteSkipsBackgroundExtraction(t *testing.T) {
	memSrv, memHits := newMemoryCounter()
	defer memSrv.Close()
	mainSrv := toolThenFinalServer("memory_write", memoryWriteUpsertArgs)
	defer mainSrv.Close()

	ag := buildRunTestAgent(t, mainSrv.URL, memSrv.URL)
	ag.tools.Register(tools.NewMemoryWriteTool(stubMemoryWriter{}))
	ag.bindSession(session.NewSessionID(), nil, nil)

	ag.Run(context.Background(), "记住：我用 tabs")
	if got := memHits.Load(); got != 0 {
		t.Fatalf("显式写入回合的记忆端点调用数=%d, want 0：后台提取不得覆盖刚落盘的记忆", got)
	}
	// 证明回合末收尾确实执行过（而非 Run 提前返回造成假绿）：
	// 倒计时由 1 重置为 3，说明 maybeExtractMemories 走完了门控分支。
	if got := ag.memExtractTurns; got != memExtractIntervalTurns {
		t.Fatalf("门控倒计时=%d, want %d：回合末收尾未执行，跳过断言是假阳性",
			got, memExtractIntervalTurns)
	}

	// 门控倒计时必须照常消耗：跳过不等于留给下一回合立刻重试，
	// 否则下一回合就会拿仍含旧文本的对话历史把记忆重新抽一遍。
	ag.Run(context.Background(), "继续")
	if got := memHits.Load(); got != 0 {
		t.Errorf("后续回合记忆端点调用数=%d, want 0：跳过提取时门控仍应消耗", got)
	}
	if got := ag.memExtractTurns; got != memExtractIntervalTurns-1 {
		t.Errorf("第二回合倒计时=%d, want %d：门控应逐回合递减",
			got, memExtractIntervalTurns-1)
	}
}

// 对照组：没有显式写入的普通回合，后台提取必须照常运行。
// 防止跳过逻辑把整条流水线关掉而测试仍全绿。
func TestBackgroundExtractionRunsWithoutMemoryWrite(t *testing.T) {
	memSrv, memHits := newMemoryCounter()
	defer memSrv.Close()
	mainSrv := finalAnswerServer()
	defer mainSrv.Close()

	ag := buildRunTestAgent(t, mainSrv.URL, memSrv.URL)
	ag.bindSession(session.NewSessionID(), nil, nil)

	ag.Run(context.Background(), "普通提问")
	if memHits.Load() == 0 {
		t.Fatal("无显式写入的回合应照常触发后台提取：对照组失效，说明门控被整体关掉了")
	}
}

// 工具失败或被权限钩子拒绝时，显式写入没有落地，后台流水线应保留兜底。
func TestFailedMemoryWriteKeepsBackgroundFallback(t *testing.T) {
	memSrv, memHits := newMemoryCounter()
	defer memSrv.Close()
	mainSrv := toolThenFinalServer("memory_write", memoryWriteUpsertArgs)
	defer mainSrv.Close()

	ag := buildRunTestAgent(t, mainSrv.URL, memSrv.URL)
	ag.tools.Register(tools.NewMemoryWriteTool(stubMemoryWriter{err: errors.New("disk full")}))
	ag.bindSession(session.NewSessionID(), nil, nil)

	ag.Run(context.Background(), "记住：我用 tabs")
	if memHits.Load() == 0 {
		t.Fatal("memory_write 失败时应保留后台提取兜底")
	}
}
