package hooks

import (
	"context"
	"strings"
	"testing"
)

// deny list 必须覆盖 $()、反引号与解释器 -c 内联命令——
// 这些此前是「首词判定」的盲区，可绕过 sudo/shutdown/mkfs 的硬拒绝。
func TestCheckBashCommandDenyListCoversNestedCommands(t *testing.T) {
	h := NewHookSystem()
	h.SetAsker(func(context.Context, PermissionRequest) PermissionDecision {
		return PermissionAllowOnce // 确认流程全放行，只看硬拒绝是否命中
	})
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
			got := checkBashCommand(h, context.Background(), tc.cmd, t.TempDir())
			if !strings.Contains(got, "deny list") {
				t.Errorf("%q 应命中 deny list，got %q", tc.cmd, got)
			}
		})
	}
}

// 普通命令不应被误伤。
func TestCheckBashCommandAllowsNormalCommands(t *testing.T) {
	h := NewHookSystem()
	h.SetAsker(func(context.Context, PermissionRequest) PermissionDecision {
		return PermissionAllowOnce
	})
	for _, cmd := range []string{"git status", `echo "hello world"`, "ls -la"} {
		if got := checkBashCommand(h, context.Background(), cmd, t.TempDir()); got != "" {
			t.Errorf("%q 不应被拒绝: %s", cmd, got)
		}
	}
}
