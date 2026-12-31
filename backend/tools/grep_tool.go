package tools

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"desktop-agent/backend/textutil"
	"desktop-agent/backend/workspace"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// grep 工具的有界参数：纯 Go 扫描，不依赖外部 rg/grep 二进制，
// 所有上限同时限制文件数扫描字节、单文件大小与最终输出体积，避免大仓库撑爆内存与上下文。
const (
	grepDefaultMaxResults = 100
	grepMaxResultsLimit   = 500
	grepMaxFileBytes      = 2 << 20  // 单文件 2MB 以上跳过（多为生成物/压缩包/数据集）
	grepMaxTotalScanBytes = 64 << 20 // 单次调用累计最多读取 64MB 文本
	grepMaxOutputBytes    = 128 << 10
	grepMaxLineRunes      = 300 // 单行匹配展示最多 300 个字符（防压缩代码整行刷屏）
)

// GrepTool 实现工作区文件内容正则搜索工具。
type GrepTool struct {
	workDir workspace.Provider // 当前工作区来源，用于路径安全检查
}

type grepParams struct {
	Pattern         string `json:"pattern"`
	Path            string `json:"path"`
	Include         string `json:"include"`
	CaseInsensitive bool   `json:"case_insensitive"`
	MaxResults      int    `json:"max_results"`
}

// NewGrepTool 创建 GrepTool。
func NewGrepTool(workDir workspace.Provider) *GrepTool {
	return &GrepTool{workDir: workDir}
}

const grepToolDescription = "Search file contents with a regular expression and return matching lines as path:line:text. Symlinks, binary files, VCS directories and dependency/build directories (e.g. node_modules, vendor, dist, build, target) are skipped; large files and results are bounded."

// Name 返回工具名称。
func (g *GrepTool) Name() string { return "grep" }

// Description 返回工具的人类可读描述。
func (g *GrepTool) Description() string { return grepToolDescription }

// Definition 返回 OpenAI function tool 定义。
func (g *GrepTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("grep", grepToolDescription, shared.FunctionParameters{
		"type": "object",
		"properties": map[string]any{
			"pattern": map[string]any{
				"type":        "string",
				"description": "Regular expression to match line by line (Go RE2 syntax).",
			},
			"path": map[string]any{
				"type":        "string",
				"description": "Directory or file to search, relative to the workspace root. Omit to search the whole workspace.",
			},
			"include": map[string]any{
				"type":        "string",
				"description": "Optional glob filter for files: matched against the file name (e.g. \"*.go\"), or against the workspace-relative slash path when it contains \"/\" (e.g. \"src/**/*.ts\").",
			},
			"case_insensitive": map[string]any{
				"type":        "boolean",
				"description": "Match case-insensitively. Defaults to false.",
			},
			"max_results": map[string]any{
				"type":        "integer",
				"description": fmt.Sprintf("Maximum matching lines to return (default %d, max %d). 0 uses the default.", grepDefaultMaxResults, grepMaxResultsLimit),
			},
		},
		"required": []string{"pattern"},
	})
}

// Execute 默认只允许工作区内搜索；越界路径经 ExecuteWithOutside 按许可放行。
func (g *GrepTool) Execute(args string) (string, ToolStatus) {
	return g.ExecuteWithOutside(args, false)
}

