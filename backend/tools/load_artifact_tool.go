package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"desktop-agent/backend/artifact"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// LoadArtifactTool 读取当前会话中已保存产物的最新或指定版本（产物只存放在配置目录下）。
type LoadArtifactTool struct {
	svc      *artifact.Service
	sessions SessionIDProvider
}

// loadArtifactParams 定义 load_artifact 参数。
// Version 用指针区分「未传」（读取最新版）与「显式 0」（读取首版）。
type loadArtifactParams struct {
	Filename string `json:"filename"`
	Version  *int   `json:"version"`
}

// NewLoadArtifactTool 创建绑定产物服务与会话来源的 load_artifact 工具。
func NewLoadArtifactTool(svc *artifact.Service, sessions SessionIDProvider) *LoadArtifactTool {
	return &LoadArtifactTool{svc: svc, sessions: sessions}
}

// loadArtifactToolDescription 是 load_artifact 的人类可读描述，Definition 与 Description 共用。
const loadArtifactToolDescription = "Load a saved artifact from the current session as text. " +
	"Omit version to load the latest version, or pass a 0-based version number to load that exact version."

// Name 返回工具名称。
func (t *LoadArtifactTool) Name() string { return "load_artifact" }

// Description 返回工具的人类可读描述。
func (t *LoadArtifactTool) Description() string { return loadArtifactToolDescription }

// Definition 返回 OpenAI function tool 定义。
func (t *LoadArtifactTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("load_artifact", loadArtifactToolDescription, shared.FunctionParameters{
		"type": "object",
		"properties": map[string]any{
			"filename": map[string]any{
				"type":        "string",
				"description": "Artifact filename to load.",
			},
			"version": map[string]any{
				"type":        "integer",
				"description": "Optional 0-based version number. Omit to load the latest version.",
			},
		},
		"required": []string{"filename"},
	})
}

// Execute 解析参数并读取指定（或最新）版本产物。
func (t *LoadArtifactTool) Execute(args string) (string, ToolStatus) {
	params, err := parseToolArgs[loadArtifactParams](args)
	if err != nil {
		return toolError(err)
	}
	filename := strings.TrimSpace(params.Filename)
	if filename == "" {
		return "Error: 'filename' is required", ToolStatusError
	}
	if params.Version != nil && *params.Version < 0 {
		return "Error: 'version' must be >= 0", ToolStatusError
	}
	if t.svc == nil {
		return "Error: artifact store unavailable", ToolStatusError
	}
	info, err := artifactInfo(t.sessions)
	if err != nil {
		return toolError(err)
	}
	a, err := t.svc.LoadArtifact(context.Background(), info, filename, params.Version)
	if err != nil {
		if errors.Is(err, artifact.ErrNotFound) {
			return fmt.Sprintf("Error: artifact %q not found", filename), ToolStatusError
		}
		return toolError(err)
	}
	if !isTextArtifact(a.MimeType, a.Data) {
		return fmt.Sprintf("Artifact %q version %d is binary (%s, %d bytes) and cannot be returned as text.",
			filename, a.Version, a.MimeType, len(a.Data)), ToolStatusSuccess
	}
	meta := fmt.Sprintf("%s, %d bytes", a.MimeType, len(a.Data))
	if strings.TrimSpace(a.Name) != "" && a.Name != filename {
		meta = fmt.Sprintf("%q, %s", a.Name, meta)
	}
	return fmt.Sprintf("Artifact %q version %d (%s)\n\n%s", filename, a.Version, meta, string(a.Data)), ToolStatusSuccess
}

// isTextArtifact 判断产物是否可作为文本返回：MIME 属文本类且内容为合法 UTF-8。
func isTextArtifact(mimeType string, data []byte) bool {
	if !isTextMimeType(mimeType) || !utf8.Valid(data) {
		return false
	}
	return true
}

// isTextMimeType 判断 MIME 类型是否文本类（忽略参数段）。
func isTextMimeType(mimeType string) bool {
	base := strings.ToLower(strings.TrimSpace(strings.SplitN(mimeType, ";", 2)[0]))
	if strings.HasPrefix(base, "text/") {
		return true
	}
	switch base {
	case "application/json", "application/jsonl", "application/xml", "application/yaml",
		"application/x-yaml", "image/svg+xml", "application/javascript":
		return true
	}
	return false
}
