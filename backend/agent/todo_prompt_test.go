package agent

import (
	"strings"
	"testing"
)

// 回归：todo 规范必须强调「整表替换 + 保留已完成项」。
// 曾写成 "completed or removed"，模型据此把已完成项从列表里删掉，
// 用户看到 3 个待办变成 2 个（日志：Updated 3 tasks → Updated 2 tasks）。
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

// todo_write 被禁用时不注入 todo 规范（保持既有行为）。
func TestTodoSectionAbsentWhenToolDisabled(t *testing.T) {
	prompt := assembleSystemPrompt(map[string]any{
		"enabled_tools": []string{"bash"},
	})
	if strings.Contains(prompt, "todo_write tool to plan") {
		t.Error("todo_write 禁用时不应注入 todo 规范")
	}
}
