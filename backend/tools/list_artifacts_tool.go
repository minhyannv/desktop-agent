package tools

import (
	"context"
	"strings"

	"desktop-agent/backend/artifact"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// ListArtifactsTool 列出当前会话中全部产物文件名。
type ListArtifactsTool struct {
	svc      *artifact.Service
	sessions SessionIDProvider
}

// NewListArtifactsTool 创建绑定产物服务与会话来源的 list_artifacts 工具。
func NewListArtifactsTool(svc *artifact.Service, sessions SessionIDProvider) *ListArtifactsTool {
	return &ListArtifactsTool{svc: svc, sessions: sessions}
}

// listArtifactsToolDescription 是 list_artifacts 的人类可读描述，Definition 与 Description 共用。
const listArtifactsToolDescription = "List all artifact filenames saved in the current session."

// Name 返回工具名称。
func (t *ListArtifactsTool) Name() string { return "list_artifacts" }

// Description 返回工具的人类可读描述。
func (t *ListArtifactsTool) Description() string { return listArtifactsToolDescription }

// Definition 返回 OpenAI function tool 定义。
func (t *ListArtifactsTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("list_artifacts", listArtifactsToolDescription, shared.FunctionParameters{
		"type":       "object",
		"properties": map[string]any{},
	})
}

// Execute 列出当前会话的产物文件名（每行一个，按字典序）。
func (t *ListArtifactsTool) Execute(args string) (string, ToolStatus) {
	if t.svc == nil {
		return "Error: artifact store unavailable", ToolStatusError
	}
	info, err := artifactInfo(t.sessions)
	if err != nil {
		return toolError(err)
	}
	keys, err := t.svc.ListArtifactKeys(context.Background(), info)
	if err != nil {
		return toolError(err)
	}
	if len(keys) == 0 {
		return "No artifacts in this session.", ToolStatusSuccess
	}
	return strings.Join(keys, "\n"), ToolStatusSuccess
}
