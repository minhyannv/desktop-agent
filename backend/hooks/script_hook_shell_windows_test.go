//go:build windows

package hooks

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

// TestWindowsShellHookArgsRoundTrip 验证 shell:true 下经 cmd.exe 传递给子进程的
// 参数与配置逐字节一致：空格、引号、反斜杠、元字符、制表符、Unicode、空参数等。
func TestWindowsShellHookArgsRoundTrip(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"plain",
		"a b",
		" leading",
		"trailing ",
		"a\tb",
		"中文 路径",
		`a"b`,
		`a\"b`,
		`a\\"b`,
		`a""b`,
		`"`,
		`\"`,
		`C:\dir\`,
		`\`,
		`\\`,
		`a&b|c<d>e^f(g)h`,
		`a,b;c=d`,
		"a!b",
		"!(PATH)!",
		"a'b",
		"",
	}
	args := []string{"-test.run=^TestScriptHookHelperProcess$", "--", "shell-args"}
	args = append(args, want...)
	cfg := ScriptHookConfig{
		Event:          ScriptEventUserPromptSubmit,
		Command:        cmdQuotedPath(exe),
		Args:           args,
		Shell:          true,
		TimeoutSeconds: 60,
	}
	h := NewHookSystem()
	RegisterScriptHooks(h, func() []ScriptHookConfig { return []ScriptHookConfig{cfg} }, nil)
	reason := h.TriggerUserPromptSubmit("hi").BlockReason
	if reason == "" {
		t.Fatal("helper 应输出收到的参数 JSON 作为拦截原因，got empty")
	}
	var got []string
	if err := json.Unmarshal([]byte(reason), &got); err != nil {
		t.Fatalf("解析 helper 输出失败: %v; reason=%q", err, reason)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("shell 参数传递不一致:\n got = %#v\nwant = %#v", got, want)
	}
}

// TestWindowsShellQuoteArgEncoding 固化编码格式，防止后续改动破坏转义层级。
func TestWindowsShellQuoteArgEncoding(t *testing.T) {
	cases := []struct {
		arg  string
		want string
	}{
		{"abc", `^"abc^"`},
		{"a b", `^"a^ b^"`},
		{`a"b`, `^"a\^"b^"`},
		{`C:\dir\`, `^"C:\dir\\^"`},
		{`a&b`, `^"a^&b^"`},
		{"", `^"^"`},
	}
	for _, tc := range cases {
		got, err := windowsShellQuoteArg(tc.arg)
		if err != nil {
			t.Fatalf("windowsShellQuoteArg(%q) error: %v", tc.arg, err)
		}
		if got != tc.want {
			t.Errorf("windowsShellQuoteArg(%q) = %s, want %s", tc.arg, got, tc.want)
		}
	}
}

// TestWindowsShellRejectsUnsafeArgs 验证含 % / 换行 / NUL 的参数与含换行的命令被拒绝执行。
func TestWindowsShellRejectsUnsafeArgs(t *testing.T) {
	for _, arg := range []string{"%PATH%", "50%", "a\nb", "a\rb", "a\x00b"} {
		if _, err := windowsShellQuoteArg(arg); err == nil {
			t.Errorf("windowsShellQuoteArg(%q) 应返回错误", arg)
		}
	}
	for _, cmd := range []string{"echo a\necho b", "echo a\r\necho b", "echo a\x00b"} {
		if _, err := windowsShellCommandLine(cmd, nil); err == nil {
			t.Errorf("windowsShellCommandLine(%q) 应返回错误", cmd)
		}
	}

	// 经事件触发时，错误参数应按失败策略返回拦截原因，且不执行命令。
	h := NewHookSystem()
	RegisterScriptHooks(h, func() []ScriptHookConfig {
		return []ScriptHookConfig{{
			Event:          ScriptEventUserPromptSubmit,
			Command:        "echo should-not-run",
			Args:           []string{"%PATH%"},
			Shell:          true,
			TimeoutSeconds: 5,
		}}
	}, nil)
	got := h.TriggerUserPromptSubmit("hi").BlockReason
	if got == "" || !strings.Contains(got, "%") {
		t.Fatalf("含 %% 参数应被拒绝并返回原因，got %q", got)
	}
}

// cmdQuotedPath 给含空格的可执行文件路径加双引号，作为 shell 命令字符串的可执行文件名。
func cmdQuotedPath(path string) string {
	return `"` + path + `"`
}
