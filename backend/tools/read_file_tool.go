package tools

// read_file 工具

import (
	"fmt"
	"os"
	"strings"

	"desktop-agent/backend/workspace"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// maxReadFileSize 是单次读取的文件大小上限：
// LLM 可被诱导读取日志/数据集等大文件，全量载入再截断会让内存峰值
// 达文件体积数倍；超限报错引导改用 bash + head/tail 分段读取。
const maxReadFileSize = 50 << 20 // 50MB

// ReadFileTool 实现文件读取工具。
type ReadFileTool struct {
	workDir string // 工作目录，用于路径安全检查
}

// readFileParams 定义 read_file 工具接收的参数。
type readFileParams struct {
	Path  string `json:"path"`  // 文件路径（相对于工作目录）
	Limit int    `json:"limit"` // 读取行数上限，0 表示不限制
}

// NewReadFileTool 创建 ReadFileTool。
func NewReadFileTool(workDir string) *ReadFileTool {
	return &ReadFileTool{workDir: workDir}
}

// readFileToolDescription 是 read_file 工具的人类可读描述，Definition 与 Description 共用。
const readFileToolDescription = "Read file contents."

// Name 返回工具名称。
func (r *ReadFileTool) Name() string {
	return "read_file"
}

// Description 返回工具的人类可读描述。
func (r *ReadFileTool) Description() string {
	return readFileToolDescription
}

// Definition 返回 OpenAI function tool 定义。
func (r *ReadFileTool) Definition() openai.ChatCompletionToolUnionParam {
	return openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
		Name:        "read_file",
		Description: openai.String(readFileToolDescription),
		Parameters: shared.FunctionParameters{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "File path relative to the workspace directory.",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Maximum number of lines to read. 0 means no limit.",
				},
			},
			"required": []string{"path"},
		},
	})
}

// Execute 解析参数并读取文件内容，返回结果字符串与执行状态。
func (r *ReadFileTool) Execute(args string) (string, ToolStatus) {
	return r.ExecuteWithOutside(args, false)
}

// ExecuteWithOutside 在给定工作区外访问许可下执行（见 WorkspacePathTool）。
func (r *ReadFileTool) ExecuteWithOutside(args string, allowOutside bool) (string, ToolStatus) {
	// 参数解析为局部变量：工具单例被并发调用，实例字段会造成数据竞争
	params, errMsg, errSt := parseToolArgs[readFileParams](args)
	if errSt == ToolStatusError {
		return errMsg, errSt
	}

	abs, err := workspace.ResolvePath(r.workDir, params.Path, allowOutside)
	if err != nil {
		return fmt.Sprintf("Error: %v", err), ToolStatusError
	}

	if st, err := os.Stat(abs); err == nil && st.Size() > maxReadFileSize {
		return fmt.Sprintf("Error: file too large (%d bytes > %d limit); use bash with head/tail to read it in chunks",
			st.Size(), maxReadFileSize), ToolStatusError
	}

	data, err := os.ReadFile(abs)
	if err != nil {
		return fmt.Sprintf("Error: %v", err), ToolStatusError
	}

	// 行尾规范化：CRLF 残留的 \r 不可见地混入 LLM 上下文，
	// 模型据此构造 edit_file 的 old_text 时极易匹配失败
	content := strings.ReplaceAll(string(data), "\r\n", "\n")
	lines := strings.Split(strings.TrimRight(content, "\n"), "\n")
	if params.Limit > 0 && params.Limit < len(lines) {
		remaining := len(lines) - params.Limit
		lines = append(lines[:params.Limit], fmt.Sprintf("... (%d more lines)", remaining))
	}
	return strings.Join(lines, "\n"), ToolStatusSuccess
}
