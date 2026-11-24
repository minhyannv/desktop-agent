package mcp

// connect_mcp 工具：连接 MCP 服务器并发现工具。

import (
	"desktop-agent/backend/tools"
	"encoding/json"
	"fmt"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// ConnectMCPTool 实现 connect_mcp 工具。
type ConnectMCPTool struct {
	mcpManager *MCPManager
}

// NewConnectMCPTool 创建 connect_mcp 工具实例。
func NewConnectMCPTool(m *MCPManager) *ConnectMCPTool {
	return &ConnectMCPTool{mcpManager: m}
}

// Name 返回工具名称。
func (t *ConnectMCPTool) Name() string { return "connect_mcp" }

// connectMCPToolDescription 是 connect_mcp 工具的人类可读描述，Definition 与 Description 共用。
const connectMCPToolDescription = "Connect to a configured MCP server by name and discover its tools."

// Description 返回工具的人类可读描述。
func (t *ConnectMCPTool) Description() string {
	return connectMCPToolDescription
}

// Definition 返回工具的 JSON Schema 定义。
func (t *ConnectMCPTool) Definition() openai.ChatCompletionToolUnionParam {
	return openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
		Name:        "connect_mcp",
		Description: openai.String(connectMCPToolDescription),
		Parameters: shared.FunctionParameters{
			"type":       "object",
			"properties": map[string]any{"name": map[string]string{"type": "string"}},
			"required":   []string{"name"},
		},
	})
}

// Execute 执行 connect_mcp 工具。
func (t *ConnectMCPTool) Execute(args string) (string, tools.ToolStatus) {
	var a struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(args), &a); err != nil {
		return fmt.Sprintf("Error parsing arguments: %v", err), tools.ToolStatusError
	}
	return t.mcpManager.Connect(a.Name), tools.ToolStatusSuccess
}
