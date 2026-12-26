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

// memoryReadToolDescription 与 Definition 共用：说明何时该读——
// 写入前先读以保留已有内容，或需要查看完整记忆时。
const memoryReadToolDescription = "Read the complete cross-session memory document. " +
	"Call it before writing to preserve existing content, or whenever you need the full stored memories. " +
	"The memory is already injected into the conversation, so only call this when you need the unabridged text."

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
