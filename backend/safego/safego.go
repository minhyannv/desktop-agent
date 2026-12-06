// Package safego 是后台 goroutine 的统一启动器：捕获并记录 panic，
// 避免单个后台任务的崩溃拖垮整个进程。
//
// 为什么需要它：生产代码里有大量后台 goroutine（回合执行、cron、MCP 连接、
// UI 状态拉取、各类异步按钮回调）。Go 的规则是「goroutine 里未捕获的 panic
// 终止整个进程」，且无法在外部 recover。任一第三方 SDK、工具 Execute 或
// 窗口关闭后的 win.Update 抛出的 panic 都会让用户整个应用闪退。
//
// 用 Go 启动的 goroutine，panic 会被记录为一条 error 日志（含任务名与调用栈）
// 后结束该 goroutine，其余任务与主线程不受影响。fn 内部原有的 defer（如
// wg.Done、close(done)、归还 inflight 名额）照常执行——recover 只包在最外层。
//
// 约束：只对「崩溃后无需恢复原任务」的短任务/可重试任务使用。需要精确控制
// panic 语义的入口（如回合执行要标记失败结局、清理 ctx）应在 fn 内部自行
// recover，Go 作为最后一道兜底。
package safego

import (
	"fmt"
	"log/slog"
	"runtime/debug"
)

// Go 在带 panic 保护的独立 goroutine 中启动 fn。
// name 用于日志定位，取「包名.职责」形式，如 "engine.turn"、"ui.snapshot"。
func Go(name string, fn func()) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("panic in background goroutine",
					"task", name,
					"panic", fmt.Sprint(r),
					"stack", string(debug.Stack()))
			}
		}()
		fn()
	}()
}
