package tools

// compact 工具：让代理主动触发上下文压缩。
// 注意：此工具的 Execute 不会被实际调用，compact 在 Agent.Run 中特殊处理。

import (
	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// CompactTool 让代理能主动触发上下文压缩。
type CompactTool struct{}

// NewCompactTool 创建 CompactTool。
func NewCompactTool() *CompactTool {
	return &CompactTool{}
}

// Name 返回工具名称。
func (t *CompactTool) Name() string {
	return "compact"
}

// compactToolDescription 是 compact 工具的人类可读描述，Definition 与 Description 共用。
const compactToolDescription = "Summarize earlier conversation to free context space."

// Description 返回工具的人类可读描述。
func (t *CompactTool) Description() string {
	return compactToolDescription
}

// Definition 返回工具的 JSON schema 定义。
// 不声明任何参数：compact 在 Agent.Run 中特殊处理，整段历史统一压缩，
// 不支持 focus 等定向摘要——承诺了却不生效的参数只会误导模型。
func (t *CompactTool) Definition() openai.ChatCompletionToolUnionParam {
	return openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
		Name:        "compact",
		Description: openai.String(compactToolDescription),
		Parameters: shared.FunctionParameters{
			"type":       "object",
			"properties": map[string]any{},
		},
	})
}

// Execute 不会被实际调用，compact 在 Agent.Run 中特殊处理。
func (t *CompactTool) Execute(args string) (string, ToolStatus) {
	return "[Compact tool is handled specially in the agent loop.]", ToolStatusSuccess
}
