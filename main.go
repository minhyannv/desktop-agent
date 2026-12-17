package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"desktop-agent/backend"
	"desktop-agent/backend/safego"
	"desktop-agent/frontend"
)

func main() {
	// 单实例锁必须先于 backend.Setup：第二实例把启动参数转交首实例后直接退出，
	// 不初始化调度器、日志、记忆库或写任何数据文件。
	if !frontend.AcquireSingleInstance() {
		return
	}

	// 进程生命周期根 ctx：SIGINT/SIGTERM（任务结束、任务管理器终止）触发取消，
	// 经 System.Shutdown 优雅清理（停回合/调度器、收 MCP 子进程、关日志）。
	rootCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	sys := backend.Setup(rootCtx)

	// 信号触发：后台 goroutine 执行清理后退出（前端 UI 循环不监听 ctx）。
	safego.Go("main.signalShutdown", func() {
		<-rootCtx.Done()
		sys.Shutdown()
		os.Exit(0)
	})

	err := frontend.Run(sys)
	// 窗口正常关闭：主线程走同一清理路径。
	sys.Shutdown()
	if err != nil {
		fmt.Fprintln(os.Stderr, "UI error:", err)
		os.Exit(1)
	}
}
