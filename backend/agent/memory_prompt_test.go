package agent

import (
	"strings"
	"testing"

	"desktop-agent/backend/tools"
)

// TestMemoryWriteGuidanceInToolDescription 断言记忆写入规范由工具描述承载，不再重复注入系统提示。
func TestMemoryWriteGuidanceInToolDescription(t *testing.T) {
	desc := tools.NewMemoryWriteTool(nil).Description()
	for _, want := range []string{
		"FULL updated document",
		"injected into every future conversation",
		"empty string to clear",
		"never include credentials",
		"Do not call it on every turn",
	} {
		if !strings.Contains(desc, want) {
			t.Errorf("memory_write 描述缺少 %q", want)
		}
	}
	for _, toolsEnabled := range [][]string{{"bash", "memory_write"}, {"bash", "read_file"}} {
		prompt := assembleSystemPrompt(map[string]any{"enabled_tools": toolsEnabled})
		if strings.Contains(prompt, "memory_write") || strings.Contains(prompt, "FULL updated document") ||
			strings.Contains(prompt, "Cross-session memory") {
			t.Errorf("系统提示不应重复记忆写入规范或空记忆说明:\n%s", prompt)
		}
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
