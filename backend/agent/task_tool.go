package agent

// task 工具：启动子代理处理复杂子任务

import (
	"encoding/json"
	"strings"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"

	"desktop-agent/backend/tools"
)

// TaskTool 让主代理能启动子代理处理复杂子任务，只返回最终结论。
type TaskTool struct {
	agent *Agent // 持有 Agent 引用，用于调用 spawnSubagent
}

// NewTaskTool 创建 TaskTool，需要传入 Agent 引用。
func NewTaskTool(agent *Agent) *TaskTool {
	return &TaskTool{agent: agent}
}

// Name 返回工具名称。
func (t *TaskTool) Name() string {
	return "task"
}

// taskToolDescription 是 task 工具的人类可读描述，Definition 与 Description 共用。
const taskToolDescription = "Launch a subagent to handle a complex subtask. Returns only the final conclusion."

// Description 返回工具的人类可读描述。
func (t *TaskTool) Description() string {
	return taskToolDescription
}

// Definition 返回工具的 JSON schema 定义。
func (t *TaskTool) Definition() openai.ChatCompletionToolUnionParam {
	return openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
		Name:        "task",
		Description: openai.String(taskToolDescription),
		Parameters: shared.FunctionParameters{
			"type": "object",
			"properties": map[string]any{
				"description": map[string]any{
					"type":        "string",
					"description": "A description of the subtask to delegate to the subagent.",
				},
			},
			"required": []string{"description"},
		},
	})
}

// Execute 执行 task 工具，启动子代理并返回摘要。
func (t *TaskTool) Execute(args string) (string, tools.ToolStatus) {
	var parsed struct {
		Description string `json:"description"`
	}
	if err := json.Unmarshal([]byte(args), &parsed); err != nil {
		return "Error parsing arguments: " + err.Error(), tools.ToolStatusError
	}
	// 缺失/空描述时不启动子代理：模型在无任务描述下自行发挥，
	// 可能调用文件工具执行无关操作，返回错误让模型带正确参数重试
	if strings.TrimSpace(parsed.Description) == "" {
		return "Error: 'description' must be a non-empty description of the subtask", tools.ToolStatusError
	}
	return t.agent.spawnSubagent(parsed.Description), tools.ToolStatusSuccess
}
