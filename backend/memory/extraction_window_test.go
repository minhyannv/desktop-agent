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
	"unicode/utf8"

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

// TestExtractMemoriesWindowSkipsToolMessages 覆盖 C6 修复后的期望：
// 窗口按「有文本的对话行」计数，工具密集的回合里 tool 消息不占配额，
// 较早的用户偏好不会被挤出提取 prompt；工具输出本身仍不进 prompt。
func TestExtractMemoriesWindowSkipsToolMessages(t *testing.T) {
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
	if !strings.Contains(prompt, "ALPHA") {
		t.Error("C6：tool 消息不应占用窗口配额，用户偏好 ALPHA 必须进入提取 prompt")
	}
	if strings.Contains(prompt, "TOOLONLY") {
		t.Error("工具输出不应进入提取 prompt（大输出/敏感信息会挤兑预算）")
	}
}

// TestExtractMemoriesBudgetKeepsRecentDialogue 覆盖 C6 修复后的期望：
// 预算不足时保留尾部（最近的对话），最早的内容可以被丢掉。
func TestExtractMemoriesBudgetKeepsRecentDialogue(t *testing.T) {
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
	if !strings.Contains(prompt, "OMEGA") {
		t.Error("C6：预算截断应保留最近对话，尾部 OMEGA 不得丢失")
	}
}

// TestDialogueLinesSkipsToolMessages 直接锁住辅助函数的口径：
// tool 消息既不产生对话行，也不占用提取窗口配额。
func TestDialogueLinesSkipsToolMessages(t *testing.T) {
	msgs := []openai.ChatCompletionMessageParamUnion{
		openai.UserMessage("第一条偏好"),
		openai.ToolMessage("工具输出 TOOLONLY", "call_1"),
		openai.AssistantMessage("收到"),
	}
	lines := dialogueLines(msgs)
	if len(lines) != 2 {
		t.Fatalf("对话行数 = %d, want 2（tool 不计入）: %v", len(lines), lines)
	}
	if lines[0] != "user: 第一条偏好" || lines[1] != "assistant: 收到" {
		t.Errorf("对话行 = %v", lines)
	}
}

// TestUtf8Tail 校验尾部截断的 UTF-8 边界与短串原样返回。
func TestUtf8Tail(t *testing.T) {
	s := strings.Repeat("界", 100) // 每个字符 3 字节
	got := utf8Tail(s, 10)
	if !utf8.ValidString(got) {
		t.Fatalf("截断结果不是合法 UTF-8: %q", got)
	}
	if want := strings.Repeat("界", 3); got != want {
		t.Errorf("utf8Tail = %q, want %q", got, want)
	}
	if got := utf8Tail("短串", 100); got != "短串" {
		t.Errorf("短串应原样返回, got %q", got)
	}
}
