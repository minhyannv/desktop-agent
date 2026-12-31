package tools

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"desktop-agent/backend/artifact"
	"desktop-agent/backend/plan"
	"desktop-agent/backend/workspace"
)

func TestToolRegistryBulkViews(t *testing.T) {
	dir := t.TempDir()
	reg := NewToolRegistry()
	RegisterWorkspaceTools(reg, workspace.NewRoot(dir, workspace.Options{}))

	want := []string{"bash", "edit_file", "glob", "grep", "read_file", "write_file"}
	names := reg.Names()
	if len(names) != len(want) {
		t.Fatalf("注册工具数=%d, want %d (%v)", len(names), len(want), names)
	}
	for _, name := range want {
		if reg.Get(name) == nil {
			t.Errorf("工作区工具 %q 未注册", name)
		}
	}

	defs := reg.Definitions()
	if len(defs) != len(want) {
		t.Errorf("Definitions 数=%d, want %d", len(defs), len(want))
	}
	for i, def := range defs {
		if _, err := json.Marshal(def); err != nil {
			t.Errorf("Definitions[%d] 不是可序列化 schema: %v", i, err)
		}
	}

	snap := reg.Snapshot()
	if len(snap) != len(want) {
		t.Fatalf("Snapshot 数=%d, want %d", len(snap), len(want))
	}
	for i := 1; i < len(snap); i++ {
		if snap[i-1].Name >= snap[i].Name {
			t.Errorf("Snapshot 未按名称排序: %q >= %q", snap[i-1].Name, snap[i].Name)
		}
	}
	for _, info := range snap {
		if info.Description == "" {
			t.Errorf("工具 %q 缺少描述", info.Name)
		}
		if info.Enabled {
			t.Errorf("工具 %q 的 Enabled 应由 facade 按配置填充，注册表里恒为 false", info.Name)
		}
	}

	// nil 接收者的 Clone 是构造期防御，不能 panic。
	var nilReg *ToolRegistry
	if got := nilReg.Clone(); got == nil || len(got.Names()) != 0 {
		t.Errorf("nil 注册表 Clone 应返回空注册表, got %v", got)
	}
}

// 所有工具的 Name / Description / Definition 必须是自洽的一份声明：
// schema 里的 function name 与 Name() 一致，描述与 Description() 一致。
// 同时覆盖这些单行 getter。
func TestToolDefinitionsAreSelfConsistent(t *testing.T) {
	dir := t.TempDir()
	cases := []Tool{
		NewBashTool(workspace.NewRoot("", workspace.Options{})),
		NewReadFileTool(workspace.NewRoot(dir, workspace.Options{})),
		NewWriteFileTool(workspace.NewRoot(dir, workspace.Options{})),
		NewEditFileTool(workspace.NewRoot(dir, workspace.Options{})),
		NewGlobTool(workspace.NewRoot(dir, workspace.Options{})),
		NewGrepTool(workspace.NewRoot(dir, workspace.Options{})),
		NewCompactTool(),
		NewTodoWriteToolWithStore(plan.NewStore()),
		NewMemoryWriteTool(nil),
		NewMemoryReadTool(nil),
		NewCreateScheduleTaskTool(nil),
		NewListScheduleTasksTool(nil),
		NewDeleteScheduleTaskTool(nil),
		NewLoadSkillTool(nil),
		NewListSkillsTool(nil),
		NewLoadSkillResourceTool(nil),
		NewSpawnSubagentTool(nil),
		NewWebFetchTool(),
		NewWebSearchTool(WebSearchOptions{}),
		NewGetCurrentTimeTool(),
		NewAskUserTool(nil),
		NewSendEmailTool(nil),
		NewSaveArtifactTool(artifact.NewService(""), nil, nil),
		NewLoadArtifactTool(artifact.NewService(""), nil),
		NewListArtifactsTool(artifact.NewService(""), nil),
		NewListArtifactVersionsTool(artifact.NewService(""), nil),
		NewDeleteArtifactTool(artifact.NewService(""), nil),
	}
	for _, tool := range cases {
		t.Run(tool.Name(), func(t *testing.T) {
			def := tool.Definition()
			raw, err := json.Marshal(def)
			if err != nil {
				t.Fatalf("Definition 不可序列化: %v", err)
			}
			if !strings.Contains(string(raw), `"name":"`+tool.Name()+`"`) {
				t.Errorf("schema 里的 function name 与 Name() 不一致: %s", raw)
			}
			if tool.Description() == "" || !strings.Contains(string(raw), tool.Description()) {
				t.Errorf("schema 描述与 Description() 不一致: %q / %s", tool.Description(), raw)
			}
		})
	}
}

