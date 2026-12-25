//go:build windows

// Package procutil 封装跨平台的子进程树终止：命令行工具与脚本 hook
// 共用同一套实现，保证超时/取消后连同孙进程一起回收，不留孤儿。
package procutil

import (
	"os/exec"
	"strconv"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// StartTree 启动命令并把子进程挂进 KILL_ON_JOB_CLOSE 的 Job Object。
// 返回的 cleanup 在 Wait 结束后调用：关闭 Job 终止残留孙进程并释放句柄。
// Job 创建/绑定失败时由 Cancel 退化为 taskkill /T 整树终止，不阻塞命令执行本身。
// cmd.Cancel 在 cmd.Start 之前一次性设置（避免 Start 后改写 Cancel 字段与 exec watcher 并发读写竞态），
// 内部共享句柄与绑定标志均由 mu 保护（并发 CloseHandle 不会重复关闭同一有效句柄值）。
func StartTree(cmd *exec.Cmd) (func(), error) {
	var mu sync.Mutex
	var job windows.Handle
	var assigned bool
	closed := false

	closeJob := func() {
		mu.Lock()
		defer mu.Unlock()
		if !closed && job != 0 {
			_ = windows.CloseHandle(job)
			job = 0
		}
		closed = true
	}

	cmd.Cancel = func() error {
		mu.Lock()
		wasAssigned := assigned && job != 0 && !closed
		if job != 0 && !closed {
			_ = windows.CloseHandle(job)
			job = 0
		}
		closed = true
		mu.Unlock()
		if cmd.Process == nil {
			return nil
		}
		if !wasAssigned {
			// Job 未成功绑定：taskkill /T /F 按 PID 终止整棵进程树，再 Kill 兜底。
			_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
		}
		// Job 已绑定：上面关闭 KILL_ON_JOB_CLOSE Job 句柄已触发整树终止，再 Kill 主进程句柄兜底。
		return cmd.Process.Kill()
	}

	j, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return startDegraded(cmd, closeJob)
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(j, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		_ = windows.CloseHandle(j)
		return startDegraded(cmd, closeJob)
	}

	if err := cmd.Start(); err != nil {
		_ = windows.CloseHandle(j)
		return nil, err
	}

	mu.Lock()
	job = j
	mu.Unlock()

	ph, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE,
		false, uint32(cmd.Process.Pid))
	if err == nil {
		if err := windows.AssignProcessToJobObject(j, ph); err == nil {
			mu.Lock()
			assigned = true
			mu.Unlock()
		}
		_ = windows.CloseHandle(ph)
	}
	// 未绑定成功时 job 句柄仍由 closeJob 释放，Cancel 自动走 taskkill 整树兜底。
	return closeJob, nil
}

// startDegraded 在 Job 初始化失败时按普通方式启动（Cancel 已在上方设为 taskkill 整树兜底）。
func startDegraded(cmd *exec.Cmd, closeJob func()) (func(), error) {
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return closeJob, nil
}
