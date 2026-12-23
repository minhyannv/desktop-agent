package tools

import (
	"fmt"
	"strings"
	"time"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"

	"desktop-agent/backend/memory"
)

// MemorySearcher 是记忆检索端口。*memory.MemorySystem 的 SearchMemories 天然满足此接口。
type MemorySearcher interface {
	// SearchMemories 按关键词全文搜索记忆，返回标题、摘要与更新时间。
	SearchMemories(query string, limit int) []memory.MemorySummary
}

// MemorySearchTool 实现 cross-session 记忆的关键词搜索工具。
type MemorySearchTool struct {
	mem MemorySearcher
}

const (
	memorySearchDefaultLimit = 10 // 未传 limit 时的默认返回条数
	memorySearchMaxLimit     = 20 // limit 上限，防一次拉回过多条目
)

// memorySearchParams 定义 memory_search 接收的参数。
type memorySearchParams struct {
	Query string `json:"query"` // 搜索关键词（标题与正文）
	Limit int    `json:"limit"` // 返回条数上限（默认 10，最大 20）
}

// memorySearchToolDescription 与 Definition 共用：说明何时该搜——
// 索引未列出所需标题，或只记得主题时按关键词找标题。
const memorySearchToolDescription = "Search stored memories by keyword across titles and bodies. " +
	"Results include matching titles, short previews and update times. " +
	"Use it when the memory index does not show the memory you need, or when you only remember roughly what topic it covered; " +
	"then read the full content by title when needed."

// NewMemorySearchTool 创建绑定记忆系统的 memory_search 工具。
func NewMemorySearchTool(mem MemorySearcher) *MemorySearchTool {
	return &MemorySearchTool{mem: mem}
}

// Name 返回工具名称。
func (t *MemorySearchTool) Name() string {
	return "memory_search"
}

// Description 返回工具的人类可读描述。
func (t *MemorySearchTool) Description() string {
	return memorySearchToolDescription
}

// Definition 返回 OpenAI function tool 定义。
func (t *MemorySearchTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("memory_search", memorySearchToolDescription, shared.FunctionParameters{
		"type": "object",
		"properties": map[string]any{
			"query": map[string]any{
				"type":        "string",
				"description": "Keywords or phrase to search for in memory titles and content.",
			},
			"limit": map[string]any{
				"type":        "integer",
				"description": "Maximum number of results to return (default 10, max 20).",
			},
		},
		"required": []string{"query"},
	})
}

// Execute 解析参数并执行关键词搜索，返回命中列表（标题、摘要、更新时间）。
func (t *MemorySearchTool) Execute(args string) (string, ToolStatus) {
	// 参数解析为局部变量：工具是注册表中的单例，实例字段会被
	// 主回合与子代理并发读写造成数据竞争。
	params, err := parseToolArgs[memorySearchParams](args)
	if err != nil {
		return toolError(err)
	}
	if t.mem == nil {
		return "Error: memory system unavailable", ToolStatusError
	}
	query := strings.TrimSpace(params.Query)
	if query == "" {
		return "Error: 'query' is required", ToolStatusError
	}
	limit := params.Limit
	if limit <= 0 {
		limit = memorySearchDefaultLimit
	}
	if limit > memorySearchMaxLimit {
		limit = memorySearchMaxLimit
	}
	hits := t.mem.SearchMemories(query, limit)
	if len(hits) == 0 {
		return fmt.Sprintf("No memories matched %q.", query), ToolStatusSuccess
	}
	var b strings.Builder
	for _, h := range hits {
		fmt.Fprintf(&b, "- %s", h.Title)
		if h.UpdatedAt > 0 {
			fmt.Fprintf(&b, " (updated: %s)", time.Unix(h.UpdatedAt, 0).UTC().Format(time.RFC3339))
		}
		preview := strings.Join(strings.Fields(h.Preview), " ")
		if preview == "" {
			preview = "(empty)"
		}
		b.WriteString("\n  ")
		b.WriteString(preview)
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n"), ToolStatusSuccess
}
