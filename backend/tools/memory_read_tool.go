package tools

import (
	"fmt"
	"strings"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// MemoryReader 是记忆读取端口。*memory.MemorySystem 的 LookupMemory 天然满足此接口。
type MemoryReader interface {
	// LookupMemory 按标题返回记忆正文；标题不存在时返回 false。
	LookupMemory(title string) (string, bool)
}

// MemoryReadTool 实现 cross-session 记忆的按标题读取工具。
type MemoryReadTool struct {
	mem MemoryReader
}

// memoryReadParams 定义 memory_read 接收的参数。
type memoryReadParams struct {
	Title string `json:"title"` // 标题，兼作记忆标识
}

// NewMemoryReadTool 创建绑定记忆系统的 memory_read 工具。
func NewMemoryReadTool(mem MemoryReader) *MemoryReadTool {
	return &MemoryReadTool{mem: mem}
}

// memoryReadToolDescription 与 Definition 共用：说明何时该读——
// 索引里有标题但正文没给到，或给到的正文被截断。
const memoryReadToolDescription = "Read the full content of one stored memory by its title. " +
	"Use it when a title in the memory index looks relevant but its content was not provided, " +
	"or when a provided memory is marked as truncated. " +
	"Titles are matched ignoring case and surrounding whitespace."

// Name 返回工具名称。
func (t *MemoryReadTool) Name() string {
	return "memory_read"
}

// Description 返回工具的人类可读描述。
func (t *MemoryReadTool) Description() string {
	return memoryReadToolDescription
}

// Definition 返回 OpenAI function tool 定义。
func (t *MemoryReadTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("memory_read", memoryReadToolDescription, shared.FunctionParameters{
		"type": "object",
		"properties": map[string]any{
			"title": map[string]any{
				"type":        "string",
				"description": "Exact title of the memory, as listed in the memory index.",
			},
		},
		"required": []string{"title"},
	})
}

// Execute 解析参数并按标题读取记忆，返回记忆正文与执行状态。
func (t *MemoryReadTool) Execute(args string) (string, ToolStatus) {
	// 参数解析为局部变量：工具是注册表中的单例，实例字段会被
	// 主回合与子代理并发读写造成数据竞争。
	params, errMsg, errSt := parseToolArgs[memoryReadParams](args)
	if errSt == ToolStatusError {
		return errMsg, errSt
	}
	if t.mem == nil {
		return "Error: memory system unavailable", ToolStatusError
	}
	title := strings.TrimSpace(params.Title)
	if title == "" {
		return "Error: 'title' is required", ToolStatusError
	}
	body, ok := t.mem.LookupMemory(title)
	if !ok {
		return fmt.Sprintf("Error: memory %q not found", title), ToolStatusError
	}
	return body, ToolStatusSuccess
}
