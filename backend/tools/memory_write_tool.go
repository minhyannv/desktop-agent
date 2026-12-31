package tools

import (
	"fmt"
	"strings"

	"desktop-agent/backend/memory"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// MemoryWriter 是记忆写入端口。*memory.MemorySystem 的 Save 天然满足此接口。
type MemoryWriter interface {
	// Save 覆盖整份记忆；空内容清除记忆。
	Save(content string) error
}

// MemoryWriteTool 实现跨会话记忆的整份写入工具。
type MemoryWriteTool struct {
	mem MemoryWriter
}

// memoryWriteParams 定义 memory_write 接收的参数。
// Content 用指针以区分「缺字段」（nil，报错）与「显式传空串」（清空记忆）。
type memoryWriteParams struct {
	Content *string `json:"content"` // 整份记忆内容（markdown）
}

// NewMemoryWriteTool 创建绑定记忆系统的 memory_write 工具。
func NewMemoryWriteTool(mem MemoryWriter) *MemoryWriteTool {
	return &MemoryWriteTool{mem: mem}
}

// memoryWriteToolDescription 与 Definition 共用，必须讲清「整份覆盖、原样保存」
// 以及何时写、何时不写，否则模型会在每回合都写或覆盖掉已有内容。
// 描述里不复述自身工具名，也不点名其他工具。
var memoryWriteToolDescription = fmt.Sprintf("Persist durable facts across sessions by writing the complete memory document. "+
	"The memory is one plain Markdown document (at most %d KB) injected into every future conversation; "+
	"the full current content is already in your system prompt. "+
	"Call it when the user says 'remember', 'forget', or corrects a previously stated preference; "+
	"also use it for stable preferences, project constraints, and feedback the user confirms. "+
	"Always pass the FULL updated document built from the current content so existing memories are preserved; "+
	"pass an empty string to clear all memories. Content is saved verbatim, so never include credentials, "+
	"API keys, tokens, or passwords. Do NOT store anything derivable from the code or git history, "+
	"transient debugging state, or one-off task details. Do not call it on every turn.", memory.MaxBytes/1024)

// Name 返回工具名称。
func (t *MemoryWriteTool) Name() string {
	return "memory_write"
}

// Description 返回工具的人类可读描述。
func (t *MemoryWriteTool) Description() string {
	return memoryWriteToolDescription
}

// Definition 返回 OpenAI function tool 定义。
func (t *MemoryWriteTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("memory_write", memoryWriteToolDescription, shared.FunctionParameters{
		"type": "object",
		"properties": map[string]any{
			"content": map[string]any{
				"type":        "string",
				"description": fmt.Sprintf("The complete memory document in markdown, at most %d KB (larger writes are rejected). Include all existing memories you want to keep; pass an empty string to clear.", memory.MaxBytes/1024),
			},
		},
		"required": []string{"content"},
	})
}

// Execute 解析参数并执行整份记忆写入，返回结果字符串与执行状态。
func (t *MemoryWriteTool) Execute(args string) (string, ToolStatus) {
	// 参数解析为局部变量：工具是注册表中的单例，实例字段会被
	// 主回合与子代理并发读写造成数据竞争。
	params, err := parseToolArgs[memoryWriteParams](args)
	if err != nil {
		return toolError(err)
	}
	if t.mem == nil {
		return "Error: memory system unavailable", ToolStatusError
	}

	if params.Content == nil {
		return "Error: 'content' is required", ToolStatusError
	}
	content := *params.Content
	// 内容原样写入，不做脱敏或改写；凭据由描述约束模型不要写入。
	if err := t.mem.Save(content); err != nil {
		return toolError(err)
	}
	if strings.TrimSpace(content) == "" {
		return "Cleared all memories", ToolStatusSuccess
	}
	return "Saved memory", ToolStatusSuccess
}
