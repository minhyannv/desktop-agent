package agent

import (
	"strings"
	"testing"
)

// TestTodoSectionKeepsCompletedItems 断言 todo 规范强调整表替换与保留已完成项，
// 且不含诱导模型删除已完成项的措辞。
func TestTodoSectionKeepsCompletedItems(t *testing.T) {
	prompt := assembleSystemPrompt(map[string]any{
		"enabled_tools": []string{"todo_write"},
	})
	for _, want := range []string{
		"REPLACES the entire list",
		"including ones already marked completed",
		"Never drop completed items",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("系统提示缺少 %q，模型可能再次删除已完成项", want)
		}
	}
	if strings.Contains(prompt, "completed or removed") {
		t.Error("系统提示仍有 'or removed' 措辞，会诱导模型删除已完成项")
	}
}

// TestTodoSectionAbsentWhenToolDisabled 断言 todo_write 被禁用时不注入 todo 规范。
func TestTodoSectionAbsentWhenToolDisabled(t *testing.T) {
	prompt := assembleSystemPrompt(map[string]any{
		"enabled_tools": []string{"bash"},
	})
	if strings.Contains(prompt, "todo_write tool to plan") {
		t.Error("todo_write 禁用时不应注入 todo 规范")
	}
}
