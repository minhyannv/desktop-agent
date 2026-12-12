package agent

import (
	"strings"
	"testing"
)

// 回归：写入规范只在 memory_write 工具确实注册时注入。
// 早期版本无条件写着「extract it as a memory」，但模型当时没有任何
// 写入工具；cron Agent 与子代理至今不注册该工具，更不能看到这段指令。
// 索引与写入规范都以标题为标识：工具 schema 里没有独立的 name 参数，
// 提示词不得让模型复用一个不存在的参数。
func TestMemoryWriteSectionOnlyWhenToolAvailable(t *testing.T) {
	withTool := assembleSystemPrompt(map[string]any{
		"enabled_tools": []string{"bash", "memory_write"},
	})
	for _, want := range []string{"call memory_write immediately", "Reuse the SAME title", "action 'delete' with the exact title"} {
		if !strings.Contains(withTool, want) {
			t.Errorf("工具可用时系统提示缺少 %q", want)
		}
	}

	withoutTool := assembleSystemPrompt(map[string]any{
		"enabled_tools": []string{"bash", "read_file"},
	})
	if strings.Contains(withoutTool, "call memory_write") ||
		strings.Contains(withoutTool, "extract it as a memory") {
		t.Error("工具不可用（cron / 子代理 / 设置页禁用）时不应出现悬空的记忆写入指令")
	}
	if !strings.Contains(withoutTool, "Respect user preferences from memory") {
		t.Error("通用记忆索引说明应始终保留")
	}
}

// 用户在设置页禁用 memory_write 后，系统提示不得再要求调用它。
func TestMemoryWriteSectionAbsentWhenToolDisabled(t *testing.T) {
	prompt := assembleSystemPrompt(map[string]any{
		"enabled_tools": []string{"bash"},
		"memories":      "- 偏好",
	})
	if strings.Contains(prompt, "call memory_write") {
		t.Error("禁用后仍注入写入规范")
	}
	if !strings.Contains(prompt, "Memories available:") {
		t.Error("禁用写入工具不应影响记忆索引的展示")
	}
}
