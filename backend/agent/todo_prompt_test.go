package agent

import (
	"strings"
	"testing"

	"desktop-agent/backend/plan"
	"desktop-agent/backend/tools"
)

// TestTodoToolDescriptionKeepsCompletedItems 断言 todo_write 工具描述讲清净整表替换与保留已完成项，
// 且不含诱导模型删除已完成项的措辞。
func TestTodoToolDescriptionKeepsCompletedItems(t *testing.T) {
	desc := tools.NewTodoWriteToolWithStore(plan.NewStore()).Description()
	for _, want := range []string{
		"REPLACES the entire list",
		"including ones already marked completed",
		"always pass ALL tasks",
		"Omitting a task deletes it permanently",
		"do not end your turn with pending or in_progress items",
	} {
		if !strings.Contains(desc, want) {
			t.Errorf("todo_write 描述缺少 %q，模型可能漏传或删掉已完成项", want)
		}
	}
	if strings.Contains(desc, "completed or removed") {
		t.Error("todo_write 描述仍有 'or removed' 措辞，会诱导模型删除已完成项")
	}
}

// TestTodoGuidanceNotDuplicatedInSystemPrompt 断言工具使用规范不再重复写入系统提示。
func TestTodoGuidanceNotDuplicatedInSystemPrompt(t *testing.T) {
	prompt := assembleSystemPrompt(map[string]any{
		"enabled_tools": []string{"todo_write"},
	})
	if strings.Contains(prompt, "todo_write") {
		t.Errorf("系统提示不应重复 todo_write 使用规范:\n%s", prompt)
	}
}
