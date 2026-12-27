package hooks

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// deny list 覆盖 $()、反引号与解释器 -c 内联命令，防止绕过 sudo/shutdown/mkfs 硬拒绝。
func TestCheckBashCommandDenyListCoversNestedCommands(t *testing.T) {
	cases := []struct {
		name string
		cmd  string
	}{
		{"命令替换", `echo $(sudo rm -rf /tmp/x)`},
		{"反引号", "echo `shutdown -h now`"},
		{"shell -c", `bash -c 'sudo apt-get update'`},
		{"python os.system", `python3 -c "import os; os.system('mkfs.ext4 /dev/sda1')"`},
		{"subprocess 参数", `python -c 'import subprocess; subprocess.run(["sudo", "reboot"])'`},
		{"绝对路径", `/usr/bin/fdisk /dev/sda`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := checkBashCommand(tc.cmd)
			if !strings.Contains(got, "deny list") {
				t.Errorf("%q 应命中 deny list，got %q", tc.cmd, got)
			}
		})
	}
}

// 命令位判定剥离赋值与包装命令，并累加 -r/-f 标志、规整等价路径写法以命中硬拒绝。
func TestCheckBashCommandDenyListCoversCommandPositions(t *testing.T) {
	cases := []struct{ name, cmd string }{
		{"赋值前缀", "X=1 sudo shutdown"},
		{"env 包装", "env sudo shutdown"},
		{"command 包装", "command sudo shutdown"},
		{"builtin 包装", "builtin sudo reboot"},
		{"env 选项", "env -i PATH=/bin sudo shutdown"},
		{"nohup 包装", "nohup dd if=/dev/zero of=/dev/sda"},
		{"分开的 rm 标志", "rm -r -f /"},
		{"rm 长标志", "rm --recursive --force /"},
		{"rm 根等价写法", "rm -rf /./../"},
		{"rm 家目录通配", "rm -rf ~/*"},
		{"env 内 sh -c", "env bash -c 'sudo shutdown'"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := checkBashCommand(tc.cmd); got == "" {
				t.Errorf("%q 应被硬拒绝，实际放行", tc.cmd)
			}
		})
	}
}

// 普通命令不应被误伤。
func TestCheckBashCommandAllowsNormalCommands(t *testing.T) {
	for _, cmd := range []string{"git status", `echo "hello world"`, "ls -la", "rm -rf build", "rm -f a.txt",
		`echo sudo`, `env | grep -i path`, `X=1 echo ok`, `rm -r -f build`,
		"timeout 5 go test ./...", `env -S "go version"`, `echo "x > y"`, "cp a.txt b.txt"} {
		if got := checkBashCommand(cmd); got != "" {
			t.Errorf("%q 不应被硬拒绝: %s", cmd, got)
		}
	}
}

// 包装命令、反斜杠转义、env -S 与解释器代码数组都不应绕过硬拒绝。
func TestCheckBashCommandBlocksWrappersAndEscapes(t *testing.T) {
	cases := []struct{ name, cmd string }{
		{"timeout 包装 deny", "timeout 1 sudo shutdown"},
		{"timeout 包装 rm 根", "timeout 1 rm -rf /"},
		{"setsid 包装", "setsid sudo reboot"},
		{"stdbuf 包装", "stdbuf -oL rm -rf /"},
		{"exec -a", "exec -a x sudo shutdown"},
		{"env -S 拆串", `env -S "sudo shutdown"`},
		{"env -i -S 拆串", `env -i -S "rm -rf /"`},
		{"反斜杠转义 rm", `\rm -rf /`},
		{"反斜杠转义 sudo", `\sudo ls`},
		{"python 数组参数 rm 根", `python3 -c 'import subprocess; subprocess.run(["rm","-rf","/"])'`},
		{"sh -c 内 timeout 包装", `sh -c 'timeout 1 sudo shutdown'`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := checkBashCommand(tc.cmd); got == "" {
				t.Errorf("%q 应被硬拒绝，实际放行", tc.cmd)
			}
		})
	}
}

