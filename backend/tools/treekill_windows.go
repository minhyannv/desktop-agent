//go:build windows

package tools

// 超时终止整棵子进程树：Windows 上 Kill 只终止 bash 主进程，
// 孙进程成为孤儿继续运行。把子进程树绑进 Job Object
//（JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE）：超时关闭 Job 句柄时
// 内核终止整棵树，孙进程持有的输出管道随之释放，Wait 得以返回。

import (
	"os/exec"
	"unsafe"

	"golang.org/x/sys/windows"
)

// startTree 启动命令并把子进程挂进 KILL_ON_JOB_CLOSE 的 Job Object。
// 返回的 cleanup 在 Wait 结束后调用：关闭 Job 终止残留孙进程并释放句柄。
// Job 创建/绑定失败时退化为默认单进程 Kill，不阻塞命令执行本身。
func startTree(cmd *exec.Cmd) (func(), error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		if serr := cmd.Start(); serr != nil {
			return nil, serr
		}
		return func() {}, nil
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		_ = windows.CloseHandle(job)
		if serr := cmd.Start(); serr != nil {
			return nil, serr
		}
		return func() {}, nil
	}
	if err := cmd.Start(); err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}
	ph, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE,
		false, uint32(cmd.Process.Pid))
	if err != nil {
		_ = windows.CloseHandle(job)
		return func() {}, nil // 进程已启动，退化为默认行为
	}
	defer windows.CloseHandle(ph)
	if err := windows.AssignProcessToJobObject(job, ph); err != nil {
		_ = windows.CloseHandle(job)
		return func() {}, nil
	}

	closed := false
	closeJob := func() {
		if !closed {
			closed = true
			_ = windows.CloseHandle(job)
		}
	}
	// 超时路径：先关 Job 杀整棵树（管道释放、Wait 可返回），再兜底 Kill
	cmd.Cancel = func() error {
		closeJob()
		if cmd.Process == nil {
			return nil
		}
		return cmd.Process.Kill()
	}
	return closeJob, nil
}
