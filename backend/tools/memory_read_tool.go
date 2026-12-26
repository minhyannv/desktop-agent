package tools

import (
	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// MemoryReader 是记忆读取端口。*memory.MemorySystem 的 Read 天然满足此接口。
type MemoryReader interface {
	// Read 返回整份记忆文本；空记忆返回空串。
	Read() string
}

// MemoryReadTool 实现跨会话记忆的整份读取工具。
type MemoryReadTool struct {
	mem MemoryReader
}

// NewMemoryReadTool 创建绑定记忆系统的 memory_read 工具。
func NewMemoryReadTool(mem MemoryReader) *MemoryReadTool {
	return &MemoryReadTool{mem: mem}
}

// memoryReadToolDescription 与 Definition 共用：记忆默认已整份注入系统提示，
// 本工具用于核对磁盘上当前保存的内容（如同一回合内写过之后）。
const memoryReadToolDescription = "Read the current cross-session memory document (MEMORY.md) verbatim. " +
	"The complete memory is normally already injected into your system prompt, so call this only when you need " +
	"to re-check the saved content, for example after an earlier write in the same turn."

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
		"type":       "object",
		"properties": map[string]any{},
		"required":   []string{},
	})
}

// Execute 读取整份记忆并返回，返回结果字符串与执行状态。
func (t *MemoryReadTool) Execute(args string) (string, ToolStatus) {
	// 无参工具仍校验参数合法性，避免把畸形 JSON 静默当成功。
	if _, err := parseToolArgs[map[string]any](args); err != nil {
		return toolError(err)
	}
	if t.mem == nil {
		return "Error: memory system unavailable", ToolStatusError
	}
	return t.mem.Read(), ToolStatusSuccess
}
