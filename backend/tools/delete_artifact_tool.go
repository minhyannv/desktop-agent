package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"desktop-agent/backend/artifact"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// DeleteArtifactTool 删除当前会话中指定产物的全部版本（不可恢复）。
type DeleteArtifactTool struct {
	svc      *artifact.Service
	sessions SessionIDProvider
}

// deleteArtifactParams 定义 delete_artifact 参数。
type deleteArtifactParams struct {
	Filename string `json:"filename"`
}

// NewDeleteArtifactTool 创建绑定产物服务与会话来源的 delete_artifact 工具。
func NewDeleteArtifactTool(svc *artifact.Service, sessions SessionIDProvider) *DeleteArtifactTool {
	return &DeleteArtifactTool{svc: svc, sessions: sessions}
}

// deleteArtifactToolDescription 是 delete_artifact 的人类可读描述，Definition 与 Description 共用。
const deleteArtifactToolDescription = "Delete an artifact and all of its saved versions from the current session. " +
	"This cannot be undone; saving the same filename again restarts at version 0."

// Name 返回工具名称。
func (t *DeleteArtifactTool) Name() string { return "delete_artifact" }

// Description 返回工具的人类可读描述。
func (t *DeleteArtifactTool) Description() string { return deleteArtifactToolDescription }

// Definition 返回 OpenAI function tool 定义。
func (t *DeleteArtifactTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("delete_artifact", deleteArtifactToolDescription, shared.FunctionParameters{
		"type": "object",
		"properties": map[string]any{
			"filename": map[string]any{
				"type":        "string",
				"description": "Artifact filename to delete, including all of its versions.",
			},
		},
		"required": []string{"filename"},
	})
}

// Execute 解析参数并删除产物全部版本。
func (t *DeleteArtifactTool) Execute(args string) (string, ToolStatus) {
	params, err := parseToolArgs[deleteArtifactParams](args)
	if err != nil {
		return toolError(err)
	}
	filename := strings.TrimSpace(params.Filename)
	if filename == "" {
		return "Error: 'filename' is required", ToolStatusError
	}
	if t.svc == nil {
		return "Error: artifact store unavailable", ToolStatusError
	}
	info, err := artifactInfo(t.sessions)
	if err != nil {
		return toolError(err)
	}
	ctx := context.Background()
	versions, err := t.svc.ListVersions(ctx, info, filename)
	if err != nil {
		if errors.Is(err, artifact.ErrNotFound) {
			return fmt.Sprintf("Error: artifact %q not found", filename), ToolStatusError
		}
		return toolError(err)
	}
	if err := t.svc.DeleteArtifact(ctx, info, filename); err != nil {
		return toolError(err)
	}
	return fmt.Sprintf("Deleted artifact %q (%d versions)", filename, len(versions)), ToolStatusSuccess
}
