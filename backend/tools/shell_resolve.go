package tools

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// bashPathEnv 允许用户显式指定执行命令用的 bash 可执行文件（绝对路径，或 PATH 上的名字）。
// 语义对齐业界做法：Windows 上不静默接受 WSL 的 bash，而是要求 Git Bash 或显式路径。
const bashPathEnv = "DESKTOP_AGENT_BASH"

// errNoUsableBash 表示系统上找不到可用的 POSIX bash（Windows 上特指找不到 Git Bash）。
var errNoUsableBash = errors.New("bash not available: install Git for Windows (provides Git Bash), or set " + bashPathEnv +
	" to the full path of bash.exe (e.g. C:\\Program Files\\Git\\bin\\bash.exe)")

// resolveBash 解析用于执行命令的 bash 可执行文件。
//
// Windows 上只接受 Git for Windows（MSYS）提供的 bash：
//   - System32\bash.exe / WindowsApps\bash.exe 是 WSL 启动器。WSL 的工作目录与路径语义
//     （/mnt/c/...）与工作区（C:\...）不一致，告警以 UTF-16LE 输出会变成乱码，而且
//     bash_guard 的越界/根目录判定建立在 Windows 盘符路径上——静默落到 WSL 会让同一条
//     命令的保护强度取决于 PATH 里谁在前，因此这里显式拒绝并给出可操作提示。
//   - 探测顺序：环境变量覆盖 → 按 git.exe 安装位置反推 <Git>\bin\bash.exe → 常见安装目录
//     → PATH 上非 WSL 的 bash.exe。
//
// 非 Windows 平台直接取 PATH 上的 bash。
func resolveBash() (string, error) {
	if override := strings.TrimSpace(os.Getenv(bashPathEnv)); override != "" {
		p, err := exec.LookPath(override)
		if err != nil {
			return "", fmt.Errorf("%s=%q is not usable: %w", bashPathEnv, override, err)
		}
		if runtime.GOOS == "windows" && isWSLLauncher(p) {
			return "", fmt.Errorf("%s=%q points to the WSL launcher, not Git Bash; set it to Git for Windows' bash.exe instead", bashPathEnv, override)
		}
		return p, nil
	}

	if runtime.GOOS != "windows" {
		p, err := exec.LookPath("bash")
		if err != nil {
			return "", fmt.Errorf("%w (%v)", errNoUsableBash, err)
		}
		return p, nil
	}

	for _, candidate := range windowsBashCandidates() {
		if isRegularFile(candidate) {
			return candidate, nil
		}
	}
	if p, err := exec.LookPath("bash"); err == nil && !isWSLLauncher(p) {
		return p, nil
	}
	return "", errNoUsableBash
}

// windowsBashCandidates 按优先级列出 Git for Windows 常见安装位置下的 bash.exe。
func windowsBashCandidates() []string {
	var out []string
	seen := map[string]bool{}
	addInstallDir := func(base string) {
		if base == "" {
			return
		}
		for _, rel := range []string{filepath.Join("bin", "bash.exe"), filepath.Join("usr", "bin", "bash.exe")} {
			p := filepath.Join(base, rel)
			key := strings.ToLower(p)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, p)
		}
	}
	// PATH 上的 git.exe 位于 <Git>\cmd 或 <Git>\bin，反推安装根（覆盖 scoop/choco/自定义路径）。
	if gitPath, err := exec.LookPath("git"); err == nil {
		addInstallDir(filepath.Dir(filepath.Dir(gitPath)))
	}
	for _, env := range []string{"ProgramW6432", "ProgramFiles", "ProgramFiles(x86)"} {
		if base := os.Getenv(env); base != "" {
			addInstallDir(filepath.Join(base, "Git"))
		}
	}
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		addInstallDir(filepath.Join(local, "Programs", "Git"))
	}
	return out
}

// isWSLLauncher 判断解析到的 bash.exe 是否为 WSL 启动器：
// %SystemRoot% 下（System32/Sysnative/SysWOW64）与 WindowsApps 别名都是 WSL 入口，不是 MSYS bash。
func isWSLLauncher(p string) bool {
	if runtime.GOOS != "windows" {
		return false
	}
	canon := p
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		canon = resolved
	}
	lower := strings.ToLower(filepath.Clean(canon))
	if filepath.Base(lower) != "bash.exe" {
		return false
	}
	winDir := os.Getenv("SystemRoot")
	if winDir == "" {
		winDir = `C:\Windows`
	}
	sys := strings.ToLower(filepath.Clean(winDir))
	for _, dir := range []string{
		filepath.Join(sys, "system32"),
		filepath.Join(sys, "sysnative"),
		filepath.Join(sys, "syswow64"),
	} {
		if strings.HasPrefix(lower, dir+string(filepath.Separator)) {
			return true
		}
	}
	return strings.Contains(lower, string(filepath.Separator)+"windowsapps"+string(filepath.Separator))
}

// isRegularFile 判断路径是否存在且为普通文件。
func isRegularFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.Mode().IsRegular()
}
