//go:build windows

package mcp

import (
	"os/exec"
	"strconv"
	"time"
)

// configureStdioProcess Windows 下用 taskkill /T /F /PID 终止整棵进程树
// （taskkill 原生支持树终止，不需要在 Start 前绑 Job Object，也不依赖 cgo）。
func configureStdioProcess(cmd *exec.Cmd) {
	cmd.WaitDelay = 5 * time.Second
	killTree := func() {
		if cmd.Process == nil {
			return
		}
		_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
	}
	cmd.Cancel = func() error {
		killTree()
		if cmd.Process == nil {
			return nil
		}
		return cmd.Process.Kill()
	}
}

// killStdioTree 兜底终止残留进程树（忽略进程已退出的错误）。
func killStdioTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
}
