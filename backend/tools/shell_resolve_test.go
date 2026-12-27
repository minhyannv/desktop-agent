package tools

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"desktop-agent/backend/workspace"
)

// Windows 上 WSL 启动器必须被识别并拒绝：它会让 cwd/路径语义与工作区脱节，
// 并绕过 bash_guard 基于盘符路径的越界判定。
func TestResolveBashRejectsWSLLauncher(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("WSL 启动器判定仅在 Windows 生效")
	}
	winDir := os.Getenv("SystemRoot")
	if winDir == "" {
		winDir = `C:\Windows`
	}
	if !isWSLLauncher(filepath.Join(winDir, "System32", "bash.exe")) {
		t.Error("System32\\bash.exe 应判为 WSL 启动器")
	}
	if !isWSLLauncher(`C:\Users\someone\AppData\Local\Microsoft\WindowsApps\bash.exe`) {
		t.Error("WindowsApps\\bash.exe 应判为 WSL 启动器")
	}
	if isWSLLauncher(`C:\Program Files\Git\bin\bash.exe`) {
		t.Error("Git Bash 不应被判为 WSL 启动器")
	}
	wsl := filepath.Join(winDir, "System32", "bash.exe")
	if _, err := os.Stat(wsl); err != nil {
		t.Skip("本机没有 WSL 启动器，跳过覆盖路径验证")
	}
	t.Setenv(bashPathEnv, wsl)
	if p, err := resolveBash(); err == nil {
		t.Errorf("DESKTOP_AGENT_BASH 指向 WSL 启动器时应报错，got %q", p)
	}
}

// DESKTOP_AGENT_BASH 覆盖优先于自动探测，且指向不存在路径时给出可读错误而非静默回落。
func TestResolveBashHonorsOverride(t *testing.T) {
	fake := filepath.Join(t.TempDir(), "fake-bash.exe")
	if err := os.WriteFile(fake, []byte("x"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(bashPathEnv, fake)
	got, err := resolveBash()
	if runtime.GOOS == "windows" {
		// 名字含 "bash" 但不在 System32/WindowsApps：LookPath 对绝对路径直接返回。
		if err != nil {
			t.Fatalf("覆盖为普通 bash 路径应生效: %v", err)
		}
		if !strings.EqualFold(filepath.Clean(got), filepath.Clean(fake)) {
			t.Errorf("resolveBash() = %q, want %q", got, fake)
		}
	} else {
		// 非 Windows 允许任意名字，LookPath 同样返回覆盖路径。
		if err != nil {
			t.Fatalf("覆盖为 bash 路径应生效: %v", err)
		}
	}

	t.Setenv(bashPathEnv, filepath.Join(t.TempDir(), "missing-bash"))
	if _, err := resolveBash(); err == nil || !strings.Contains(err.Error(), bashPathEnv) {
		t.Errorf("覆盖路径不存在时应报含变量名的错误，got %v", err)
	}
}

// bash 工具在 shell 不可用时返回明确错误（而非落入 PATH 上的其它 bash）。
func TestBashToolReportsUnavailableShell(t *testing.T) {
	t.Setenv(bashPathEnv, filepath.Join(t.TempDir(), "no-such-bash"))
	b := NewBashTool(workspace.NewRoot(t.TempDir(), workspace.Options{}))
	out, st := b.Execute(`{"command":"echo hi"}`)
	if st != ToolStatusError || !strings.Contains(out, bashPathEnv) {
		t.Errorf("shell 不可用时的工具返回 = (%s, %q)", st, out)
	}
}
