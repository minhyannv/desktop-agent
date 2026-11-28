package tools

import (
	"strings"
	"testing"

	"desktop-agent/backend/plan"
)

// 回归：工具描述必须让模型知道每次调用是整表替换，漏传会永久删掉已完成项。
func TestTodoToolDescriptionWarnsAboutFullReplace(t *testing.T) {
	for _, want := range []string{
		"REPLACES the entire list",
		"including ones already marked completed",
		"Omitting a task deletes it permanently",
	} {
		if !strings.Contains(todoWriteToolDescription, want) {
			t.Errorf("工具描述缺少 %q", want)
		}
	}
	for _, want := range []string{
		"COMPLETE list",
		"including all previously completed items",
		"omitting an item deletes it",
	} {
		if !strings.Contains(todoTodosParamDescription, want) {
			t.Errorf("todos 参数描述缺少 %q", want)
		}
	}
}

// 整表替换语义本身保持不变：传 2 项就只剩 2 项。
// 文案修复是软约束，这条测试锁住底层行为，避免误改成自动合并。
func TestTodoStoreSetReplacesList(t *testing.T) {
	s := plan.NewStore()
	s.Set([]plan.Todo{
		{Content: "a", Status: "completed"},
		{Content: "b", Status: "pending"},
		{Content: "c", Status: "in_progress"},
	})
	s.Set([]plan.Todo{
		{Content: "a", Status: "completed"},
		{Content: "b", Status: "completed"},
	})
	got := s.Snapshot()
	if len(got) != 2 {
		t.Fatalf("Snapshot() 长度 = %d, want 2", len(got))
	}
	if got[0].Content != "a" || got[1].Content != "b" {
		t.Errorf("Snapshot() = %v, want a/b", got)
	}
}
