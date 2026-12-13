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
