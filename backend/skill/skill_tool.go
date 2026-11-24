package skill

// 技能工具集：list_skills / load_skill / load_skill_resource，
// 对齐 adk-go skilltoolset 的三工具设计与返回格式。

import (
	"desktop-agent/backend/tools"
	"encoding/json"
	"fmt"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// 工具描述常量：Definition 与 Description 共用。
const (
	listSkillsToolDescription        = "Lists all available skills with their names and descriptions."
	loadSkillToolDescription         = "Loads the SKILL.md instructions for a given skill."
	loadSkillResourceToolDescription = "Loads a resource file (references/, assets/, scripts/) within a skill directory."
)

// parseToolArgs 解析工具 JSON 参数中的字符串字段（严格类型）。
func parseToolArgs(args string, fields ...string) (map[string]string, error) {
	var parsed map[string]any
	if err := json.Unmarshal([]byte(args), &parsed); err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, f := range fields {
		v, ok := parsed[f]
		if !ok {
			continue
		}
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("field %q must be a string", f)
		}
		out[f] = s
	}
	return out, nil
}

// loadSkillResult 是 load_skill 的结构化返回（对齐 adk-go）。
type loadSkillResult struct {
	SkillName    string       `json:"skill_name"`
	Instructions string       `json:"instructions"`
	Frontmatter  *Frontmatter `json:"frontmatter"`
}

// LoadSkillTool 让代理按名称加载技能的指令与元数据。
type LoadSkillTool struct {
	catalog *SkillCatalog
}

// NewLoadSkillTool 创建 LoadSkillTool。
func NewLoadSkillTool(catalog *SkillCatalog) *LoadSkillTool {
	return &LoadSkillTool{catalog: catalog}
}

// Name 返回工具名称。
func (t *LoadSkillTool) Name() string { return "load_skill" }

// Description 返回工具的人类可读描述。
func (t *LoadSkillTool) Description() string { return loadSkillToolDescription }

// Definition 返回工具的 JSON schema 定义。
func (t *LoadSkillTool) Definition() openai.ChatCompletionToolUnionParam {
	return openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
		Name:        "load_skill",
		Description: openai.String(loadSkillToolDescription),
		Parameters: shared.FunctionParameters{
			"type": "object",
			"properties": map[string]any{
				"name": map[string]any{
					"type":        "string",
					"description": "The name of the skill to load.",
				},
			},
			"required": []string{"name"},
		},
	})
}

// Execute 执行 load_skill：返回技能 frontmatter 与指令正文的 JSON。
func (t *LoadSkillTool) Execute(args string) (string, tools.ToolStatus) {
	parsed, err := parseToolArgs(args, "name")
	if err != nil {
		return "Error parsing arguments: " + err.Error(), tools.ToolStatusError
	}
	if parsed["name"] == "" {
		return "Error: skill name is required", tools.ToolStatusError
	}
	fm, instructions, err := t.catalog.LoadSkill(parsed["name"])
	if err != nil {
		return "Error: " + err.Error(), tools.ToolStatusError
	}
	out, err := json.Marshal(loadSkillResult{
		SkillName:    fm.Name,
		Instructions: instructions,
		Frontmatter:  fm,
	})
	if err != nil {
		return "Error: " + err.Error(), tools.ToolStatusError
	}
	return string(out), tools.ToolStatusSuccess
}

// ListSkillsTool 列出全部可用技能（名称 + 描述，XML 格式）。
type ListSkillsTool struct {
	catalog *SkillCatalog
}

// NewListSkillsTool 创建 ListSkillsTool。
func NewListSkillsTool(catalog *SkillCatalog) *ListSkillsTool {
	return &ListSkillsTool{catalog: catalog}
}

// Name 返回工具名称。
func (t *ListSkillsTool) Name() string { return "list_skills" }

// Description 返回工具的人类可读描述。
func (t *ListSkillsTool) Description() string { return listSkillsToolDescription }

// Definition 返回工具的 JSON schema 定义。
func (t *ListSkillsTool) Definition() openai.ChatCompletionToolUnionParam {
	return openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
		Name:        "list_skills",
		Description: openai.String(listSkillsToolDescription),
		Parameters: shared.FunctionParameters{
			"type":       "object",
			"properties": map[string]any{},
		},
	})
}

// Execute 执行 list_skills：返回 available_skills XML。
func (t *ListSkillsTool) Execute(args string) (string, tools.ToolStatus) {
	xml := t.catalog.ListXML()
	if xml == "" {
		return "(no skills available)", tools.ToolStatusSuccess
	}
	return xml, tools.ToolStatusSuccess
}

// LoadSkillResourceTool 读取技能目录内的资源文件
// （references/、assets/、scripts/ 之下）。
type LoadSkillResourceTool struct {
	catalog *SkillCatalog
}

// NewLoadSkillResourceTool 创建 LoadSkillResourceTool。
func NewLoadSkillResourceTool(catalog *SkillCatalog) *LoadSkillResourceTool {
	return &LoadSkillResourceTool{catalog: catalog}
}

// Name 返回工具名称。
func (t *LoadSkillResourceTool) Name() string { return "load_skill_resource" }

// Description 返回工具的人类可读描述。
func (t *LoadSkillResourceTool) Description() string { return loadSkillResourceToolDescription }

// Definition 返回工具的 JSON schema 定义。
func (t *LoadSkillResourceTool) Definition() openai.ChatCompletionToolUnionParam {
	return openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
		Name:        "load_skill_resource",
		Description: openai.String(loadSkillResourceToolDescription),
		Parameters: shared.FunctionParameters{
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
		},
	})
}

// Execute 执行 load_skill_resource：返回资源文件内容（UTF-8 截断保护）。
func (t *LoadSkillResourceTool) Execute(args string) (string, tools.ToolStatus) {
	parsed, err := parseToolArgs(args, "skill", "path")
	if err != nil {
		return "Error parsing arguments: " + err.Error(), tools.ToolStatusError
	}
	if parsed["skill"] == "" || parsed["path"] == "" {
		return "Error: skill and path are required", tools.ToolStatusError
	}
	data, err := t.catalog.LoadResource(parsed["skill"], parsed["path"])
	if err != nil {
		return "Error: " + err.Error(), tools.ToolStatusError
	}
	return string(data), tools.ToolStatusSuccess
}
