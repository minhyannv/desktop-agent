package tools

import (
	"errors"
	"strings"
	"testing"
)

// fakeMemoryWriter 记录工具提交给记忆端口的参数，不触碰真实文件系统。
type fakeMemoryWriter struct {
	saveContent string
	saveCalls   int
	saveErr     error
}

func (f *fakeMemoryWriter) Save(content string) error {
	f.saveCalls++
	f.saveContent = content
	return f.saveErr
}

func TestMemoryWriteToolNameAndDescription(t *testing.T) {
	tool := NewMemoryWriteTool(&fakeMemoryWriter{})
	if tool.Name() != "memory_write" {
		t.Fatalf("工具名不符: %q", tool.Name())
	}
	for _, want := range []string{"remember", "FULL updated document", "durable facts",
		"already in your system prompt", "saved verbatim"} {
		if !strings.Contains(tool.Description(), want) {
			t.Errorf("描述缺少 %q，模型容易用错覆盖或保存语义", want)
		}
	}
	if strings.Contains(tool.Description(), "Read the current") {
		t.Error("完整记忆已在系统提示中，不应再要求写前先读")
	}
}

func TestMemoryWriteSavesWholeDocument(t *testing.T) {
	mem := &fakeMemoryWriter{}
	tool := NewMemoryWriteTool(mem)
	content := "- 偏好：缩进用空格\n- 约定：测试命令 CGO_ENABLED=0 go test ./..."
	out, st := tool.Execute(jsonToolArgs(t, map[string]any{"content": content}))
	if st != ToolStatusSuccess {
		t.Fatalf("写入应成功, status=%s out=%q", st, out)
	}
	if mem.saveCalls != 1 || mem.saveContent != content {
		t.Errorf("写入内容不符: %+v", mem)
	}
	if !strings.Contains(out, "Saved memory") {
		t.Errorf("返回值应确认写入: %q", out)
	}
}

// 空 content 表示清除整份记忆。
func TestMemoryWriteClearsOnEmptyContent(t *testing.T) {
	mem := &fakeMemoryWriter{}
	out, st := NewMemoryWriteTool(mem).Execute(jsonToolArgs(t, map[string]any{"content": "  "}))
	if st != ToolStatusSuccess || mem.saveCalls != 1 {
		t.Fatalf("空内容应调用清除, status=%s out=%q calls=%d", st, out, mem.saveCalls)
	}
	if !strings.Contains(out, "Cleared") {
		t.Errorf("返回值应确认清除: %q", out)
	}
}

// content 必填：漏传一律报错，不做隐式默认，防止模型漏参时悄悄清空记忆。
func TestMemoryWriteRejectsMissingContent(t *testing.T) {
	mem := &fakeMemoryWriter{}
	_, st := NewMemoryWriteTool(mem).Execute(jsonToolArgs(t, map[string]any{}))
	if st != ToolStatusError || mem.saveCalls != 0 {
		t.Fatal("缺 content 应报错且不产生任何写入")
	}
}

// 工具层契约：content 原样透传给 MemoryWriter，不做脱敏或改写；凭据只靠描述约束模型不要写入。
func TestMemoryWritePassesContentVerbatim(t *testing.T) {
	mem := &fakeMemoryWriter{}
	const wantContent = "- 配置 token=ghp_abcdefghijklmnop\n- 偏好：缩进用空格"
	_, st := NewMemoryWriteTool(mem).Execute(jsonToolArgs(t, map[string]any{"content": wantContent}))
	if st != ToolStatusSuccess {
		t.Fatalf("写入应成功, status=%s", st)
	}
	if mem.saveContent != wantContent {
		t.Errorf("saveContent = %q, 应原样透传（不做任何脱敏）", mem.saveContent)
	}
}

func TestMemoryWritePropagatesErrors(t *testing.T) {
	mem := &fakeMemoryWriter{saveErr: errors.New("disk full")}
	_, st := NewMemoryWriteTool(mem).Execute(jsonToolArgs(t, map[string]any{"content": "x"}))
	if st != ToolStatusError {
		t.Fatal("写入失败应回传 error 供模型重试")
	}
	if _, st := NewMemoryWriteTool(nil).Execute(`{"content":"x"}`); st != ToolStatusError {
		t.Fatal("记忆系统不可用时不应 panic，应返回 error")
	}
}

func TestMemoryWriteRejectsMalformedJSON(t *testing.T) {
	mem := &fakeMemoryWriter{}
	_, st := NewMemoryWriteTool(mem).Execute(`{not json`)
	if st != ToolStatusError || mem.saveCalls != 0 {
		t.Fatal("非法 JSON 应返回 error 且不写入")
	}
}
