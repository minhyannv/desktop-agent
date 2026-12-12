package tools

// load_skill_resource 工具：读取技能目录内的资源文件
// （references/、assets/、scripts/ 之下）。
// 技能目录与检索在 skill 包，本文件只是工具入口。

import (
	"desktop-agent/backend/skill"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// loadSkillResourceToolDescription 是 load_skill_resource 工具的人类可读描述，
// Definition 与 Description 共用。
const loadSkillResourceToolDescription = "Loads a resource file (references/, assets/, scripts/) within a skill directory."

// loadSkillResourceParams 是 load_skill_resource 的参数。
type loadSkillResourceParams struct {
	Skill string `json:"skill"`
	Path  string `json:"path"`
}

// LoadSkillResourceTool 读取技能目录内的资源文件
// （references/、assets/、scripts/ 之下）。
type LoadSkillResourceTool struct {
	catalog *skill.SkillCatalog
}

// NewLoadSkillResourceTool 创建 LoadSkillResourceTool。
func NewLoadSkillResourceTool(catalog *skill.SkillCatalog) *LoadSkillResourceTool {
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
	params, errMsg, errSt := parseToolArgs[loadSkillResourceParams](args)
	if errSt != ToolStatusSuccess {
		return errMsg, errSt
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
