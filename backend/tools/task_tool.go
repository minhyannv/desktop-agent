package tools

// task 工具：启动子代理处理复杂子任务。
//
// SubagentSpawner 是子代理启动端口：Agent 实现该接口并在组装根注入，
// tools 包不反向依赖 agent 包。

import (
	"strings"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// SubagentSpawner 启动子代理处理子任务，返回最终摘要文本。
type SubagentSpawner interface {
	SpawnSubagent(description string) string
}

// TaskTool 让主代理能启动子代理处理复杂子任务，只返回最终结论。
type TaskTool struct {
	spawner SubagentSpawner
}

// NewTaskTool 创建 TaskTool，需要传入子代理启动器。
func NewTaskTool(spawner SubagentSpawner) *TaskTool {
	return &TaskTool{spawner: spawner}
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
func (t *TaskTool) Execute(args string) (string, ToolStatus) {
	params, errMsg, errSt := parseToolArgs[struct {
		Description string `json:"description"`
	}](args)
	if errSt != ToolStatusSuccess {
		return errMsg, errSt
	}
	// 缺失/空描述时不启动子代理：模型在无任务描述下自行发挥，
	// 可能调用文件工具执行无关操作，返回错误让模型带正确参数重试
	if strings.TrimSpace(params.Description) == "" {
		return "Error: 'description' must be a non-empty description of the subtask", ToolStatusError
	}
	return t.spawner.SpawnSubagent(params.Description), ToolStatusSuccess
}