// ExecuteWithOutside 在给定工作区外访问许可下执行（见 WorkspacePathTool）。
func (g *GrepTool) ExecuteWithOutside(args string, allowOutside bool) (string, ToolStatus) {
	params, err := parseToolArgs[grepParams](args)
	if err != nil {
		return toolError(err)
	}
	if strings.TrimSpace(params.Pattern) == "" {
		return "Error: 'pattern' is required", ToolStatusError
	}
	if params.MaxResults < 0 || params.MaxResults > grepMaxResultsLimit {
		return fmt.Sprintf("Error: 'max_results' must be between 0 and %d", grepMaxResultsLimit), ToolStatusError
	}
	maxResults := params.MaxResults
	if maxResults == 0 {
		maxResults = grepDefaultMaxResults
	}
	pattern := params.Pattern
	if params.CaseInsensitive {
		pattern = "(?i:" + pattern + ")"
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return toolError(fmt.Errorf("invalid pattern: %w", err))
	}

	root := providerDir(g.workDir)
	searchPath := strings.TrimSpace(params.Path)
	if searchPath == "" {
		searchPath = "."
	}
	abs, err := workspace.ResolvePath(root, searchPath, allowOutside)
	if err != nil {
		return toolError(err)
	}
	st, err := os.Stat(abs)
	if err != nil {
		return toolError(err)
	}

	relRoot, err := filepath.Abs(root)
	if err != nil {
		return toolError(err)
	}
	if realBase, rerr := filepath.EvalSymlinks(relRoot); rerr == nil {
		relRoot = realBase
	}

	include := strings.TrimSpace(params.Include)
	if include != "" {
		if _, err := filepath.Match(filepath.FromSlash(include), ""); err != nil {
			return toolError(fmt.Errorf("invalid include pattern: %w", err))
		}
	}

	// 输出展示用相对 root 的斜杠路径；显式允许越界访问时若文件在 root 外则退回绝对路径。
	displayPath := func(p string) string {
		if rel, ok := workspace.WorkspaceRel(relRoot, p); ok {
			return filepath.ToSlash(rel)
		}
		return filepath.ToSlash(p)
	}

	var (
		matches      []string
		outBytes     int
		scannedBytes int64
		truncated    bool
	)
	tooMany := func() bool {
		return len(matches) >= maxResults || outBytes >= grepMaxOutputBytes || scannedBytes >= grepMaxTotalScanBytes
	}

	scanFile := func(path string, explicit bool) error {
		if tooMany() {
			truncated = true
			return errGrepStop
		}
		if !explicit && include != "" && !grepIncludeMatch(include, relRoot, path) {
			return nil
		}
		f, oerr := os.Open(path)
		if oerr != nil {
			return nil // 无权限等单文件错误不中断整次搜索
		}
		defer f.Close()
		fst, serr := f.Stat()
		if serr != nil || !fst.Mode().IsRegular() {
			return nil
		}
		if fst.Size() > grepMaxFileBytes {
			return nil
		}
		data, rerr := io.ReadAll(io.LimitReader(f, grepMaxFileBytes+1))
		if rerr != nil || int64(len(data)) > grepMaxFileBytes {
			if len(data) > 0 {
				scannedBytes += int64(len(data))
			}
			return nil
		}
		scannedBytes += int64(len(data))
		if len(data) == 0 || bytes.IndexByte(data[:min(len(data), 512)], 0) >= 0 {
			return nil // 空文件或含 NUL 的二进制文件跳过
		}
		text := strings.ReplaceAll(string(data), "\r\n", "\n")
		dp := displayPath(path)
		lines := strings.Split(text, "\n")
		for i, line := range lines {
			// 文件末尾换行产生的最后一个空元素跳过，避免空正则误报尾空行。
			if i == len(lines)-1 && line == "" {
				continue
			}
			if !re.MatchString(line) {
				continue
			}
			entry := fmt.Sprintf("%s:%d:%s", dp, i+1, textutil.TruncateStr(line, grepMaxLineRunes))
			if len(matches) >= maxResults || outBytes+len(entry)+1 > grepMaxOutputBytes || scannedBytes >= grepMaxTotalScanBytes {
				truncated = true
				return errGrepStop
			}
			matches = append(matches, entry)
			outBytes += len(entry) + 1
		}
		return nil
	}

	if st.Mode().IsRegular() {
		_ = scanFile(abs, true)
	} else if st.IsDir() {
		werr := filepath.WalkDir(abs, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil {
				if d != nil && d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			// 不跟随任何符号链接（含指向工作区内的链接文件，避免重复与链接替换风险）。
			if d.Type()&fs.ModeSymlink != 0 {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				// 跳过 VCS 与依赖/构建目录（遍历根自身不跳过：显式 path 指进去照常搜索）。
				if shouldSkipWalkDir(d.Name(), p, abs) {
					return fs.SkipDir
				}
				if tooMany() {
					truncated = true
					return errGrepStop
				}
				return nil
			}
			err := scanFile(p, false)
			if err == errGrepStop {
				return errGrepStop
			}
			return nil
		})
		if werr != nil && werr != errGrepStop {
			return toolError(werr)
		}
	} else {
		return toolError(fmt.Errorf("path is neither a regular file nor a directory: %s", searchPath))
	}

	if len(matches) == 0 {
		if truncated {
			return "(no matches within scan budget; narrow path or include filter)", ToolStatusSuccess
		}
		return "(no matches)", ToolStatusSuccess
	}
	out := strings.Join(matches, "\n")
	if truncated {
		out += fmt.Sprintf("\n[结果已截断：达到 %d 条或体积/扫描预算上限，请缩小 path 或加 include 过滤]", maxResults)
	}
	return out, ToolStatusSuccess
}

var errGrepStop = fmt.Errorf("grep budget reached")

func grepIncludeMatch(pattern string, root, path string) bool {
	p := filepath.FromSlash(pattern)
	if strings.Contains(pattern, "/") {
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return false
		}
		relSlash := filepath.ToSlash(rel)
		patSlash := filepath.ToSlash(pattern)
		if strings.Contains(patSlash, "**") {
			return matchSegments(splitPatternSegments(patSlash), strings.Split(relSlash, "/"))
		}
		ok, err := filepath.Match(p, rel)
		return err == nil && ok
	}
	ok, err := filepath.Match(p, filepath.Base(path))
	return err == nil && ok
}
