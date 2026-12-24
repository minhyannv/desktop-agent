package tools

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"desktop-agent/backend/workspace"
)

func setupGrepWorkspace(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	mk := func(rel, content string) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk("main.go", "package main\n// TODO: fix me\nfunc main() {}\n")
	mk("sub/util.go", "package sub\nfunc helper() { /* TODO helper */ }\n")
	mk("sub/notes.txt", "todo lowercase\nanother line\n")
	mk(".git/config", "[core]\n\ttodo = hidden\n")
	mk("node_modules/pkg/index.js", "const todo = 1;\n")
	return dir
}

func TestGrepSearchesContentWithLineNumbers(t *testing.T) {
	dir := setupGrepWorkspace(t)
	g := NewGrepTool(workspace.NewRoot(dir, workspace.Options{}))

	out, st := g.Execute(`{"pattern":"TODO"}`)
	if st != ToolStatusSuccess {
		t.Fatalf("搜索失败: %s %q", st, out)
	}
	if !strings.Contains(out, "main.go:2:// TODO: fix me") || !strings.Contains(out, "sub/util.go:2:func helper() { /* TODO helper */ }") {
		t.Fatalf("缺少匹配行或行号格式不符:\n%s", out)
	}
	if strings.Contains(out, "notes.txt") {
		t.Errorf("大小写敏感默认不应匹配小写 todo:\n%s", out)
	}
	if strings.Contains(out, ".git/") {
		t.Errorf("不应搜索 .git 目录:\n%s", out)
	}

	// case_insensitive + include 过滤
	out, st = g.Execute(`{"pattern":"todo","case_insensitive":true,"include":"*.txt"}`)
	if st != ToolStatusSuccess || out != "sub/notes.txt:1:todo lowercase" {
		t.Fatalf("include *.txt 过滤不符: %s %q", st, out)
	}

	// include 含斜杠时匹配相对路径 glob
	out, st = g.Execute(`{"pattern":"TODO","include":"sub/*.go"}`)
	if st != ToolStatusSuccess || !strings.Contains(out, "sub/util.go:2:") || strings.Contains(out, "main.go:") {
		t.Errorf("include 路径 glob 不符: %s %q", st, out)
	}

	// path 指定单个文件直接搜索该文件
	out, st = g.Execute(`{"pattern":"main","path":"main.go"}`)
	if st != ToolStatusSuccess || !strings.HasPrefix(out, "main.go:1:package main") {
		t.Errorf("指定单文件搜索不符: %s %q", st, out)
	}

	if out, st := g.Execute(`{"pattern":"nonexistentxyz"}`); st != ToolStatusSuccess || out != "(no matches)" {
		t.Errorf("无命中应返回 (no matches): %s %q", st, out)
	}
}

func TestGrepSkipsBinaryAndSymlinkEscapes(t *testing.T) {
	dir := setupGrepWorkspace(t)
	// 二进制文件（含 NUL）
	if err := os.WriteFile(filepath.Join(dir, "bin.dat"), []byte("needle\x00more"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 外部目录经目录链接与工作区内文件链接两种逃逸尝试
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("needle outside secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(dir, "linkfile.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "linkdir")); err != nil {
		t.Fatal(err)
	}

	g := NewGrepTool(workspace.NewRoot(dir, workspace.Options{}))
	out, st := g.Execute(`{"pattern":"needle"}`)
	if st != ToolStatusSuccess {
		t.Fatalf("搜索失败: %s %q", st, out)
	}
	if out != "(no matches)" {
		t.Fatalf("二进制与符号链接指向的外部内容均不应命中: %q", out)
	}
}

func TestGrepOutsidePermissionAndValidation(t *testing.T) {
	dir := t.TempDir()
	outsideFile := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outsideFile, []byte("secret needle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	g := NewGrepTool(workspace.NewRoot(dir, workspace.Options{}))

	if out, st := g.Execute(`{"pattern":"needle","path":"../` + filepath.Base(outsideFile) + `"}`); st != ToolStatusError {
		t.Errorf("未授权越界应报错: %s %q", st, out)
	}
	// 通过 ExecuteWithOutside 授予越界许可后可搜索明确批准的目录
	outsideDirRaw, _ := json.Marshal(filepath.Dir(outsideFile))
	out, st := g.ExecuteWithOutside(`{"pattern":"needle","path":`+string(outsideDirRaw)+`}`, true)
	if st != ToolStatusSuccess || !strings.Contains(out, "outside.txt:1:secret needle") {
		t.Errorf("授权越界后应能搜索: %s %q", st, out)
	}

	for _, bad := range []string{
		`{"pattern":""}`,
		`{"pattern":"   "}`,
		`{"pattern":"["}`,
		`{"pattern":"x","max_results":-1}`,
		`{"pattern":"x","max_results":501}`,
		`{"pattern":"x","include":"["}`,
		`not json`,
	} {
		if out, st := g.Execute(bad); st != ToolStatusError || !strings.HasPrefix(out, "Error:") {
			t.Errorf("非法参数 %s 应报错: %s %q", bad, st, out)
		}
	}
}

func TestGrepBoundsResultsAndLongLines(t *testing.T) {
	dir := t.TempDir()
	var sb strings.Builder
	for i := 0; i < 50; i++ {
		sb.WriteString("match line\n")
	}
	sb.WriteString(strings.Repeat("x", 5000) + "MATCHEND" + strings.Repeat("y", 5000) + "\n")
	if err := os.WriteFile(filepath.Join(dir, "big.txt"), []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	g := NewGrepTool(workspace.NewRoot(dir, workspace.Options{}))

	out, st := g.Execute(`{"pattern":"^match line$","max_results":10}`)
	if st != ToolStatusSuccess || len(strings.Split(out, "\n")) > 12 || !strings.Contains(out, "已截断") {
		t.Errorf("max_results 截断提示缺失:\n%s", out)
	}

	out, st = g.Execute(`{"pattern":"MATCHEND"}`)
	if st != ToolStatusSuccess {
		t.Fatalf("长行搜索失败: %s", st)
	}
	line := strings.Split(out, "\n")[0]
	// 路径:行号: + 300 字符（长行被截断，不含行尾 y 串）
	if len([]rune(strings.SplitN(line, ":", 3)[2])) != grepMaxLineRunes {
		t.Errorf("超长行未按上限截断: 长度=%d", len([]rune(line)))
	}
}