// 工作区外访问许可是按次传入的；未获许可时路径类工具都必须
// 硬性拒绝越界（相对上跳与绝对路径），不能靠模型自觉。
func TestWorkspacePathToolsRejectEscapes(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "workspace")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(filepath.Dir(dir), "outside.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	absArgs, _ := json.Marshal(map[string]any{"path": outside})

	tools := []struct {
		name string
		tool WorkspacePathTool
		args string
	}{
		{"read_file", NewReadFileTool(workspace.NewRoot(dir, workspace.Options{})), `{"path":"../outside.txt"}`},
		{"write_file", NewWriteFileTool(workspace.NewRoot(dir, workspace.Options{})), `{"path":"../outside.txt","content":"x"}`},
		{"edit_file", NewEditFileTool(workspace.NewRoot(dir, workspace.Options{})), `{"path":"../outside.txt","old_text":"secret","new_text":"x"}`},
		{"grep", NewGrepTool(workspace.NewRoot(dir, workspace.Options{})), `{"pattern":"secret","path":"../outside.txt"}`},
		{"read_file 绝对路径", NewReadFileTool(workspace.NewRoot(dir, workspace.Options{})), string(absArgs)},
	}
	for _, c := range tools {
		t.Run(c.name, func(t *testing.T) {
			out, status := ExecuteTool(context.Background(), c.tool, c.args, false)
			if status != ToolStatusError {
				t.Errorf("越界路径未被拒绝: status=%s out=%q", status, out)
			}
			if !strings.Contains(out, "Error:") {
				t.Errorf("拒绝时应给出可读错误, got %q", out)
			}
		})
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "outside.txt")); err != nil {
		t.Fatal("越界写入测试不应改动工作区外的文件")
	}
}

// 写后读往返：CRLF 必须规范化（否则模型据此拼 edit_file 的 old_text
// 会匹配失败），limit 生效，且越界许可开关不影响工作区内的正常读写。
func TestReadWriteRoundTrip(t *testing.T) {
	dir := t.TempDir()
	write := NewWriteFileTool(workspace.NewRoot(dir, workspace.Options{}))
	read := NewReadFileTool(workspace.NewRoot(dir, workspace.Options{}))

	args := `{"path":"sub/note.txt","content":"a\r\nb\r\nc\r\n"}`
	if out, st := ExecuteTool(context.Background(), write, args, false); st != ToolStatusSuccess {
		t.Fatalf("写入失败: %s %q", st, out)
	}

	out, st := ExecuteTool(context.Background(), read, `{"path":"sub/note.txt"}`, false)
	if st != ToolStatusSuccess {
		t.Fatalf("读取失败: %s %q", st, out)
	}
	if strings.Contains(out, "\r") {
		t.Errorf("CRLF 未规范化: %q", out)
	}
	for _, line := range []string{"a", "b", "c"} {
		if !strings.Contains(out, line) {
			t.Errorf("读取结果缺少 %q: %q", line, out)
		}
	}

	limited, st := ExecuteTool(context.Background(), read, `{"path":"sub/note.txt","limit":2}`, false)
	if st != ToolStatusSuccess || !strings.Contains(limited, "1 more lines") {
		t.Errorf("limit 未生效: %s %q", st, limited)
	}
}

