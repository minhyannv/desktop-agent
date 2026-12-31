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
const getCurrentTimeToolDescription = "Get the current date, time and weekday in the user's timezone. " +
	"Call this whenever a request involves the current date, time, weekday, or relative time such as today, " +
	"tomorrow or next week; do not guess the current date or time. " +
	"Returns local time, ISO 8601 timestamp, weekday, timezone name, UTC time and Unix timestamp."

// TimezoneProvider 是时区配置端口：返回 IANA 时区名，空串表示跟随系统。
type TimezoneProvider interface {
	TimezoneInfo() string
}

// TimezoneFunc 把函数适配为 TimezoneProvider（测试与轻量注入用）。
type TimezoneFunc func() string

func (f TimezoneFunc) TimezoneInfo() string { return f() }

// GetCurrentTimeTool 返回当前日期时间与用户配置时区。
// timezoneProvider 非 nil 时每次执行读取最新配置（设置保存后下一次查询生效）。
type GetCurrentTimeTool struct {
	now              func() time.Time
	timezoneProvider TimezoneProvider
}

// NewGetCurrentTimeTool 创建跟随系统本地时区的 get_current_time 工具。
func NewGetCurrentTimeTool() *GetCurrentTimeTool {
	return &GetCurrentTimeTool{now: time.Now}
}

// NewGetCurrentTimeToolWithProvider 创建动态读取时区配置的工具：
// provider 在每次执行时调用，必须并发安全（配置中心读锁即可）。
func NewGetCurrentTimeToolWithProvider(provider TimezoneProvider) *GetCurrentTimeTool {
	return &GetCurrentTimeTool{now: time.Now, timezoneProvider: provider}
}

// Name 返回工具名称。
func (t *GetCurrentTimeTool) Name() string { return "get_current_time" }

// Description 返回工具的人类可读描述。
func (t *GetCurrentTimeTool) Description() string { return getCurrentTimeToolDescription }

// Definition 返回静态 JSON Schema 定义（无参数）。
func (t *GetCurrentTimeTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("get_current_time", getCurrentTimeToolDescription, shared.FunctionParameters{
		"type":       "object",
		"properties": map[string]any{},
	})
}

// Execute 返回当前时间快照；时区配置非法时回退为系统本地时区。
func (t *GetCurrentTimeTool) Execute(string) (string, ToolStatus) {
	now := t.now()
	loc := time.Local
	tzName := ""
	if t.timezoneProvider != nil {
		if name := strings.TrimSpace(t.timezoneProvider.TimezoneInfo()); name != "" {
			if loaded, err := time.LoadLocation(name); err == nil {
				loc = loaded
				tzName = name
			}
		}
	}
	local := now.In(loc)
	zone, _ := local.Zone()
	if tzName == "" {
		tzName = "system local"
	}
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
