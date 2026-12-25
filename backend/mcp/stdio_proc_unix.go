//go:build !windows

package mcp

import (
	"os/exec"
	"syscall"
	"time"
)

// configureStdioProcess 让 MCP stdio 子进程归入独立进程组：
// 超时/取消 ctx 时杀掉整组（含 npx/包装脚本拉起的孙进程），避免只杀单 PID 留下孤儿。
// killStdioTree 在会话关闭后兜底清理残留组成员。
func configureStdioProcess(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	cmd.WaitDelay = 5 * time.Second
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		return cmd.Process.Kill()
	}
}

// killStdioTree 兜底终止该进程组内残留的孙进程（在会话关闭后调用，忽略已退出错误）。
func killStdioTree(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
