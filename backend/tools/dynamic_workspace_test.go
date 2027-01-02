package tools

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"desktop-agent/backend/workspace"
)

func mkdirAll(dir string) error { return os.MkdirAll(dir, 0o700) }

// TestPerSessionWorkspaceToolsAreIsolated 锁住多工作区并行的基础：
// 每个会话的工具注册表绑定自己的 workspace.Provider，文件工具、glob 与 bash cwd
// 只作用于各自工作区，互不影响。
func TestPerSessionWorkspaceToolsAreIsolated(t *testing.T) {
	base := t.TempDir()
	dirA := filepath.Join(base, "a")
	dirB := filepath.Join(base, "b")
	for _, d := range []string{dirA, dirB} {
		if err := mkdirAll(d); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dirA, "a.txt"), []byte("from-a"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirB, "b.txt"), []byte("from-b"), 0o600); err != nil {
		t.Fatal(err)
	}

	regA := NewToolRegistry()
	RegisterWorkspaceTools(regA, workspace.Static(dirA))
	regB := NewToolRegistry()
	RegisterWorkspaceTools(regB, workspace.Static(dirB))

	readA := regA.Get("read_file")
	readB := regB.Get("read_file")
	writeA := regA.Get("write_file")
	globA := regA.Get("glob")
	bashA := regA.Get("bash")

	if out, st := readA.Execute(`{"path":"a.txt"}`); st != ToolStatusSuccess || out != "from-a" {
		t.Fatalf("A read_file a.txt = (%s, %q)", st, out)
	}
	if out, st := readB.Execute(`{"path":"b.txt"}`); st != ToolStatusSuccess || out != "from-b" {
		t.Fatalf("B read_file b.txt = (%s, %q)", st, out)
	}
	if _, st := readA.Execute(`{"path":"b.txt"}`); st != ToolStatusError {
		t.Errorf("A 不应读到 B 的工作区文件")
	}

	if out, st := writeA.Execute(`{"path":"new.txt","content":"hello"}`); st != ToolStatusSuccess {
		t.Fatalf("A write_file = (%s, %q)", st, out)
	}
	if data, err := os.ReadFile(filepath.Join(dirA, "new.txt")); err != nil || string(data) != "hello" {
		t.Fatalf("new.txt 未写入 A 工作区: %q err=%v", data, err)
	}
	if _, err := os.Stat(filepath.Join(dirB, "new.txt")); !os.IsNotExist(err) {
		t.Errorf("new.txt 不应写入 B 工作区，stat err=%v", err)
	}

	if out, st := globA.Execute(`{"pattern":"*.txt"}`); st != ToolStatusSuccess {
		t.Fatalf("A glob = (%s, %q)", st, out)
	} else if !strings.Contains(out, "a.txt") || !strings.Contains(out, "new.txt") || strings.Contains(out, "b.txt") {
		t.Errorf("A glob 结果 = %q, 应只匹配 A 工作区文件", out)
	}

	if _, err := resolveBash(); err == nil {
		cmd := `{"command":"pwd -P"}`
		if runtime.GOOS == "windows" {
			cmd = `{"command":"pwd -W"}`
		}
		out, st := bashA.Execute(cmd)
		if st != ToolStatusSuccess || !sameShellDir(strings.TrimSpace(out), dirA) {
			t.Errorf("A bash pwd = (%s, %q), want %q", st, out, dirA)
		}
	}
}

// sameShellDir 比较 shell 打印的目录与 Go 侧工作区路径：Git Bash（MSYS）
// 会把 Windows 盘符路径显示成 /c/... 形式，统一转回盘符再按不区分大小写比较。
func sameShellDir(shellDir, want string) bool {
	if runtime.GOOS == "windows" && len(shellDir) >= 3 && shellDir[0] == '/' && shellDir[2] == '/' {
		shellDir = strings.ToUpper(shellDir[1:2]) + ":\\" + strings.ReplaceAll(shellDir[3:], "/", "\\")
	}
	return strings.EqualFold(filepath.Clean(shellDir), filepath.Clean(want))
}
