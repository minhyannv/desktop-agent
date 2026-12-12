package tools

// list_skills 工具：列出全部可用技能（名称 + 描述，XML 格式）。
// 技能目录与检索在 skill 包，本文件只是工具入口。

import (
	"desktop-agent/backend/skill"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// listSkillsToolDescription 是 list_skills 工具的人类可读描述，Definition 与 Description 共用。
const listSkillsToolDescription = "Lists all available skills with their names and descriptions."

// ListSkillsTool 列出全部可用技能（名称 + 描述，XML 格式）。
type ListSkillsTool struct {
	catalog *skill.SkillCatalog
}

// NewListSkillsTool 创建 ListSkillsTool。
func NewListSkillsTool(catalog *skill.SkillCatalog) *ListSkillsTool {
	return &ListSkillsTool{catalog: catalog}
}

// Name 返回工具名称。
func (t *ListSkillsTool) Name() string { return "list_skills" }

// Description 返回工具的人类可读描述。
func (t *ListSkillsTool) Description() string { return listSkillsToolDescription }

// Definition 返回工具的 JSON schema 定义。
func (t *ListSkillsTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("list_skills", listSkillsToolDescription, shared.FunctionParameters{
		"type":       "object",
		"properties": map[string]any{},
	})
}

// Execute 执行 list_skills：返回 available_skills XML。
func (t *ListSkillsTool) Execute(args string) (string, ToolStatus) {
	xml := t.catalog.ListXML()
	if xml == "" {
		return "(no skills available)", ToolStatusSuccess
	}
	return xml, ToolStatusSuccess
}
