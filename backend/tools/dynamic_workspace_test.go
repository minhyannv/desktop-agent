package tools

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"desktop-agent/backend/workspace"
)

// TestWorkspaceToolsFollowSwitchedRoot 锁住共享 Provider 的动态语义：
// 切换工作区后，文件类工具、glob 与 bash cwd 都自动跟随新根目录。
func TestWorkspaceToolsFollowSwitchedRoot(t *testing.T) {
	base := t.TempDir()
	dirA := filepath.Join(base, "a")
	dirB := filepath.Join(base, "b")
	dataDir := filepath.Join(base, "data")
	for _, d := range []string{dirA, dirB, dataDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dirA, "a.txt"), []byte("from-a"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirB, "b.txt"), []byte("from-b"), 0o600); err != nil {
		t.Fatal(err)
	}

	root := workspace.NewRoot(dirA, workspace.Options{
		StatePath: filepath.Join(dataDir, "workspace.json"),
		DataDir:   dataDir,
	})
	reg := NewToolRegistry()
	RegisterWorkspaceTools(reg, root)
	readTool := reg.Get("read_file")
	writeTool := reg.Get("write_file")
	editTool := reg.Get("edit_file")
	globTool := reg.Get("glob")
	bashTool := reg.Get("bash")

	if out, st := readTool.Execute(`{"path":"a.txt"}`); st != ToolStatusSuccess || out != "from-a" {
		t.Fatalf("切换前 read_file a.txt = (%s, %q)", st, out)
	}
	if err := root.Switch(dirB); err != nil {
		t.Fatalf("Switch(dirB): %v", err)
	}

	// 旧工作区文件在新根外：相对路径不再可读。
	if out, st := readTool.Execute(`{"path":"a.txt"}`); st != ToolStatusError {
		t.Errorf("切换后旧根文件应读取失败，got status=%s out=%q", st, out)
	}
	if out, st := readTool.Execute(`{"path":"b.txt"}`); st != ToolStatusSuccess || out != "from-b" {
		t.Fatalf("切换后 read_file b.txt = (%s, %q)", st, out)
	}

	if out, st := writeTool.Execute(`{"path":"new.txt","content":"hello"}`); st != ToolStatusSuccess {
		t.Fatalf("切换后 write_file = (%s, %q)", st, out)
	}
	if data, err := os.ReadFile(filepath.Join(dirB, "new.txt")); err != nil || string(data) != "hello" {
		t.Fatalf("new.txt 未写入新工作区: %q err=%v", data, err)
	}
	if _, err := os.Stat(filepath.Join(dirA, "new.txt")); !os.IsNotExist(err) {
		t.Errorf("new.txt 不应写入旧工作区，stat err=%v", err)
	}
	if out, st := editTool.Execute(`{"path":"new.txt","old_text":"hello","new_text":"world"}`); st != ToolStatusSuccess {
		t.Fatalf("切换后 edit_file = (%s, %q)", st, out)
	}
	if data, _ := os.ReadFile(filepath.Join(dirB, "new.txt")); string(data) != "world" {
		t.Errorf("edit_file 结果 = %q, want world", data)
	}

	if out, st := globTool.Execute(`{"pattern":"*.txt"}`); st != ToolStatusSuccess {
		t.Fatalf("切换后 glob = (%s, %q)", st, out)
	} else if !strings.Contains(out, "b.txt") || !strings.Contains(out, "new.txt") || strings.Contains(out, "a.txt") {
		t.Errorf("glob 结果 = %q, 应只匹配新工作区文件", out)
	}

	if _, err := exec.LookPath("bash"); err == nil {
		out, st := bashTool.Execute(`{"command":"pwd -P"}`)
		if st != ToolStatusSuccess || strings.TrimSpace(out) != root.Current() {
			t.Errorf("切换后 bash pwd = (%s, %q), want %q", st, out, root.Current())
		}
	}
}
