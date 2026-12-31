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
var globToolDescription = fmt.Sprintf("Find files matching a glob pattern. Patterns are relative to the workspace root; VCS, dependency and build directories (e.g. .git, node_modules, vendor, dist, target) are skipped; at most %d matches are returned.", globMaxResults)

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
	params, err := parseToolArgs[globParams](args)
	if err != nil {
		return toolError(err)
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
// 所有模式共用有界 WalkDir：不跟随目录链接、匹配数/结果字节超限立即 SkipAll，
// 避免超大工作区里先收集全部匹配再截断导致内存峰值（filepath.Glob 语义保留：
// 非 ** 模式只匹配与模式段数相同的路径）。
func globWorkspace(workDir, pattern string) ([]string, bool, error) {
	pattern = filepath.ToSlash(pattern)
	patSegs := splitPatternSegments(pattern)
	recursive := false
	for _, seg := range patSegs {
		if seg == "**" {
			recursive = true
			continue
		}
		if _, err := filepath.Match(seg, ""); err != nil {
			return nil, false, err
		}
	}
	var results []string
	truncated := false
	total := 0
	err := filepath.WalkDir(workDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		rel, rerr := filepath.Rel(workDir, p)
		if rerr != nil || rel == "." {
			return nil
		}
		// VCS/依赖/构建目录不参与匹配（与 grep 口径一致），避免大仓库被 node_modules 等挤爆结果。
		if d.IsDir() && shouldSkipWalkDir(d.Name(), p, workDir) {
			return fs.SkipDir
		}
		segs := strings.Split(filepath.ToSlash(rel), "/")
		if !recursive {
			if len(segs) > len(patSegs) {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			for i, seg := range segs {
				ok, merr := filepath.Match(patSegs[i], seg)
				if merr != nil {
					return merr
				}
				if !ok {
					if d.IsDir() {
						return fs.SkipDir
					}
					return nil
				}
			}
			if len(segs) < len(patSegs) {
				if !d.IsDir() {
					return nil
				}
				return nil
			}
		} else if !matchSegments(patSegs, segs) {
			return nil
		}
		if len(results) >= globMaxResults || total+len(rel)+1 > globMaxOutputSize {
			truncated = true
			return fs.SkipAll
		}
		results = append(results, rel)
		total += len(rel) + 1
		return nil
	})
	sort.Strings(results)
	return results, truncated, err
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
