package tools

// write_file 工具

import (
	"fmt"
	"os"
	"path/filepath"

	"desktop-agent/backend/workspace"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// WriteFileTool 实现文件写入工具。
type WriteFileTool struct {
	workDir string // 工作目录，用于路径安全检查
}

// writeFileParams 定义 write_file 工具接收的参数。
type writeFileParams struct {
	Path    string `json:"path"`    // 文件路径（相对于工作目录）
	Content string `json:"content"` // 写入内容
}

// NewWriteFileTool 创建 WriteFileTool。
func NewWriteFileTool(workDir string) *WriteFileTool {
	return &WriteFileTool{workDir: workDir}
}

// writeFileToolDescription 是 write_file 工具的人类可读描述，Definition 与 Description 共用。
const writeFileToolDescription = "Write content to a file."

// Name 返回工具名称。
func (w *WriteFileTool) Name() string {
	return "write_file"
}

// Description 返回工具的人类可读描述。
func (w *WriteFileTool) Description() string {
	return writeFileToolDescription
}

// Definition 返回 OpenAI function tool 定义。
func (w *WriteFileTool) Definition() openai.ChatCompletionToolUnionParam {
	return openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
		Name:        "write_file",
		Description: openai.String(writeFileToolDescription),
		Parameters: shared.FunctionParameters{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "File path relative to the workspace directory.",
				},
				"content": map[string]any{
					"type":        "string",
					"description": "Content to write to the file.",
				},
			},
			"required": []string{"path", "content"},
		},
	})
}

// Execute 解析参数并写入文件，返回结果字符串与执行状态。
func (w *WriteFileTool) Execute(args string) (string, ToolStatus) {
	return w.ExecuteWithOutside(args, false)
}

// ExecuteWithOutside 在给定工作区外访问许可下执行（见 WorkspacePathTool）。
func (w *WriteFileTool) ExecuteWithOutside(args string, allowOutside bool) (string, ToolStatus) {
	// 参数解析为局部变量：工具单例被并发调用，实例字段会造成数据竞争
	params, errMsg, errSt := parseToolArgs[writeFileParams](args)
	if errSt == ToolStatusError {
		return errMsg, errSt
	}

	abs, err := workspace.ResolvePath(w.workDir, params.Path, allowOutside)
	if err != nil {
		return fmt.Sprintf("Error: %v", err), ToolStatusError
	}

	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return fmt.Sprintf("Error: %v", err), ToolStatusError
	}

	if err := writeFileAtomic(abs, []byte(params.Content), 0o644); err != nil {
		return fmt.Sprintf("Error: %v", err), ToolStatusError
	}

	return fmt.Sprintf("Wrote %d bytes to %s", len(params.Content), params.Path), ToolStatusSuccess
}
