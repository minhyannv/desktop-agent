package tools

import (
	"encoding/json"
	"fmt"
)

// toolError 把 Go error 转成工具层统一的错误文本与状态。
func toolError(err error) (string, ToolStatus) {
	return fmt.Sprintf("Error: %v", err), ToolStatusError
}

// parseToolArgs 把 JSON 参数解析到类型 T（各工具的 params 结构体）。
// 解析失败时返回零值、可直接回传给模型的错误文本与 ToolStatusError。
func parseToolArgs[T any](args string) (T, string, ToolStatus) {
	var params T
	if err := json.Unmarshal([]byte(args), &params); err != nil {
		msg, st := toolError(err)
		return params, msg, st
	}
	return params, "", ToolStatusSuccess
}
