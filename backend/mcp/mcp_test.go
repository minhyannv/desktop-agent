package mcp

import (
	"strings"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// stderrBuf 有界缓冲：超限丢头部保尾部，尾部诊断信息完整保留。
func TestStderrBufKeepsTail(t *testing.T) {
	var b stderrBuf
	_, _ = b.Write([]byte(strings.Repeat("x", 20*1024)))
	_, _ = b.Write([]byte("FATAL: boom"))
	got := b.tail()
	if len(got) != stderrCap {
		t.Fatalf("缓冲长度=%d, want %d", len(got), stderrCap)
	}
	if !strings.HasSuffix(got, "FATAL: boom") {
		t.Error("尾部诊断信息应完整保留")
	}
}

// nil 接收者（非 stdio 传输）返回空串，调用方无需判空。
func TestStderrBufNilTail(t *testing.T) {
	var b *stderrBuf
	if got := b.tail(); got != "" {
		t.Errorf("nil 接收者应返回空串, got %q", got)
	}
}

// 外部 MCP 文本结果必须限长，不能原样灌进 LLM 上下文。
func TestExtractTextLimitsOversizedOutput(t *testing.T) {
	contents := []mcpsdk.Content{
		&mcpsdk.TextContent{Text: strings.Repeat("x", mcpTextLimit+1024)},
	}
	got := extractText(contents)
	if len(got) < mcpTextLimit {
		t.Fatalf("截断后长度=%d，不应短于上限前的内容", len(got))
	}
	if !strings.Contains(got, "MCP 输出已截断") {
		t.Error("超限应带截断提示")
	}
	if len(got) > mcpTextLimit+len("[MCP 输出已截断]")+4 {
		t.Errorf("输出长度=%d，应受上限约束", len(got))
	}
}

// 撞名时追加确定性序号后缀：-2、-3…，不撞名保持原名。
func TestUniqueToolName(t *testing.T) {
	taken := map[string]bool{"a": true}
	if got := uniqueToolName("a", taken); got != "a-2" {
		t.Errorf("撞名应加 -2 后缀, got %q", got)
	}
	if got := uniqueToolName("a", taken); got != "a-3" {
		t.Errorf("再次撞名应加 -3 后缀, got %q", got)
	}
	if got := uniqueToolName("b", taken); got != "b" {
		t.Errorf("不撞名应保持原名, got %q", got)
	}
	if !taken["a-2"] || !taken["a-3"] || !taken["b"] {
		t.Error("分配的名称应全部登记进 taken")
	}
}
