//go:build !windows

// Package procutil 封装跨平台的子进程树终止：命令行工具与脚本 hook
// 共用同一套实现，保证超时/取消后连同孙进程一起回收，不留孤儿。
package procutil

import (
	"os/exec"
	"syscall"
)

// StartTree 启动命令并保证取消时可终止整棵子进程树：
// Unix 把子进程归入独立进程组（Setpgid），Cancel 时对 -pgid 发 SIGKILL。
// 返回的 cleanup 在 Wait 结束后调用（Unix 为空操作）。
func StartTree(cmd *exec.Cmd) (func(), error) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		return cmd.Process.Kill()
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return func() {}, nil
}
