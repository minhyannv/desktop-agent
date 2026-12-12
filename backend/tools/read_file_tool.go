package tools

// read_file 工具

import (
	"fmt"
	"io"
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
	return functionTool("read_file", readFileToolDescription, shared.FunctionParameters{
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
	})
}

// readFileBytesWithInfo 与 readFileBytes 相同（单 fd 读取 + 体积上限），
// 额外返回读取时的文件信息，供 edit_file 作为写前乐观锁基准，从而在两处
// 都避免「os.Stat → os.ReadFile」两步访问同一路径的 TOCTOU。
func readFileBytesWithInfo(abs string, limit int64, swapAfterStat func()) ([]byte, os.FileInfo, error) {
	f, err := os.Open(abs)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if st.Size() > limit {
		return nil, nil, fmt.Errorf("file too large (%d bytes > %d limit); read a smaller part of the file",
			st.Size(), limit)
	}
	if swapAfterStat != nil {
		swapAfterStat()
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(data)) > limit {
		return nil, nil, fmt.Errorf("file too large (>%d limit); read a smaller part of the file", limit)
	}
	return data, st, nil
}

// readFileBytes 读取文件全文并施加体积上限。
// 关键：只 Open 一次，Stat 与 Read 都走同一个打开的文件句柄（fd），而不是
// 「os.Stat(path) → os.ReadFile(path)」两步——后者在两步之间路径若被替换
// （符号链接改指、rename 换 inode），检查的是小文件、读的却是另一个文件。
// fd 一旦打开就绑定当时那个 inode，后续路径怎么变都不影响读取对象。
// 读取用 LimitReader 卡在 limit+1 字节：即使 Stat 之后文件内容真的变大，
// 也只多读 1 字节即可判定超限，不会把整个大文件载入内存。
// limit 是字节上限；swapAfterStat 仅供测试在 Stat 与读取之间替换路径，复现 TOCTOU；生产恒 nil。
func readFileBytes(abs string, limit int64, swapAfterStat func()) ([]byte, error) {
	data, _, err := readFileBytesWithInfo(abs, limit, swapAfterStat)
	return data, err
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
	// schema 声明 path 必填：空串会被解析成工作区目录本身，
	// 读取目录只报晦涩的 OS 错误，必须在解析层显式拒绝。
	if strings.TrimSpace(params.Path) == "" {
		return "Error: 'path' is required", ToolStatusError
	}
	// 描述声明「0 表示不限制」：负数不在声明语义内，拒绝而非静默当作不限。
	if params.Limit < 0 {
		return "Error: 'limit' must be >= 0", ToolStatusError
	}

	abs, err := workspace.ResolvePath(r.workDir, params.Path, allowOutside)
	if err != nil {
		return toolError(err)
	}

	data, err := readFileBytes(abs, maxReadFileSize, nil)
	if err != nil {
		return toolError(err)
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
