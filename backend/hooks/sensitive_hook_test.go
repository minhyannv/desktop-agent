package hooks

import (
	"os"
	"path/filepath"
	"testing"

	"desktop-agent/backend/sensitiveword"
)

// 敏感词 hook：输入命中即拦截。
// 自定义词库经临时文件注入，同时覆盖 Service 的加载路径。
func newSWService(t *testing.T, words string) *sensitiveword.Service {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sensitive-words.txt")
	if err := os.WriteFile(path, []byte(words), 0o600); err != nil {
		t.Fatal(err)
	}
	svc := sensitiveword.New(path)
	svc.SetEnabled(true)
	return svc
}

func TestSensitiveWordPromptHookBlocks(t *testing.T) {
	svc := newSWService(t, "测试拦截词alpha\n")
	h := NewHookSystem()
	h.RegisterUserPromptSubmit(NewSensitiveWordPromptHook(svc))

	if got := h.TriggerUserPromptSubmit("这句话包含测试拦截词alpha").BlockReason; got == "" {
		t.Fatal("命中应拦截")
	}
	if got := h.TriggerUserPromptSubmit("干净输入").BlockReason; got != "" {
		t.Fatalf("未命中不应拦截: %q", got)
	}
}
