package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// glob 结果必须限流：大目录返回几十万路径会撑爆内存与上下文。
func TestGlobLimitsResultCount(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < globMaxResults+10; i++ {
		name := filepath.Join(dir, fmt.Sprintf("file-%05d.txt", i))
		if err := os.WriteFile(name, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out, status := NewGlobTool(dir).Execute(`{"pattern":"*.txt"}`)
	if status != ToolStatusSuccess {
		t.Fatalf("status=%v out=%s", status, out)
	}
	if !strings.Contains(out, "结果已截断") {
		t.Fatal("超出条数上限应提示截断")
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	// 最后一行是截断提示
	if len(lines)-1 > globMaxResults {
		t.Errorf("返回条数=%d，超过上限 %d", len(lines)-1, globMaxResults)
	}
}
