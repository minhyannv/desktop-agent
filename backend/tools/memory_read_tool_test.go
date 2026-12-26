package tools

import (
	"strings"
	"testing"
)

// fakeMemoryReader 是记忆读取端口的假实现，不触碰真实存储。
type fakeMemoryReader struct {
	content string
}

func (f *fakeMemoryReader) Read() string { return f.content }

// 描述应与实际注入行为一致：记忆通常已在系统提示中，不要求写前先读。
func TestMemoryReadToolDescription(t *testing.T) {
	desc := NewMemoryReadTool(nil).Description()
	for _, want := range []string{"already injected into your system prompt", "re-check the saved content"} {
		if !strings.Contains(desc, want) {
			t.Errorf("描述缺少 %q", want)
		}
	}
	for _, banned := range []string{"before writing", "unabridged"} {
		if strings.Contains(desc, banned) {
			t.Errorf("描述不应再声称 %q（完整记忆已注入系统提示）", banned)
		}
	}
}

// 读取契约：返回整份记忆文本；记忆系统不可用时报错。
func TestMemoryReadTool(t *testing.T) {
	mem := &fakeMemoryReader{content: "- 偏好：简洁\n- 约定：用空格缩进"}
	out, st := NewMemoryReadTool(mem).Execute(`{}`)
	if st != ToolStatusSuccess || out != mem.content {
		t.Errorf("out=%q st=%v, want %q ToolStatusSuccess", out, st, mem.content)
	}
	// 空记忆返回空串而非报错。
	if out, st := NewMemoryReadTool(&fakeMemoryReader{}).Execute(`{}`); st != ToolStatusSuccess || out != "" {
		t.Errorf("空记忆 out=%q st=%v", out, st)
	}
	// 记忆系统不可用。
	if _, st := NewMemoryReadTool(nil).Execute(`{}`); st != ToolStatusError {
		t.Errorf("记忆系统不可用 st=%v, want ToolStatusError", st)
	}
	// 非法 JSON 也应容错（工具无参，不依赖参数解析）。
	if _, st := NewMemoryReadTool(mem).Execute(`{not json`); st != ToolStatusError {
		t.Errorf("非法 JSON 状态 = %v, want ToolStatusError", st)
	}
}
