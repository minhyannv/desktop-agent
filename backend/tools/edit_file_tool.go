package tools

// edit_file 工具

import (
	"fmt"
	"os"
	"strings"

	"desktop-agent/backend/workspace"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// EditFileTool 实现文件精确替换工具。
type EditFileTool struct {
	workDir string // 工作目录，用于路径安全检查
}

// editFileParams 定义 edit_file 工具接收的参数。
type editFileParams struct {
	Path    string `json:"path"`     // 文件路径（相对于工作目录）
	OldText string `json:"old_text"` // 待替换的原文
	NewText string `json:"new_text"` // 替换后的新文本
}

// NewEditFileTool 创建 EditFileTool。
func NewEditFileTool(workDir string) *EditFileTool {
	return &EditFileTool{workDir: workDir}
}

// editFileToolDescription 是 edit_file 工具的人类可读描述，Definition 与 Description 共用。
const editFileToolDescription = "Replace exact text in a file once."

// Name 返回工具名称。
func (e *EditFileTool) Name() string {
	return "edit_file"
}

// Description 返回工具的人类可读描述。
func (e *EditFileTool) Description() string {
	return editFileToolDescription
}

// Definition 返回 OpenAI function tool 定义。
func (e *EditFileTool) Definition() openai.ChatCompletionToolUnionParam {
	return openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
		Name:        "edit_file",
		Description: openai.String(editFileToolDescription),
		Parameters: shared.FunctionParameters{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "File path relative to the workspace directory.",
				},
				"old_text": map[string]any{
					"type":        "string",
					"description": "Exact text to find in the file. Must appear exactly once; include enough context to make it unique.",
				},
				"new_text": map[string]any{
					"type":        "string",
					"description": "Replacement text to substitute in place of old_text.",
				},
			},
			"required": []string{"path", "old_text", "new_text"},
		},
	})
}

// Execute 解析参数并执行文件编辑，返回结果字符串与执行状态。
func (e *EditFileTool) Execute(args string) (string, ToolStatus) {
	return e.ExecuteWithOutside(args, false)
}

// ExecuteWithOutside 在给定工作区外访问许可下执行（见 WorkspacePathTool）。
func (e *EditFileTool) ExecuteWithOutside(args string, allowOutside bool) (string, ToolStatus) {
	// 参数解析为局部变量：工具单例被并发调用，实例字段会造成数据竞争
	params, errMsg, errSt := parseToolArgs[editFileParams](args)
	if errSt == ToolStatusError {
		return errMsg, errSt
	}

	abs, err := workspace.ResolvePath(e.workDir, params.Path, allowOutside)
	if err != nil {
		return fmt.Sprintf("Error: %v", err), ToolStatusError
	}

	// 乐观锁基准：读取时的文件大小与修改时间，写前校验未变
	st, err := os.Stat(abs)
	if err != nil {
		return fmt.Sprintf("Error: %v", err), ToolStatusError
	}

	data, err := os.ReadFile(abs)
	if err != nil {
		return fmt.Sprintf("Error: %v", err), ToolStatusError
	}

	// 行尾统一规范化后匹配，落盘按原文件行尾还原：
	// CRLF 源文件与 \n 构造的 old_text 才能稳定命中
	raw := string(data)
	wasCRLF := strings.Contains(raw, "\r\n")
	text := strings.ReplaceAll(raw, "\r\n", "\n")
	oldText := strings.ReplaceAll(params.OldText, "\r\n", "\n")
	newText := strings.ReplaceAll(params.NewText, "\r\n", "\n")

	if strings.TrimSpace(oldText) == "" {
		return "Error: old_text must not be empty; provide the exact text to replace", ToolStatusError
	}

	switch strings.Count(text, oldText) {
	case 0:
		return fmt.Sprintf("Error: text not found in %s", params.Path), ToolStatusError
	case 1: // 唯一命中：安全替换
	default:
		return fmt.Sprintf("Error: old_text matches multiple places in %s; provide a longer excerpt to make it unique",
			params.Path), ToolStatusError
	}

	updated := strings.Replace(text, oldText, newText, 1)
	if wasCRLF {
		updated = strings.ReplaceAll(updated, "\n", "\r\n")
	}

	// 写前乐观锁校验：读取后被其他回合/进程修改时拒绝覆盖，让模型重读重试
	if st2, err := os.Stat(abs); err == nil &&
		(st2.Size() != st.Size() || !st2.ModTime().Equal(st.ModTime())) {
		return fmt.Sprintf("Error: %s changed since read; re-read and retry", params.Path), ToolStatusError
	}

	if err := writeFileAtomic(abs, []byte(updated), 0o644); err != nil {
		return fmt.Sprintf("Error: %v", err), ToolStatusError
	}

	return fmt.Sprintf("Edited %s", params.Path), ToolStatusSuccess
}
