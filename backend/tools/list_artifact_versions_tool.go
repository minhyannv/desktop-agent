package tools

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"desktop-agent/backend/artifact"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// ListArtifactVersionsTool 列出一个产物的全部版本号。
type ListArtifactVersionsTool struct {
	svc      *artifact.Service
	sessions SessionIDProvider
}

// listArtifactVersionsParams 定义 list_artifact_versions 参数。
type listArtifactVersionsParams struct {
	Filename string `json:"filename"`
}

// NewListArtifactVersionsTool 创建绑定产物服务与会话来源的 list_artifact_versions 工具。
func NewListArtifactVersionsTool(svc *artifact.Service, sessions SessionIDProvider) *ListArtifactVersionsTool {
	return &ListArtifactVersionsTool{svc: svc, sessions: sessions}
}

// listArtifactVersionsToolDescription 是 list_artifact_versions 的人类可读描述，Definition 与 Description 共用。
const listArtifactVersionsToolDescription = "List all saved versions of an artifact in the current session, in ascending order."

// Name 返回工具名称。
func (t *ListArtifactVersionsTool) Name() string { return "list_artifact_versions" }

// Description 返回工具的人类可读描述。
func (t *ListArtifactVersionsTool) Description() string { return listArtifactVersionsToolDescription }

// Definition 返回 OpenAI function tool 定义。
func (t *ListArtifactVersionsTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("list_artifact_versions", listArtifactVersionsToolDescription, shared.FunctionParameters{
		"type": "object",
		"properties": map[string]any{
			"filename": map[string]any{
				"type":        "string",
				"description": "Artifact filename to list versions for.",
			},
		},
		"required": []string{"filename"},
	})
}

// Execute 解析参数并列出产物版本号。
func (t *ListArtifactVersionsTool) Execute(args string) (string, ToolStatus) {
	params, err := parseToolArgs[listArtifactVersionsParams](args)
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
	versions, err := t.svc.ListVersions(context.Background(), info, filename)
	if err != nil {
		if errors.Is(err, artifact.ErrNotFound) {
			return fmt.Sprintf("Error: artifact %q not found", filename), ToolStatusError
		}
		return toolError(err)
	}
	parts := make([]string, len(versions))
	for i, v := range versions {
		parts[i] = strconv.Itoa(v)
	}
	return fmt.Sprintf("%s versions: %s", filename, strings.Join(parts, ", ")), ToolStatusSuccess
}
