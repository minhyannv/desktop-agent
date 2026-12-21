package tools

import (
	"context"
	"strings"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// SubagentSpawner 启动子代理处理子任务，返回最终摘要文本。
// ctx 是调用方回合 ctx：子代理据此响应 Stop / 定时任务删除 / 超时，
// 不能用后台 ctx，否则无人值守的子任务永远取消不掉。
type SubagentSpawner interface {
	SpawnSubagent(ctx context.Context, description string) string
}

// NamedSubagentSpawner 是可选扩展：按具名子代理类型启动（插件提供的 agents/*.md）。
type NamedSubagentSpawner interface {
	SpawnNamedSubagent(ctx context.Context, agentType, description string) string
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
const spawnSubagentDescription = "Launch a subagent to handle a complex subtask. Returns only the final conclusion. The subagent has a limited toolset and runs for at most 30 turns. Set subagent_type to use a named subagent supplied by an enabled plugin."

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
			"subagent_type": map[string]any{
				"type":        "string",
				"description": "Optional named subagent type provided by an enabled plugin (for example \"plugin-name:agent-name\"). Omit for the default general-purpose subagent.",
			},
		},
		"required": []string{"description"},
	})
}

// Execute 执行 spawn_subagent 工具（无回合 ctx 的调用路径，如单测）。
func (t *SpawnSubagentTool) Execute(args string) (string, ToolStatus) {
	return t.ExecuteWithContext(context.Background(), args)
}

// ExecuteWithContext 带回合 ctx 执行：实现 ContextTool，
// ExecuteTool 会在正常分发路径上优先走这里。
func (t *SpawnSubagentTool) ExecuteWithContext(ctx context.Context, args string) (string, ToolStatus) {
	params, err := parseToolArgs[struct {
		Description string `json:"description"`
		AgentType   string `json:"subagent_type"`
	}](args)
	if err != nil {
		return toolError(err)
	}
	// 缺失/空描述时不启动子代理：模型在无任务描述下自行发挥，
	// 可能调用文件工具执行无关操作，返回错误让模型带正确参数重试。
	if strings.TrimSpace(params.Description) == "" {
		return "Error: 'description' must be a non-empty description of the subtask", ToolStatusError
	}
	if ctx == nil {
		ctx = context.Background()
	}
	agentType := strings.TrimSpace(params.AgentType)
	if agentType != "" {
		named, ok := t.spawner.(NamedSubagentSpawner)
		if !ok {
			return "Error: subagent_type is not supported by this runner", ToolStatusError
		}
		return named.SpawnNamedSubagent(ctx, agentType, params.Description), ToolStatusSuccess
	}
	return t.spawner.SpawnSubagent(ctx, params.Description), ToolStatusSuccess
}
