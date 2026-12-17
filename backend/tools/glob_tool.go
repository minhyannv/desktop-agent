package tools

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"

	"desktop-agent/backend/workspace"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// glob 结果必须限流：大仓库里 **/*.js 可命中几十万路径，
// 一次性拼进返回字符串会撑爆内存与 LLM 上下文。
const (
	globMaxResults    = 2000
	globMaxOutputSize = 256 << 10 // 结果拼接后的字节上限
)

// GlobTool 实现文件模式匹配工具。
type GlobTool struct {
	workDir workspace.Provider // 当前工作区来源，用于路径安全检查
}

// globParams 定义 glob 工具接收的参数。
type globParams struct {
	Pattern string `json:"pattern"` // glob 匹配模式
}

// NewGlobTool 创建 GlobTool。
func NewGlobTool(workDir workspace.Provider) *GlobTool {
	return &GlobTool{workDir: workDir}
}

// globToolDescription 是 glob 工具的人类可读描述，Definition 与 Description 共用。
const globToolDescription = "Find files matching a glob pattern. Patterns are relative to the workspace root; at most 2000 matches are returned."

// Name 返回工具名称。
func (g *GlobTool) Name() string {
	return "glob"
}

// Description 返回工具的人类可读描述。
func (g *GlobTool) Description() string {
	return globToolDescription
}

// Definition 返回 OpenAI function tool 定义。
func (g *GlobTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("glob", globToolDescription, shared.FunctionParameters{
		"type": "object",
		"properties": map[string]any{
			"pattern": map[string]any{
				"type":        "string",
				"description": "Glob pattern to match files, e.g. \"**/*.go\" (recursive) or \"src/*.ts\".",
			},
		},
		"required": []string{"pattern"},
	})
}

// Execute 解析参数并执行 glob 匹配，返回结果字符串与执行状态。
func (g *GlobTool) Execute(args string) (string, ToolStatus) {
	// 参数解析为局部变量：工具单例被并发调用，实例字段会造成数据竞争。
	params, errMsg, errSt := parseToolArgs[globParams](args)
	if errSt == ToolStatusError {
		return errMsg, errSt
	}
	// schema 声明 pattern 必填：空模式会匹配到工作区根自身，
	// 成功返回一行无意义的 "."，必须显式报错。
	if strings.TrimSpace(params.Pattern) == "" {
		return "Error: 'pattern' is required", ToolStatusError
	}

	results, truncated, err := globWorkspace(providerDir(g.workDir), params.Pattern)
	if err != nil {
		return toolError(err)
	}

	if len(results) == 0 {
		return "(no matches)", ToolStatusSuccess
	}
	out := strings.Join(results, "\n")
	if truncated {
		out += fmt.Sprintf("\n[结果已截断：最多 %d 条 / %d 字节，请缩小匹配模式]",
			globMaxResults, globMaxOutputSize)
	}
	return out, ToolStatusSuccess
}

// globWorkspace 在工作区内匹配 glob 模式，返回相对路径列表。
// 含 ** 的模式用目录遍历实现（filepath.Glob 不支持 **，连续两个 *
// 会静默退化成单层匹配）；普通模式保持 filepath.Glob 行为。
func globWorkspace(workDir, pattern string) ([]string, bool, error) {
	pattern = filepath.ToSlash(pattern)
	if strings.Contains(pattern, "**") {
		results, err := globRecursive(workDir, pattern)
		if err != nil {
			return nil, false, err
		}
		limited, truncated := limitGlobResults(results)
		return limited, truncated, nil
	}
	matches, err := filepath.Glob(filepath.Join(workDir, filepath.FromSlash(pattern)))
	if err != nil {
		return nil, false, err
	}
	// 物理校验：filepath.Glob 遍历目录时会跟随目录链接（符号链接 / Windows junction），
	// 工作区内一个指向外部目录的链接即可枚举外部目录的文件名；词法上的
	// WorkspaceRel 看不出来，必须逐段检查父目录路径上是否有链接。链接条目本身不检查
	// —— 与 ** 分支（WalkDir 报告链接条目但不跟随）的结果口径一致。
	// 按父目录缓存：同一目录下的多处匹配只检查一次。
	var results []string
	dirInside := make(map[string]bool)
	for _, m := range matches {
		// 模式含 .. 等逃逸段时结果可能落在工作区外，统一按口径过滤。
		// 不用 HasPrefix(rel, "..")，避免误杀 "..config" 这类合法文件名。
		rel, ok := workspace.WorkspaceRel(workDir, m)
		if !ok {
			continue
		}
		parent := filepath.Dir(m)
		inside, seen := dirInside[parent]
		if !seen {
			inside = !workspace.HasLinkComponent(workDir, parent)
			dirInside[parent] = inside
		}
		if !inside {
			continue
		}
		results = append(results, rel)
	}
	limited, truncated := limitGlobResults(results)
	return limited, truncated, nil
}

// limitGlobResults 同时限制条数与拼接后的总字节数，返回是否发生截断。
func limitGlobResults(results []string) ([]string, bool) {
	truncated := false
	if len(results) > globMaxResults {
		results = results[:globMaxResults]
		truncated = true
	}
	total := 0
	for i, rel := range results {
		total += len(rel) + 1 // 拼接时的换行
		if total > globMaxOutputSize {
			results = results[:i]
			truncated = true
			break
		}
	}
	return results, truncated
}

// globRecursive 用 WalkDir 实现 ** 模式：** 匹配任意深度目录段，
// 其余段语义与 filepath.Match 一致（* 不跨分隔符）。
func globRecursive(workDir, pattern string) ([]string, error) {
	patSegs := splitPatternSegments(pattern)
	var results []string
	err := filepath.WalkDir(workDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // 无法访问的子目录跳过，不影响其余结果
		}
		rel, rerr := filepath.Rel(workDir, p)
		if rerr != nil || rel == "." {
			return nil
		}
		if matchSegments(patSegs, strings.Split(filepath.ToSlash(rel), "/")) {
			results = append(results, rel)
		}
		return nil
	})
	sort.Strings(results)
	return results, err
}

// splitPatternSegments 按分隔符切分模式并过滤 "." 与空段：
// "./**/*.go" 的 "." 段会与实际路径段（如 "src"）恒不匹配，静默返回空。
// 过滤后含 ** 与不含 ** 两个分支对 ./ 前缀口径一致
// （普通分支 filepath.Join 先 Clean，天然吃掉 "./"）。
func splitPatternSegments(pattern string) []string {
	segs := make([]string, 0, strings.Count(pattern, "/")+1)
	for _, seg := range strings.Split(pattern, "/") {
		if seg != "" && seg != "." {
			segs = append(segs, seg)
		}
	}
	return segs
}

// matchSegments 按路径段匹配：** 匹配零个或多个段，其余段用 filepath.Match。
func matchSegments(pat, name []string) bool {
	if len(pat) == 0 {
		return len(name) == 0
	}
	if pat[0] == "**" {
		for skip := 0; skip <= len(name); skip++ {
			if matchSegments(pat[1:], name[skip:]) {
				return true
			}
		}
		return false
	}
	if len(name) == 0 {
		return false
	}
	ok, err := filepath.Match(pat[0], name[0])
	if err != nil || !ok {
		return false
	}
	return matchSegments(pat[1:], name[1:])
}
