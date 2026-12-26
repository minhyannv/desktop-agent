package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openai/openai-go/v3"

	"desktop-agent/backend/changes"
	"desktop-agent/backend/workspace"
)

type stubTool struct{ name string }

func (s stubTool) Name() string        { return s.name }
func (s stubTool) Description() string { return s.name }
func (s stubTool) Definition() openai.ChatCompletionToolUnionParam {
	return openai.ChatCompletionToolUnionParam{}
}
func (s stubTool) Execute(string) (string, ToolStatus) { return s.name, ToolStatusSuccess }

func TestToolRegistryCloneIsolatesRegistration(t *testing.T) {
	base := NewToolRegistry()
	base.Register(stubTool{name: "shared"})

	clone := base.Clone()
	clone.Register(stubTool{name: "shared"})
	clone.Register(stubTool{name: "local"})

	if base.Get("local") != nil {
		t.Error("向克隆注册表注册工具不应影响原注册表")
	}
	if clone.Get("shared") == nil || clone.Get("local") == nil {
		t.Error("克隆注册表应保留原工具并可追加本地工具")
	}
}

// 工作区外访问许可是按次传递的：ExecuteTool 把它带给路径类工具，
// 未获许可时工具自身仍硬性拒绝越界路径；普通工具不受影响。
func TestExecuteToolPassesOutsideApproval(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(filepath.Dir(root), "outside-approval.txt")
	args, _ := json.Marshal(map[string]any{"path": outside, "content": "hello"})

	// 未获许可：工具自己的 SafePath 拒绝越界。
	if out, _ := ExecuteTool(context.Background(), NewWriteFileTool(workspace.NewRoot(root, workspace.Options{})), string(args), false); !strings.Contains(out, "escapes workspace") {
		t.Fatalf("未获许可应拒绝越界路径，got %q", out)
	}
	if _, err := os.Stat(outside); !os.IsNotExist(err) {
		t.Fatalf("未获许可不应产生文件，stat err=%v", err)
	}

	// 获许可：写入工作区外。
	if _, st := ExecuteTool(context.Background(), NewWriteFileTool(workspace.NewRoot(root, workspace.Options{})), string(args), true); st == ToolStatusError {
		t.Fatal("获许可后应能写入工作区外")
	}
	if b, err := os.ReadFile(outside); err != nil || string(b) != "hello" {
		t.Fatalf("工作区外文件内容不符: %q err=%v", b, err)
	}

	// 普通工具：许可参数不改变行为。
	if out, _ := ExecuteTool(context.Background(), stubTool{name: "plain"}, "{}", true); out != "plain" {
		t.Errorf("普通工具应照常执行，got %q", out)
	}
}

// jsonToolArgs 把参数 map 序列化为工具 Execute 接收的 JSON 字符串。
func jsonToolArgs(t *testing.T, m map[string]any) string {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// 覆盖写入超大旧文件时不整读做备份记录；小文件仍正常记录可回滚。
func TestWriteFileSkipsBackupForOversizedExistingFile(t *testing.T) {
	dir := t.TempDir()
	root := workspace.NewRoot(dir, workspace.Options{})
	big := filepath.Join(dir, "big.txt")
	if err := os.WriteFile(big, bytes.Repeat([]byte("x"), maxTrackedBeforeBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	tr := changes.NewTracker(filepath.Join(t.TempDir(), "changes"))
	wt := NewWriteFileTool(root)
	wt.SetTracker(tr)
	if out, st := wt.Execute(`{"path":"big.txt","content":"small"}`); st != ToolStatusSuccess {
		t.Fatalf("写入大文件失败: (%s, %q)", st, out)
	}
	if records := tr.List(); len(records) != 0 {
		t.Fatalf("超大旧文件不应记录变更备份: %+v", records)
	}

	if out, st := wt.Execute(`{"path":"small.txt","content":"one"}`); st != ToolStatusSuccess {
		t.Fatalf("新建小文件失败: (%s, %q)", st, out)
	}
	if out, st := wt.Execute(`{"path":"small.txt","content":"two"}`); st != ToolStatusSuccess {
		t.Fatalf("覆盖小文件失败: (%s, %q)", st, out)
	}
	records := tr.List()
	if len(records) != 2 || !records[0].BeforeExists || records[0].Path != "small.txt" {
		t.Fatalf("小文件覆盖应记录备份: %+v", records)
	}
}

// 写入/编辑工具每次执行时读取当前会话 ID，变更记录归属执行时所在会话。
func TestFileToolsRecordChangesUnderCurrentSession(t *testing.T) {
	dir := t.TempDir()
	root := workspace.NewRoot(dir, workspace.Options{})
	tr := changes.NewTracker(filepath.Join(t.TempDir(), "changes"))
	session := "s1"

	wt := NewWriteFileTool(root)
	wt.SetTracker(tr)
	wt.SetSessionProvider(func() string { return session })
	if out, st := wt.Execute(`{"path":"a.txt","content":"one"}`); st != ToolStatusSuccess {
		t.Fatalf("写入 a.txt 失败: (%s, %q)", st, out)
	}
	session = "s2"
	if out, st := wt.Execute(`{"path":"b.txt","content":"one\n"}`); st != ToolStatusSuccess {
		t.Fatalf("写入 b.txt 失败: (%s, %q)", st, out)
	}

	et := NewEditFileTool(root)
	et.SetTracker(tr)
	et.SetSessionProvider(func() string { return session })
	if out, st := et.Execute(`{"path":"b.txt","old_text":"one","new_text":"two"}`); st != ToolStatusSuccess {
		t.Fatalf("编辑 b.txt 失败: (%s, %q)", st, out)
	}

	s1 := tr.ListForSession("s1")
	if len(s1) != 1 || s1[0].Path != "a.txt" || s1[0].Op != "write" {
		t.Fatalf("s1 记录不对: %+v", s1)
	}
	s2 := tr.ListForSession("s2")
	if len(s2) != 2 || s2[0].Path != "b.txt" || s2[0].Op != "edit" || s2[1].Op != "write" {
		t.Fatalf("s2 记录不对: %+v", s2)
	}
	if all := tr.List(); len(all) != 3 {
		t.Fatalf("全量记录数 = %d, want 3", len(all))
	}
}
