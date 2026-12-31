package tools

import (
	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// loadSkillResourceToolDescription 是 load_skill_resource 工具的人类可读描述，
// Definition 与 Description 共用。
const loadSkillResourceToolDescription = "Loads a resource file within a skill directory (e.g. references/, assets/, scripts/, or other bundled subdirectories). Use it to read files bundled with a skill instead of general file tools."

// loadSkillResourceParams 是 load_skill_resource 的参数。
type loadSkillResourceParams struct {
	Skill string `json:"skill"`
	Path  string `json:"path"`
}

// LoadSkillResourceTool 读取技能目录内子目录中的资源文件
// （如 references/、assets/、scripts/，或技能自带的其他子目录）。
type LoadSkillResourceTool struct {
	catalog SkillCatalog
}

// NewLoadSkillResourceTool 创建 LoadSkillResourceTool。
func NewLoadSkillResourceTool(catalog SkillCatalog) *LoadSkillResourceTool {
	return &LoadSkillResourceTool{catalog: catalog}
}

// Name 返回工具名称。
func (t *LoadSkillResourceTool) Name() string { return "load_skill_resource" }

// Description 返回工具的人类可读描述。
func (t *LoadSkillResourceTool) Description() string { return loadSkillResourceToolDescription }

// Definition 返回工具的 JSON schema 定义。
func (t *LoadSkillResourceTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("load_skill_resource", loadSkillResourceToolDescription, shared.FunctionParameters{
		"type": "object",
		"properties": map[string]any{
			"skill": map[string]any{
				"type":        "string",
				"description": "The name of the skill that owns the resource.",
			},
			"path": map[string]any{
				"type":        "string",
				"description": "Resource path relative to the skill directory, e.g. references/example.md.",
			},
		},
		"required": []string{"skill", "path"},
	})
}

// Execute 执行 load_skill_resource：返回资源文件内容（UTF-8 截断保护）。
func (t *LoadSkillResourceTool) Execute(args string) (string, ToolStatus) {
	params, err := parseToolArgs[loadSkillResourceParams](args)
	if err != nil {
		return toolError(err)
	}
	if params.Skill == "" || params.Path == "" {
		return "Error: skill and path are required", ToolStatusError
	}
	data, err := t.catalog.LoadResource(params.Skill, params.Path)
	if err != nil {
		return "Error: " + err.Error(), ToolStatusError
	}
	return string(data), ToolStatusSuccess
}
