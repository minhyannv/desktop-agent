package tools

import (
	"fmt"
	"os"
	"strings"
	"sync"

	"desktop-agent/backend/workspace"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// editFileLocks 串行化进程内针对同一路径的 read→check→write，避免并行工具调用互相覆盖。
var editFileLocks sync.Map // map[string]*sync.Mutex

func lockEditPath(path string) func() {
	v, _ := editFileLocks.LoadOrStore(path, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// EditFileTool 实现文件精确替换工具。
type EditFileTool struct {
	workDir workspace.Provider // 当前工作区来源，用于路径安全检查
}

// editFileParams 定义 edit_file 工具接收的参数。
type editFileParams struct {
	Path    string `json:"path"`     // 文件路径（相对于工作目录）
	OldText string `json:"old_text"` // 待替换的原文
	NewText string `json:"new_text"` // 替换后的新文本
}

// NewEditFileTool 创建 EditFileTool。
func NewEditFileTool(workDir workspace.Provider) *EditFileTool {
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
	return functionTool("edit_file", editFileToolDescription, shared.FunctionParameters{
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
	})
}

// Execute 解析参数并执行文件编辑，返回结果字符串与执行状态。
func (e *EditFileTool) Execute(args string) (string, ToolStatus) {
	return e.ExecuteWithOutside(args, false)
}

// ExecuteWithOutside 在给定工作区外访问许可下执行（见 WorkspacePathTool）。
func (e *EditFileTool) ExecuteWithOutside(args string, allowOutside bool) (string, ToolStatus) {
	// 参数解析为局部变量：工具单例被并发调用，实例字段会造成数据竞争。
	params, err := parseToolArgs[editFileParams](args)
	if err != nil {
		return toolError(err)
	}

	abs, err := workspace.ResolvePath(providerDir(e.workDir), params.Path, allowOutside)
	if err != nil {
		return toolError(err)
	}
	unlock := lockEditPath(abs)
	defer unlock()

	// 读取内容与乐观锁基准（大小/修改时间）来自同一次打开的文件句柄：
	// 避免「os.Stat → os.ReadFile」两步之间路径被替换的 TOCTOU，
	// 并复用 read_file 的 50MB 体积上限，防止大文件整块入内存。
	data, st, err := readFileBytesWithInfo(abs, maxReadFileSize, nil)
	if err != nil {
		return toolError(err)
	}

	// 仅把 CRLF 规范化用于匹配，再按匹配位置直接拼回原始字节：
	// 未被替换的行保持原换行符，混合换行文件不会被整文件改写。
	raw := string(data)
	text, rawPos := normalizeCRLFWithPositions(raw)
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

	idx := strings.Index(text, oldText)
	rawStart, rawEnd := rawPos[idx], rawPos[idx+len(oldText)]
	segment := raw[rawStart:rawEnd]
	eol := "\n"
	if strings.Contains(segment, "\r\n") || (!strings.Contains(segment, "\n") && strings.Contains(raw, "\r\n")) {
		eol = "\r\n"
	}
	if eol == "\r\n" {
		newText = strings.ReplaceAll(newText, "\n", "\r\n")
	}
	updated := raw[:rawStart] + newText + raw[rawEnd:]

	// 写前乐观锁校验：读取后被其他回合/进程修改时拒绝覆盖，让模型重读重试。
	// Stat 失败（文件被删除/不可访问）显式拒绝，避免静默跳过校验后重建文件。
	st2, err := os.Stat(abs)
	if err != nil {
		return fmt.Sprintf("Error: %s unavailable before write; re-read and retry", params.Path), ToolStatusError
	}
	if st2.Size() != st.Size() || !st2.ModTime().Equal(st.ModTime()) {
		return fmt.Sprintf("Error: %s changed since read; re-read and retry", params.Path), ToolStatusError
	}

	if err := writeFileAtomic(abs, []byte(updated), 0o644); err != nil {
		return toolError(err)
	}
	return fmt.Sprintf("Edited %s", params.Path), ToolStatusSuccess
}

// normalizeCRLFWithPositions 返回 CRLF→LF 后的文本，以及每个规范化字节边界在原始
// 字符串中的字节偏移（长度 len(text)+1），用于把匹配区间精确映射回原文。
func normalizeCRLFWithPositions(raw string) (string, []int) {
	var b strings.Builder
	b.Grow(len(raw))
	pos := make([]int, 0, len(raw)+1)
	for i := 0; i < len(raw); {
		pos = append(pos, i)
		if raw[i] == '\r' && i+1 < len(raw) && raw[i+1] == '\n' {
			b.WriteByte('\n')
			i += 2
			continue
		}
		b.WriteByte(raw[i])
		i++
	}
	pos = append(pos, len(raw))
	return b.String(), pos
}
