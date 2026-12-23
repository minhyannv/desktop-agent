package agent

import (
	"strings"
	"testing"
)

// TestMemoryWriteSectionOnlyWhenToolAvailable 断言记忆写入规范只在 memory_write 工具注册时注入。
// cron Agent 与子代理不注册该工具，不应看到写入指令；通用记忆说明始终保留。
// 索引与写入规范均以标题标识，提示词不要求模型使用不存在的参数。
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

// TestMemoryPromptDisabledBySwitch 断言记忆总开关关闭时系统提示不再描述记忆能力与索引。
func TestMemoryPromptDisabledBySwitch(t *testing.T) {
	prompt := assembleSystemPrompt(map[string]any{
		"enabled_tools":   []string{"bash", "memory_write", "memory_search"},
		"memories":        "- 偏好",
		"memory_disabled": true,
	})
	for _, banned := range []string{"Cross-session memory", "Memories available:", "call memory_write", "search stored memories"} {
		if strings.Contains(prompt, banned) {
			t.Errorf("记忆关闭后系统提示仍包含 %q", banned)
		}
	}
}

// TestMemorySearchSectionOnlyWhenToolAvailable 断言搜索规范只在 memory_search 可用时注入。
func TestMemorySearchSectionOnlyWhenToolAvailable(t *testing.T) {
	with := assembleSystemPrompt(map[string]any{
		"enabled_tools": []string{"bash", "memory_search"},
	})
	if !strings.Contains(with, "search stored memories by keyword") {
		t.Error("memory_search 可用时应注入搜索规范")
	}
	without := assembleSystemPrompt(map[string]any{
		"enabled_tools": []string{"bash", "memory_write"},
	})
	if strings.Contains(without, "search stored memories by keyword") {
		t.Error("memory_search 不可用时不应注入搜索规范")
	}
}

// TestMemoryWriteSectionAbsentWhenToolDisabled 断言禁用 memory_write 后系统提示不要求调用它，但保留记忆索引展示。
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
