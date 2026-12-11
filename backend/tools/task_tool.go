package tools

// task 工具：启动子代理处理复杂子任务。
//
// SubagentSpawner 是子代理启动端口：Agent 实现该接口并在组装根注入，
// tools 包不反向依赖 agent 包。

// SpawnSubagentTool 让主代理能启动子代理处理复杂子任务，只返回最终结论。

import (
	"strings"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// SubagentSpawner 启动子代理处理子任务，返回最终摘要文本。
type SubagentSpawner interface {
	SpawnSubagent(description string) string
}

// SpawnSubagentTool 让主代理能启动子代理处理复杂子任务，只返回最终结论。
type SpawnSubagentTool struct {
	spawner SubagentSpawner
}

// NewSpawnSubagentTool 创建 SpawnSubagentTool，需要传入子代理启动器。
func NewSpawnSubagentTool(spawner SubagentSpawner) *SpawnSubagentTool {
	return &SpawnSubagentTool{spawner: spawner}
}

// Name 返回工具名称。
func (t *SpawnSubagentTool) Name() string {
	return "spawn_subagent"
}

// spawnSubagentDescription 是 spawn_subagent 工具的人类可读描述，Definition 与 Description 共用。
const spawnSubagentDescription = "Launch a subagent to handle a complex subtask. Returns only the final conclusion. The subagent has a limited toolset and runs for at most 30 turns."

// Description 返回工具的人类可读描述。
func (t *SpawnSubagentTool) Description() string {
	return spawnSubagentDescription
}

// Definition 返回工具的 JSON schema 定义。
func (t *SpawnSubagentTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("spawn_subagent", spawnSubagentDescription, shared.FunctionParameters{
		"type": "object",
		"properties": map[string]any{
			"description": map[string]any{
				"type":        "string",
				"description": "A description of the subtask to delegate to the subagent.",
			},
		},
		"required": []string{"description"},
	})
}

// Execute 执行 spawn_subagent 工具，启动子代理并返回摘要。
func (t *SpawnSubagentTool) Execute(args string) (string, ToolStatus) {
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