// 新增绕过回归：无空格重定向、$HOME、子 shell/花括号分组与组合 -c 参数。
func TestBashGuardAdditionalBypassCases(t *testing.T) {
	for _, cmd := range []string{
		"rm -rf $HOME", "rm -rf ${HOME}", "(rm -rf /)", "{ rm -rf /; }",
		"bash -lc 'rm -rf /'", "sh -ec 'sudo ls'", "! rm -rf /",
	} {
		if got := checkBashCommand(cmd); got == "" {
			t.Errorf("checkBashCommand(%q) 应被硬拒绝", cmd)
		}
	}
	dir := t.TempDir()
	outside := filepath.Join(filepath.Dir(dir), "x.txt")
	for _, cmd := range []string{
		"echo hi>" + outside,
		"echo hi>>" + outside,
		"echo hi 2>" + outside,
		"echo hi >" + outside,
		"echo hi > \"" + outside + "\"",
	} {
		if got := bashOutsideTargets(cmd, dir); len(got) == 0 {
			t.Errorf("bashOutsideTargets(%q) 应识别越界重定向目标", cmd)
		}
	}
	if got := bashOutsideTargets(`echo "x > `+outside+`"`, dir); len(got) != 0 {
		t.Errorf("引号内 > 不应误判为重定向: %v", got)
	}
}

// cmd /c 与 powershell -Command 的内联命令也进入静态检查：越界重定向与硬拒绝都命中。
func TestBashGuardWindowsShellInlineCommands(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(filepath.Dir(dir), "x.txt")
	for _, cmd := range []string{
		`cmd /c "echo hi > ` + outside + `"`,
		`cmd /C "echo hi > ` + outside + `"`,
		`cmd /k "echo hi >> ` + outside + `"`,
		`powershell -Command "echo hi > ` + outside + `"`,
		`powershell -c "echo hi > ` + outside + `"`,
		`pwsh -Command "echo hi 2> ` + outside + `"`,
	} {
		if got := bashOutsideTargets(cmd, dir); len(got) == 0 {
			t.Errorf("bashOutsideTargets(%q) 应识别内联命令的越界重定向目标", cmd)
		}
	}
	for _, cmd := range []string{
		`cmd /c "shutdown -s"`,
		`cmd /C "sudo ls"`,
		`powershell -Command "shutdown /s"`,
		`pwsh -c "dd if=/dev/zero of=/dev/sda"`,
	} {
		if got := checkBashCommand(cmd); got == "" {
			t.Errorf("checkBashCommand(%q) 应命中 deny list", cmd)
		}
	}
	// 普通内联命令不应被误判。
	for _, cmd := range []string{
		`cmd /c "dir"`,
		`powershell -Command "Get-ChildItem"`,
	} {
		if got := checkBashCommand(cmd); got != "" {
			t.Errorf("checkBashCommand(%q) 不应被硬拒绝: %s", cmd, got)
		}
	}
}

// WSL 挂载路径与 MSYS /c/... 写法同样归一到盘符：/mnt/c/... 越界要进审批、
// /mnt/c 与 /mnt/c/* 属于盘符根要硬拒绝，不能因为 filepath.IsAbs 为 false 而放行。
func TestBashGuardWSLMountPathsNormalized(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("msysToWindows 仅在 Windows 生效")
	}
	if got := msysToWindows("/mnt/c/Users/a/.ssh/id_rsa"); got != "C:/Users/a/.ssh/id_rsa" {
		t.Errorf("msysToWindows(/mnt/c/...) = %q", got)
	}
	if got := msysToWindows("/mnt/D/Work"); got != "D:/Work" {
		t.Errorf("msysToWindows(/mnt/D/Work) = %q", got)
	}
	if got := msysToWindows("/mnt/wsl/data"); got != "/mnt/wsl/data" {
		t.Errorf("非盘符挂载不应改写: %q", got)
	}
	for _, target := range []string{"/mnt/c", "/mnt/c/", "/mnt/c/*", "/mnt/d/*"} {
		if !isRootOrHomeTarget(target) {
			t.Errorf("%q 应判为盘符根/顶层通配", target)
		}
	}
	if isRootOrHomeTarget("/mnt/c/Users/*") {
		t.Error("盘符下子目录通配不应判为根目标")
	}
	base := filepath.Join(t.TempDir(), "ws")
	if err := os.MkdirAll(base, 0o700); err != nil {
		t.Fatal(err)
	}
	if !outOfWorkspace(base, "/mnt/c/Users/a/.ssh/id_rsa") {
		t.Error("WSL 盘符路径应判为工作区外")
	}
	if got := checkBashCommand("rm -rf /mnt/c"); got == "" {
		t.Error("rm -rf /mnt/c 应被硬拒绝")
	}
}
