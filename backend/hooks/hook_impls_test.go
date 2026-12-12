package hooks

import (
	"context"
	"strings"
	"testing"
)

// 无人值守调用（cron 及其子代理）即使全局注入了 UI 询问通道也绝不能弹窗：
// 曾出现定时任务派子代理后弹主界面审批框、无人处理且取消不掉的问题。
func TestUnattendedPermissionNeverAsks(t *testing.T) {
	h, asked := recordingHook(PermissionAllowOnce)
	hook := NewPermissionHook(h, fakePolicy{})
	tc := &ToolCallCtx{Name: "bash", Unattended: true, Ctx: context.Background(),
		Input: map[string]any{"command": "echo hi"}}
	if got := hook(tc); !strings.Contains(got, "unattended") {
		t.Fatalf("应给出无人值守拒绝原因, got %q", got)
	}
	if len(*asked) != 0 {
		t.Error("无人值守调用不应触发审批弹窗")
	}
	// 配置为「无需审批」时仍可放行，且不弹窗
	allowHook := NewPermissionHook(h, fakePolicy{toolModes: map[string]PermissionMode{"bash": ModeAllow}})
	if got := allowHook(tc); got != "" {
		t.Errorf("无需审批的无人值守调用应放行, got %q", got)
	}
	if len(*asked) != 0 {
		t.Error("无需审批时也不应弹窗")
	}
	// 普通交互调用仍然走询问通道
	tc.Unattended = false
	if got := hook(tc); got != "" {
		t.Errorf("交互调用应允许, got %q", got)
	}
	if len(*asked) != 1 {
		t.Error("交互调用应弹出一次审批")
	}
}

// deny list 必须覆盖 $()、反引号与解释器 -c 内联命令——
// 这些此前是「首词判定」的盲区，可绕过 sudo/shutdown/mkfs 的硬拒绝。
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

// 命令位可被赋值、包装命令、分开写的 -r/-f 与等价路径写法遮蔽，
// 这些此前都是硬拒绝的盲区（实跑可绕过）。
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
		`echo sudo`, `env | grep -i path`, `X=1 echo ok`, `rm -r -f build`} {
		if got := checkBashCommand(cmd); got != "" {
			t.Errorf("%q 不应被硬拒绝: %s", cmd, got)
		}
	}
}
