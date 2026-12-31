package tools

import (
	"encoding/json"

	"desktop-agent/backend/skill"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// loadSkillToolDescription 是 load_skill 工具的人类可读描述，Definition 与 Description 共用。
const loadSkillToolDescription = "Loads the SKILL.md instructions for a given skill, including its frontmatter. Use it when a task matches an available skill; follow the loaded instructions before proceeding."

// loadSkillParams 是 load_skill 的参数。
type loadSkillParams struct {
	Name string `json:"name"`
}

// loadSkillResult 是 load_skill 的结构化返回（对齐 adk-go）。
type loadSkillResult struct {
	SkillName    string             `json:"skill_name"`
	Instructions string             `json:"instructions"`
	Frontmatter  *skill.Frontmatter `json:"frontmatter"`
}

// SkillCatalog 是技能工具依赖的最小目录面：
// *skill.SkillCatalog 与子代理受限视图都实现它。
type SkillCatalog interface {
	ListXML() string
	LoadSkill(name string) (*skill.Frontmatter, string, error)
	LoadResource(name, resourcePath string) ([]byte, error)
}

// LoadSkillTool 让代理按名称加载技能的指令与元数据。
type LoadSkillTool struct {
	catalog SkillCatalog
}

// NewLoadSkillTool 创建 LoadSkillTool。
func NewLoadSkillTool(catalog SkillCatalog) *LoadSkillTool {
	return &LoadSkillTool{catalog: catalog}
}

// Name 返回工具名称。
func (t *LoadSkillTool) Name() string { return "load_skill" }

// Description 返回工具的人类可读描述。
func (t *LoadSkillTool) Description() string { return loadSkillToolDescription }

// Definition 返回工具的 JSON schema 定义。
func (t *LoadSkillTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("load_skill", loadSkillToolDescription, shared.FunctionParameters{
		"type": "object",
		"properties": map[string]any{
			"name": map[string]any{
				"type":        "string",
				"description": "The name of the skill to load.",
			},
		},
		"required": []string{"name"},
	})
}

// Execute 执行 load_skill：返回技能 frontmatter 与指令正文的 JSON。
func (t *LoadSkillTool) Execute(args string) (string, ToolStatus) {
	params, err := parseToolArgs[loadSkillParams](args)
	if err != nil {
		return toolError(err)
	}
	if params.Name == "" {
		return "Error: skill name is required", ToolStatusError
	}
	fm, instructions, err := t.catalog.LoadSkill(params.Name)
	if err != nil {
		return "Error: " + err.Error(), ToolStatusError
	}
	out, err := json.Marshal(loadSkillResult{
		SkillName:    fm.Name,
		Instructions: instructions,
		Frontmatter:  fm,
	})
	if err != nil {
		return "Error: " + err.Error(), ToolStatusError
	}
	return string(out), ToolStatusSuccess
}
