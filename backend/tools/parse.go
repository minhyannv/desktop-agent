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
// 解析失败时返回零值，调用方统一用 toolError 转成可回传模型的错误文本。
func parseToolArgs[T any](args string) (T, error) {
	var params T
	err := json.Unmarshal([]byte(args), &params)
	return params, err
}
