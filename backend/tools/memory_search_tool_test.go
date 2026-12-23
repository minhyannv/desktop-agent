package tools

import (
	"strings"
	"testing"

	"desktop-agent/backend/memory"
)

// fakeMemorySearcher 记录搜索参数并返回预置命中。
type fakeMemorySearcher struct {
	hits   []memory.MemorySummary
	query  string
	limit  int
	called bool
}

func (f *fakeMemorySearcher) SearchMemories(query string, limit int) []memory.MemorySummary {
	f.called = true
	f.query, f.limit = query, limit
	return f.hits
}

func TestMemorySearchToolExecute(t *testing.T) {
	mem := &fakeMemorySearcher{hits: []memory.MemorySummary{{
		Title:     "Go 偏好",
		Preview:   "使用\ngofmt",
		UpdatedAt: 1700000000,
	}}}
	out, st := NewMemorySearchTool(mem).Execute(jsonToolArgs(t, map[string]any{"query": " gofmt "}))
	if st != ToolStatusSuccess {
		t.Fatalf("状态 = %v, 输出 %q", st, out)
	}
	if mem.query != "gofmt" || mem.limit != memorySearchDefaultLimit {
		t.Errorf("查询参数 = %q/%d", mem.query, mem.limit)
	}
	if !strings.Contains(out, "Go 偏好") || !strings.Contains(out, "使用 gofmt") ||
		!strings.Contains(out, "updated:") {
		t.Errorf("输出不符: %q", out)
	}
}

func TestMemorySearchToolLimitAndErrors(t *testing.T) {
	mem := &fakeMemorySearcher{}
	_, st := NewMemorySearchTool(mem).Execute(jsonToolArgs(t, map[string]any{"query": "x", "limit": 999}))
	if st != ToolStatusSuccess || mem.limit != memorySearchMaxLimit {
		t.Errorf("limit 应收敛到上限: st=%v limit=%d", st, mem.limit)
	}

	if out, st := NewMemorySearchTool(mem).Execute(jsonToolArgs(t, map[string]any{"query": "x"})); st != ToolStatusSuccess ||
		!strings.Contains(out, "No memories matched") {
		t.Errorf("无命中输出不符: (%v, %q)", st, out)
	}
	if _, st := NewMemorySearchTool(mem).Execute(jsonToolArgs(t, map[string]any{"query": "   "})); st != ToolStatusError {
		t.Error("空查询应报错")
	}
	if _, st := NewMemorySearchTool(nil).Execute(`{"query":"x"}`); st != ToolStatusError {
		t.Error("nil 记忆系统应报错")
	}
	if _, st := NewMemorySearchTool(mem).Execute(`{not json`); st != ToolStatusError {
		t.Error("非法 JSON 应报错")
	}
}