// boundedOutput 是 bash 的 OOM 防线：超限只保留末尾，且切点必须落在
// 完整 UTF-8 字符边界上，不能把半个字符交给模型。
func TestBoundedOutputKeepsUtf8Tail(t *testing.T) {
	b := newBoundedOutput(8)
	if _, err := b.Write([]byte("abc")); err != nil {
		t.Fatal(err)
	}
	if b.String() != "abc" || b.Truncated() {
		t.Fatalf("未超限时不应截断: %q truncated=%v", b.String(), b.Truncated())
	}

	if _, err := b.Write([]byte("中文中文中文")); err != nil {
		t.Fatal(err)
	}
	if !b.Truncated() {
		t.Error("超过上限应标记 truncated")
	}
	if b.Len() > 8 {
		t.Errorf("缓冲超出上限: %d > 8", b.Len())
	}
	if !utf8.ValidString(b.String()) {
		t.Errorf("截断产生了非法 UTF-8: %q", b.String())
	}
	if !strings.HasSuffix(b.String(), "中文") {
		t.Errorf("应保留末尾内容, got %q", b.String())
	}
}

func TestBashToolRejectsMalformedArgs(t *testing.T) {
	b := NewBashTool(workspace.NewRoot("", workspace.Options{}))
	out, st := b.Execute(`{"command":`)
	if st != ToolStatusError || !strings.Contains(out, "Error:") {
		t.Errorf("非法参数应以 error 收尾, got %s %q", st, out)
	}
}

