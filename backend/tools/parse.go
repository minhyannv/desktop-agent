package tools

// 工具参数解析公共入口：六个内置工具的 Execute 开头共用同一套
// Unmarshal 样板，收敛到此处保证错误文案与状态口径一致。

import (
	"encoding/json"
	"fmt"
)

// parseToolArgs 把 JSON 参数解析到类型 T（各工具的 params 结构体）。
// 解析失败时返回零值、可直接回传给模型的错误文本与 ToolStatusError；
// 错误文案统一为 "Error: <原因>"，与各工具历史输出保持一致。
func parseToolArgs[T any](args string) (T, string, ToolStatus) {
	var params T
	if err := json.Unmarshal([]byte(args), &params); err != nil {
		return params, fmt.Sprintf("Error: %v", err), ToolStatusError
	}
	return params, "", ToolStatusSuccess
}
