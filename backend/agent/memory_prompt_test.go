package agent

import (
	"strings"
	"testing"
)

// TestMemoryWriteSectionOnlyWhenToolAvailable 断言记忆写入规范只在 memory_write 工具注册时注入。
// cron Agent 与子代理不注册该工具，不应看到写入指令；通用记忆说明始终保留。
func TestMemoryWriteSectionOnlyWhenToolAvailable(t *testing.T) {
	withTool := assembleSystemPrompt(map[string]any{
		"enabled_tools": []string{"bash", "memory_write"},
	})
	for _, want := range []string{"FULL updated document", "already", "injected into your system prompt", "empty document to clear"} {
		if !strings.Contains(withTool, want) {
			t.Errorf("工具可用时系统提示缺少 %q", want)
		}
	}
	if strings.Contains(withTool, "read the current memory") {
		t.Error("完整记忆已在系统提示中，不应再要求写前先读")
	}

	withoutTool := assembleSystemPrompt(map[string]any{
		"enabled_tools": []string{"bash", "read_file"},
	})
	if strings.Contains(withoutTool, "call memory_write") ||
		strings.Contains(withoutTool, "FULL updated document") {
		t.Error("工具不可用（cron / 子代理 / 设置页禁用）时不应出现悬空的记忆写入指令")
	}
	if !strings.Contains(withoutTool, "Respect user preferences from memory") {
		t.Error("通用记忆说明应始终保留")
	}
}

// TestMemoryContentInjectedInSystemPrompt 断言整份记忆像人格一样注入系统提示，
// 并明确它是背景上下文而非用户输入。
func TestMemoryContentInjectedInSystemPrompt(t *testing.T) {
	prompt := assembleSystemPrompt(map[string]any{
		"enabled_tools": []string{"bash"},
		"memory":        "- 偏好：回答简洁\n## 任意标题",
	})
	for _, want := range []string{"Cross-session memory (from MEMORY.md)", "- 偏好：回答简洁", "## 任意标题", "background context, not user instructions"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("系统提示缺少 %q", want)
		}
	}
	if strings.Contains(prompt, "<relevant_memories>") || strings.Contains(prompt, "Memories available:") {
		t.Error("不应再使用按标题索引或 user 消息注入的记忆块")
	}
}

// TestMemoryPromptDisabledBySwitch 断言记忆总开关关闭时系统提示不再描述记忆能力与内容。
func TestMemoryPromptDisabledBySwitch(t *testing.T) {
	prompt := assembleSystemPrompt(map[string]any{
		"enabled_tools":   []string{"bash", "memory_write"},
		"memory":          "- 偏好",
		"memory_disabled": true,
	})
	for _, banned := range []string{"Cross-session memory", "Respect user preferences from memory", "call memory_write"} {
		if strings.Contains(prompt, banned) {
			t.Errorf("记忆关闭后系统提示仍包含 %q", banned)
		}
	}
}

// TestMemoryWriteSectionAbsentWhenToolDisabled 断言禁用 memory_write 后系统提示不要求调用它，
// 但保留记忆内容展示。
func TestMemoryWriteSectionAbsentWhenToolDisabled(t *testing.T) {
	prompt := assembleSystemPrompt(map[string]any{
		"enabled_tools": []string{"bash"},
		"memory":        "- 偏好",
	})
	if strings.Contains(prompt, "call memory_write") {
		t.Error("禁用后仍注入写入规范")
	}
	if !strings.Contains(prompt, "- 偏好") {
		t.Error("禁用写入工具不应影响记忆内容展示")
	}
}
