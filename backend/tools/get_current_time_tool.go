package tools

import (
	"fmt"
	"strings"
	"time"
	_ "time/tzdata" // 内嵌 IANA 时区库：Windows 与交叉编译产物不依赖系统 zoneinfo

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// getCurrentTimeToolDescription 是工具的人类可读描述，Definition 与 Description 共用。
// 描述保持静态：不写当前时间或默认时区，避免破坏提示词前缀缓存。
const getCurrentTimeToolDescription = "Get the current date, time and weekday. Uses the system local timezone by default; " +
	"pass an optional IANA timezone name such as Asia/Shanghai to query another timezone. " +
	"Call this whenever a request involves the current date, time, weekday, or relative time such as today, " +
	"tomorrow or next week; do not guess the current date or time. " +
	"Returns local time, ISO 8601 timestamp, weekday, timezone name, UTC time and Unix timestamp."

// getCurrentTimeParams 是 get_current_time 的可选参数。
type getCurrentTimeParams struct {
	Timezone string `json:"timezone,omitempty"`
}

// GetCurrentTimeTool 返回当前日期时间，默认使用系统本地时区。
type GetCurrentTimeTool struct {
	now func() time.Time
}

// NewGetCurrentTimeTool 创建跟随系统本地时区的 get_current_time 工具。
func NewGetCurrentTimeTool() *GetCurrentTimeTool {
	return &GetCurrentTimeTool{now: time.Now}
}

// Name 返回工具名称。
func (t *GetCurrentTimeTool) Name() string { return "get_current_time" }

// Description 返回工具的人类可读描述。
func (t *GetCurrentTimeTool) Description() string { return getCurrentTimeToolDescription }

// Definition 返回 JSON Schema 定义：可选传入 IANA 时区名。
func (t *GetCurrentTimeTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("get_current_time", getCurrentTimeToolDescription, shared.FunctionParameters{
		"type": "object",
		"properties": map[string]any{
			"timezone": map[string]string{
				"type":        "string",
				"description": "Optional IANA timezone name, e.g. Asia/Shanghai. Omit to use the system local timezone.",
			},
		},
	})
}

// Execute 返回当前时间快照；未传 timezone 时使用系统本地时区，非法时区名直接报错。
func (t *GetCurrentTimeTool) Execute(args string) (string, ToolStatus) {
	var params getCurrentTimeParams
	if strings.TrimSpace(args) != "" {
		parsed, err := parseToolArgs[getCurrentTimeParams](args)
		if err != nil {
			return toolError(err)
		}
		params = parsed
	}

	now := t.now()
	loc := time.Local
	tzName := "system local"
	if name := strings.TrimSpace(params.Timezone); name != "" {
		loaded, err := time.LoadLocation(name)
		if err != nil {
			return fmt.Sprintf("Error: invalid timezone %q: use an IANA timezone name such as Asia/Shanghai", name), ToolStatusError
		}
		loc = loaded
		tzName = name
	}
	local := now.In(loc)
	zone, _ := local.Zone()
	if zone != "" {
		tzName += " (" + zone + ")"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Local time: %s\n", local.Format("2006-01-02 15:04:05"))
	fmt.Fprintf(&b, "ISO8601: %s\n", local.Format(time.RFC3339))
	fmt.Fprintf(&b, "Weekday: %s\n", local.Weekday().String())
	fmt.Fprintf(&b, "Timezone: %s\n", tzName)
	fmt.Fprintf(&b, "UTC: %s\n", now.UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, "Unix: %d", now.Unix())
	return b.String(), ToolStatusSuccess
}
