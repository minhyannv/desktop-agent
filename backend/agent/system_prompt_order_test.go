package agent

import (
	"strings"
	"testing"
)

func TestAssembleSystemPromptSectionOrder(t *testing.T) {
	// 没有时间工具时，不含时间块。
	base := assembleSystemPrompt(map[string]any{
		"enabled_tools": []string{"bash"},
		"workspace":     "/w",
	})
	if strings.Contains(base, timeSection) {
		t.Errorf("未启用 get_current_time 时不应出现时间说明:\n%s", base)
	}

	prompt := assembleSystemPrompt(map[string]any{
		"enabled_tools": []string{"bash", "get_current_time", "todo_write"},
		"workspace":     "/w",
	})
	order := []string{
		identitySection,
		todoSection,
		timeSection,
		"Available tools: bash, get_current_time, todo_write",
		"Working directory: /w",
	}
	last := -1
	for _, part := range order {
		idx := strings.Index(prompt, part)
		if idx < 0 {
			t.Fatalf("系统提示缺少 %q:\n%s", part, prompt)
		}
		if idx < last {
			t.Errorf("系统提示片段顺序错误：%q 出现在前一片段之前", part)
		}
		last = idx
	}

	// 禁用 get_current_time 后不注入时间说明。
	noTime := assembleSystemPrompt(map[string]any{
		"enabled_tools": []string{"bash"},
		"workspace":     "/w",
	})
	if strings.Contains(noTime, timeSection) {
		t.Error("get_current_time 不可用时不应注入时间说明")
	}
}