// schema 声明的必填参数漏传必须显式报错，不能静默成功或产生半途副作用：
// 这是「声明与实现严格一致」的兜底安全网，逐工具锁住漏传场景。
func TestRequiredParamsAreEnforced(t *testing.T) {
	dir := t.TempDir()
	todoStore := plan.NewStore()
	todoStore.Set([]plan.Todo{{Content: "既有任务", Status: "pending"}})

	cases := []struct {
		name string
		tool Tool
		args string
	}{
		{"bash 漏传 command", NewBashTool(workspace.NewRoot("", workspace.Options{})), `{}`},
		{"bash 空白 command", NewBashTool(workspace.NewRoot("", workspace.Options{})), `{"command":"   "}`},
		{"glob 漏传 pattern", NewGlobTool(workspace.NewRoot(dir, workspace.Options{})), `{}`},
		{"write_file 漏传全部", NewWriteFileTool(workspace.NewRoot(dir, workspace.Options{})), `{}`},
		{"write_file 漏传 content", NewWriteFileTool(workspace.NewRoot(dir, workspace.Options{})), `{"path":"a.txt"}`},
		{"write_file 漏传 path", NewWriteFileTool(workspace.NewRoot(dir, workspace.Options{})), `{"content":"x"}`},
		{"read_file 漏传 path", NewReadFileTool(workspace.NewRoot(dir, workspace.Options{})), `{}`},
		{"read_file 负数 limit", NewReadFileTool(workspace.NewRoot(dir, workspace.Options{})), `{"path":"a.txt","limit":-1}`},
		{"delete_schedule_task 漏传 job_id", NewDeleteScheduleTaskTool(nil), `{}`},
		{"todo_write 漏传 todos", NewTodoWriteToolWithStore(todoStore), `{}`},
		{"web_search 非法 max_results", NewWebSearchTool(WebSearchOptions{}), `{"query":"go","max_results":0}`},
		{"web_search 负数 max_results", NewWebSearchTool(WebSearchOptions{}), `{"query":"go","max_results":-3}`},
		{"send_email 漏传全部", NewSendEmailTool(nil), `{}`},
		{"send_email 空白收件人", NewSendEmailTool(nil), `{"to":" ","subject":"s","body":"b"}`},
		{"save_artifact 漏传 filename", NewSaveArtifactTool(artifact.NewService(""), nil, nil), `{"content":"x"}`},
		{"save_artifact 漏传 content", NewSaveArtifactTool(artifact.NewService(""), nil, nil), `{"filename":"a.txt"}`},
		{"load_artifact 漏传 filename", NewLoadArtifactTool(artifact.NewService(""), nil), `{}`},
		{"load_artifact 负数 version", NewLoadArtifactTool(artifact.NewService(""), nil), `{"filename":"a.txt","version":-1}`},
		{"list_artifact_versions 漏传 filename", NewListArtifactVersionsTool(artifact.NewService(""), nil), `{}`},
		{"delete_artifact 漏传 filename", NewDeleteArtifactTool(artifact.NewService(""), nil), `{}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, st := c.tool.Execute(c.args)
			if st != ToolStatusError {
				t.Errorf("漏传必填参数应报错, got %s %q", st, out)
			}
			if !strings.Contains(out, "Error:") {
				t.Errorf("错误文本应含 Error: 前缀, got %q", out)
			}
		})
	}

	// todo_write 漏传 todos 不得清空既有列表。
	if got := todoStore.Snapshot(); len(got) != 1 {
		t.Errorf("漏传 todos 不应改动存储, got %v", got)
	}

	// 显式空数组仍是描述允许的整表替换（清空全部）
	out, st := NewTodoWriteToolWithStore(todoStore).Execute(`{"todos":[]}`)
	if st != ToolStatusSuccess || !strings.Contains(out, "Updated 0 tasks") {
		t.Errorf("显式空数组应整表替换, got %s %q", st, out)
	}
	if got := todoStore.Snapshot(); len(got) != 0 {
		t.Errorf("显式空数组应清空存储, got %v", got)
	}

	// 显式空串 content 是合法写入（建空文件），漏传才报错。
	out, st = NewWriteFileTool(workspace.NewRoot(dir, workspace.Options{})).Execute(`{"path":"empty.txt","content":""}`)
	if st != ToolStatusSuccess {
		t.Errorf("显式空串 content 应写入空文件, got %s %q", st, out)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "empty.txt")); err != nil || len(data) != 0 {
		t.Errorf("空文件未按声明写入: %v %d bytes", err, len(data))
	}

	// write_file 漏传 content 不得创建文件。
	if _, err := os.Stat(filepath.Join(dir, "a.txt")); !os.IsNotExist(err) {
		t.Error("漏传 content 时不应产生文件 a.txt")
	}
}

// 测试锁住 bash 的可观察行为：正常输出、空输出占位、失败退出码，
// 以及子进程不得继承主机凭据。
func TestBashToolRunAndStripsSecrets(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("环境无 bash，跳过命令执行用例")
	}
	t.Setenv("AWS_SECRET_ACCESS_KEY", "TEST_SECRET_SHOULD_NOT_LEAK")

	b := NewBashTool(workspace.NewRoot("", workspace.Options{}))
	cases := []struct {
		name    string
		command string
		status  ToolStatus
		want    string
	}{
		{"正常输出", `echo hello`, ToolStatusSuccess, "hello"},
		{"空输出占位", `printf ''`, ToolStatusSuccess, "(no output)"},
		{"失败退出码", `exit 3`, ToolStatusError, "exit status 3"},
		{"凭据不进子进程", `env`, ToolStatusSuccess, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			args, _ := json.Marshal(map[string]string{"command": c.command})
			out, st := b.Execute(string(args))
			if st != c.status {
				t.Fatalf("状态=%s, want %s (out=%q)", st, c.status, out)
			}
			if c.want != "" && !strings.Contains(out, c.want) {
				t.Errorf("输出 %q 不含 %q", out, c.want)
			}
			if strings.Contains(out, "TEST_SECRET_SHOULD_NOT_LEAK") {
				t.Error("主机凭据泄漏进了 bash 子进程输出")
			}
		})
	}
}
