package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
)

// promptCapture 跨 HTTP handler goroutine 保存辅助 LLM 收到的完整 prompt。
type promptCapture struct {
	mu   sync.Mutex
	text string
}

func (p *promptCapture) set(s string) {
	p.mu.Lock()
	p.text = s
	p.mu.Unlock()
}

func (p *promptCapture) load() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.text
}

// capturePromptServer 捕获 ExtractMemories 的请求体并返回空数组：
// 断言「送给辅助 LLM 的对话内容」而不是内部变量，避免测试绑死实现细节。
func capturePromptServer(t *testing.T, cap *promptCapture) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("解析提取请求体失败: %v", err)
		} else if len(body.Messages) > 0 {
			cap.set(body.Messages[0].Content)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"c1","object":"chat.completion","created":1,"model":"m",`+
			`"choices":[{"index":0,"finish_reason":"stop",`+
			`"message":{"role":"assistant","content":"[]"}}],"usage":{}}`)
	}))
}

func newExtractionTestSystem(t *testing.T, baseURL string) *MemorySystem {
	t.Helper()
	dir := t.TempDir()
	client := openai.NewClient(
		option.WithBaseURL(baseURL),
		option.WithAPIKey("test"),
		option.WithUnsafeAllowHTTP(),
	)
	memDir := filepath.Join(dir, ".memory")
	return NewMemorySystem(memDir, filepath.Join(memDir, "MEMORY.md"), client, "m")
}

// TestExtractMemoriesWindowCountsRawMessages 锁住 C6 修复前的现状：
// 提取窗口按「原始消息条数」取最后 10 条，工具密集的回合里 tool 消息
// 会挤占窗口，较早的用户偏好因此滑出提取 prompt。
// 修 C6 时断言翻转为「prompt 必须含 ALPHA」。
func TestExtractMemoriesWindowCountsRawMessages(t *testing.T) {
	var cap promptCapture
	srv := capturePromptServer(t, &cap)
	defer srv.Close()
	ms := newExtractionTestSystem(t, srv.URL)

	msgs := []openai.ChatCompletionMessageParamUnion{
		openai.UserMessage("请记住偏好标记 ALPHA：我一律用 tabs 缩进"),
		openai.AssistantMessage("好的，已记下"),
	}
	for i := 0; i < 12; i++ {
		msgs = append(msgs, openai.ToolMessage(
			fmt.Sprintf("工具输出 %02d TOOLONLY", i), fmt.Sprintf("call_%02d", i)))
	}
	msgs = append(msgs,
		openai.UserMessage("继续"),
		openai.AssistantMessage("完成"),
	)

	ms.ExtractMemories(context.Background(), msgs)

	prompt := cap.load()
	if prompt == "" {
		t.Fatal("辅助 LLM 端点未收到提取请求，断言会是假阳性")
	}
	if strings.Contains(prompt, "ALPHA") {
		t.Error("C6 现状：窗口按原始消息条数计，ALPHA 被 12 条 tool 消息挤出，prompt 不应含 ALPHA")
	}
	if strings.Contains(prompt, "TOOLONLY") {
		t.Error("工具输出不应进入提取 prompt（大输出/敏感信息会挤兑预算）")
	}
}

// TestExtractMemoriesBudgetKeepsHead 锁住 C6 配套现状：
// utf8Truncate 保留对话前 4000 字节，超预算时丢掉的是**最近**的对话。
// 修 C6 时断言翻转为「prompt 必须保留 OMEGA」。
func TestExtractMemoriesBudgetKeepsHead(t *testing.T) {
	var cap promptCapture
	srv := capturePromptServer(t, &cap)
	defer srv.Close()
	ms := newExtractionTestSystem(t, srv.URL)

	var msgs []openai.ChatCompletionMessageParamUnion
	for i := 0; i < 12; i++ {
		text := strings.Repeat("x", 480) + fmt.Sprintf(" LINE%02d ", i)
		if i == 11 {
			text += "OMEGA"
		}
		msgs = append(msgs, openai.UserMessage(text))
	}

	ms.ExtractMemories(context.Background(), msgs)

	prompt := cap.load()
	if prompt == "" {
		t.Fatal("辅助 LLM 端点未收到提取请求，断言会是假阳性")
	}
	if strings.Contains(prompt, "OMEGA") {
		t.Error("C6 现状：预算截断保留头部，最近的 OMEGA 应被丢掉")
	}
}
