package tools

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"desktop-agent/backend/artifact"
	"desktop-agent/backend/workspace"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// SaveArtifactTool 把产物写入当前会话的版本化产物存储：
// 支持内联文本内容（content）或读取工作区文件（path，任意二进制）两种来源。
type SaveArtifactTool struct {
	svc      *artifact.Service
	sessions SessionIDProvider
	workDir  workspace.Provider
}

// saveArtifactParams 定义 save_artifact 参数。
// Content 用指针区分「键缺失」（走 path 或报错）与「显式空串」（合法保存空文本产物）。
type saveArtifactParams struct {
	Filename string  `json:"filename"`
	Content  *string `json:"content"`
	Path     string  `json:"path"`
	Name     string  `json:"name"`
	MimeType string  `json:"mime_type"`
}

// NewSaveArtifactTool 创建绑定产物服务、会话来源与工作区的 save_artifact 工具。
func NewSaveArtifactTool(svc *artifact.Service, sessions SessionIDProvider, workDir workspace.Provider) *SaveArtifactTool {
	return &SaveArtifactTool{svc: svc, sessions: sessions, workDir: workDir}
}

// saveArtifactToolDescription 是 save_artifact 的人类可读描述，Definition 与 Description 共用。
const saveArtifactToolDescription = "Save a file artifact in the current session, either from inline text content or from a file in the workspace. " +
	"Artifacts are versioned: saving the same filename again creates a new version (starting at 0) and keeps earlier versions. " +
	"Returns the assigned version number."

// Name 返回工具名称。
func (t *SaveArtifactTool) Name() string { return "save_artifact" }

// Description 返回工具的人类可读描述。
func (t *SaveArtifactTool) Description() string { return saveArtifactToolDescription }

// Definition 返回 OpenAI function tool 定义。
func (t *SaveArtifactTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("save_artifact", saveArtifactToolDescription, shared.FunctionParameters{
		"type": "object",
		"properties": map[string]any{
			"filename": map[string]any{
				"type":        "string",
				"description": "Artifact filename used as its key within the session, e.g. \"report.md\". Reuse the same filename to create a new version.",
			},
			"content": map[string]any{
				"type":        "string",
				"description": fmt.Sprintf("Inline text content of the artifact (at most %d MB). Provide either content or path, not both.", artifact.MaxArtifactBytes>>20),
			},
			"path": map[string]any{
				"type":        "string",
				"description": fmt.Sprintf("Workspace file path to read bytes from (supports binary files, at most %d MB). Provide either content or path, not both.", artifact.MaxArtifactBytes>>20),
			},
			"name": map[string]any{
				"type":        "string",
				"description": "Optional human-readable display name. Defaults to the filename.",
			},
			"mime_type": map[string]any{
				"type":        "string",
				"description": "Optional MIME type, e.g. \"text/markdown\". Inferred from the filename extension or content when omitted.",
			},
		},
		"required": []string{"filename"},
	})
}

// Execute 在无工作区外访问许可下执行（见 WorkspacePathTool）。
func (t *SaveArtifactTool) Execute(args string) (string, ToolStatus) {
	return t.ExecuteWithOutside(args, false)
}

// ExecuteWithOutside 在给定工作区外访问许可下执行：
// 通过 path 读取工作区外文件须先获准，content 来源不受路径限制。
func (t *SaveArtifactTool) ExecuteWithOutside(args string, allowOutside bool) (string, ToolStatus) {
	params, err := parseToolArgs[saveArtifactParams](args)
	if err != nil {
		return toolError(err)
	}
	filename := strings.TrimSpace(params.Filename)
	if filename == "" {
		return "Error: 'filename' is required", ToolStatusError
	}
	path := strings.TrimSpace(params.Path)
	if params.Content != nil && path != "" {
		return "Error: provide either 'content' or 'path', not both", ToolStatusError
	}
	if params.Content == nil && path == "" {
		return "Error: one of 'content' or 'path' is required", ToolStatusError
	}
	if t.svc == nil {
		return "Error: artifact store unavailable", ToolStatusError
	}
	info, err := artifactInfo(t.sessions)
	if err != nil {
		return toolError(err)
	}

	var data []byte
	if path != "" {
		abs, rerr := workspace.ResolvePath(providerDir(t.workDir), path, allowOutside)
		if rerr != nil {
			return toolError(rerr)
		}
		content, oversized, isDir, rerr := readArtifactSourceFile(abs, artifact.MaxArtifactBytes)
		if rerr != nil {
			return toolError(rerr)
		}
		if isDir {
			return fmt.Sprintf("Error: %q is a directory, not a file", path), ToolStatusError
		}
		if oversized {
			return fmt.Sprintf("Error: file %q exceeds %d MB", path, artifact.MaxArtifactBytes>>20), ToolStatusError
		}
		data = content
	} else {
		data = []byte(*params.Content)
	}

	version, err := t.svc.SaveArtifact(context.Background(), info, filename, &artifact.Artifact{
		Data:     data,
		MimeType: strings.TrimSpace(params.MimeType),
		Name:     strings.TrimSpace(params.Name),
	})
	if err != nil {
		return toolError(err)
	}
	if path != "" {
		return fmt.Sprintf("Saved artifact %q as version %d (%d bytes from %s)", filename, version, len(data), path), ToolStatusSuccess
	}
	return fmt.Sprintf("Saved artifact %q as version %d (%d bytes)", filename, version, len(data)), ToolStatusSuccess
}

// readArtifactSourceFile 有界读取产物源文件：先 Stat 拒绝目录与超限文件，
// 再按 limit+1 读取兜底防止 Stat 后文件继续增长造成 OOM。
func readArtifactSourceFile(path string, limit int64) (data []byte, oversized, isDir bool, err error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, false, false, err
	}
	if info.IsDir() {
		return nil, false, true, nil
	}
	if info.Size() > limit {
		return nil, true, false, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false, false, err
	}
	defer f.Close()
	data, err = io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, false, false, err
	}
	if int64(len(data)) > limit {
		return nil, true, false, nil
	}
	return data, false, false, nil
}
