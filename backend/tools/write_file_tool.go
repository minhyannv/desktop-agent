package tools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"desktop-agent/backend/changes"
	"desktop-agent/backend/workspace"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// maxTrackedBeforeBytes 是写入前旧文件做变更备份的内存上限。
// 超过上限的旧文件不做整读备份与差异记录，避免超大文件耗尽内存/磁盘；
// 跳过记录而不是截断备份，保证不会生成错误的回滚点。
const maxTrackedBeforeBytes = 1 << 20 // 1 MiB

// WriteFileTool 实现文件写入工具。
type WriteFileTool struct {
	workDir workspace.Provider // 当前工作区来源，用于路径安全检查
	tracker *changes.Tracker   // 可选：记录文件变更用于审阅与回滚
	session func() string      // 可选：当前会话 ID（每次执行时读取，支持会话切换）
}

// writeFileParams 定义 write_file 工具接收的参数。
// Content 用指针区分「键缺失」与「显式空串」：schema 声明 content 必填，
// 但空文件是合法写入内容，只有漏传才报错。
type writeFileParams struct {
	Path    string  `json:"path"`    // 文件路径（相对于工作目录）
	Content *string `json:"content"` // 写入内容
}

// NewWriteFileTool 创建 WriteFileTool。
func NewWriteFileTool(workDir workspace.Provider) *WriteFileTool {
	return &WriteFileTool{workDir: workDir}
}

// SetTracker 注入文件变更跟踪器（装配根在注册工具后调用）。
func (w *WriteFileTool) SetTracker(t *changes.Tracker) { w.tracker = t }

// SetSessionProvider 注入当前会话 ID 读取函数，变更记录按会话隔离。
func (w *WriteFileTool) SetSessionProvider(fn func() string) { w.session = fn }

func (w *WriteFileTool) sessionID() string {
	if w.session == nil {
		return ""
	}
	return w.session()
}

// writeFileToolDescription 是 write_file 工具的人类可读描述，Definition 与 Description 共用。
const writeFileToolDescription = "Write content to a file, overwriting it if it already exists. Parent directories are created as needed."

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
	return functionTool("write_file", writeFileToolDescription, shared.FunctionParameters{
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
	})
}

// Execute 解析参数并写入文件，返回结果字符串与执行状态。
func (w *WriteFileTool) Execute(args string) (string, ToolStatus) {
	return w.ExecuteWithOutside(args, false)
}

// ExecuteWithOutside 在给定工作区外访问许可下执行（见 WorkspacePathTool）。
func (w *WriteFileTool) ExecuteWithOutside(args string, allowOutside bool) (string, ToolStatus) {
	// 参数解析为局部变量：工具单例被并发调用，实例字段会造成数据竞争。
	params, err := parseToolArgs[writeFileParams](args)
	if err != nil {
		return toolError(err)
	}
	// schema 声明 path/content 必填：漏传 content 时零值空串会把既有文件
	// 静默覆盖成空文件；漏传 path 会把工作区目录当目标报晦涩的 OS 错误。
	// 两者都必须在解析层显式拒绝；content 的显式空串（建空文件）仍放行。
	if strings.TrimSpace(params.Path) == "" {
		return "Error: 'path' is required", ToolStatusError
	}
	if params.Content == nil {
		return "Error: 'content' is required", ToolStatusError
	}
	content := *params.Content

	abs, err := workspace.ResolvePath(providerDir(w.workDir), params.Path, allowOutside)
	if err != nil {
		return toolError(err)
	}

	before, beforeExists := []byte(nil), false
	trackChange := true
	if info, serr := os.Stat(abs); serr == nil {
		switch {
		case info.Size() > maxTrackedBeforeBytes:
			trackChange = false // 旧文件过大：跳过备份记录，不整读入内存
		default:
			data, rerr := os.ReadFile(abs)
			if rerr != nil {
				trackChange = false // 读不到旧内容时不能记录为新建，否则回滚会误删
			} else {
				before, beforeExists = data, true
			}
		}
	} else if !errors.Is(serr, os.ErrNotExist) {
		trackChange = false
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return toolError(err)
	}

	if err := writeFileAtomic(abs, []byte(content), 0o644); err != nil {
		return toolError(err)
	}
	if w.tracker != nil && trackChange {
		rel := params.Path
		if root := providerDir(w.workDir); root != "" {
			if r, err := filepath.Rel(root, abs); err == nil {
				rel = filepath.ToSlash(r)
			}
		}
		w.tracker.RecordForSession(w.sessionID(), abs, rel, "write", before, beforeExists, []byte(content))
	}

	return fmt.Sprintf("Wrote %d bytes to %s", len(content), params.Path), ToolStatusSuccess
}
