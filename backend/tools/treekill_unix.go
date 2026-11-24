//go:build !windows

package tools

// 超时终止整棵子进程树：bash -c 启动的孙进程（npm install & 等）
// 不会随 bash 被 Kill 而退出，孤儿进程继续占用资源且输出静默丢失。

import (
	"os/exec"
	"syscall"
)

// startTree 启动命令并保证超时可终止整棵子进程树：
// Unix 把子进程归入独立进程组（Setpgid），Cancel 时对 -pgid 发 SIGKILL。
func startTree(cmd *exec.Cmd) (func(), error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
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
