package main

// desktop-agent 入口：原生 UI 是唯一运行模式。
//
//	go run .   # 启动 MyGo native UI（无 WebView，纯 Go 绘制）
//
// 前后端目录分离：
//
//	backend/   组装根 + 按域子包 —— Agent、工具、配置、记忆、cron、MCP 等全部后端逻辑
//	frontend/  MyGo native UI —— 通过 Backend 接口（端口）驱动后端，事件通道全阶段可见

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
	// 进程生命周期根 ctx：SIGINT/SIGTERM（任务结束、任务管理器终止）触发取消，
	// 经 System.Shutdown 优雅清理（停回合/调度器、收 MCP 子进程、关日志）。
	rootCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	sys := backend.Setup(rootCtx)

	// 信号触发：后台 goroutine 执行清理后退出（前端 UI 循环不监听 ctx）
	safego.Go("main.signalShutdown", func() {
		<-rootCtx.Done()
		sys.Shutdown()
		os.Exit(0)
	})

	err := frontend.Run(sys)
	// 窗口正常关闭：主线程走同一清理路径
	sys.Shutdown()
	if err != nil {
		fmt.Fprintln(os.Stderr, "UI error:", err)
		os.Exit(1)
	}
}
