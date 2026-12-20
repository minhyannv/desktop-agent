package tools

import (
	"context"
	"os/exec"
	"strings"
	"testing"

	"desktop-agent/backend/workspace"
)

// 命令有输出但退出码非 0（典型：编译失败）不能再被当成成功，
// 退出码也必须回传给模型，否则它会基于错误结果继续往下执行。
func TestBashToolReportsExitCodeWithOutput(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("环境无 bash")
	}
	b := NewBashTool(workspace.NewRoot("", workspace.Options{}))
	out, status := b.run(context.Background(), `echo "compile failed"; exit 3`)
	if status != ToolStatusError {
		t.Fatalf("非零退出码应报 error，got %q (out=%q)", status, out)
	}
	if !strings.Contains(out, "compile failed") || !strings.Contains(out, "exit code 3") {
		t.Errorf("输出应保留错误内容并带退出码: %q", out)
	}
	out, status = b.run(context.Background(), `echo ok`)
	if status != ToolStatusSuccess || !strings.Contains(out, "ok") {
		t.Errorf("成功命令不应被误判: status=%q out=%q", status, out)
	}
}
