package agent

import (
	"strings"
	"testing"
)

func TestAssembleSystemPromptSectionOrder(t *testing.T) {
	prompt := assembleSystemPrompt(map[string]any{
		"enabled_tools": []string{"bash", "get_current_time", "todo_write"},
		"workspace":     "/w",
	})
	order := []string{
		identitySection,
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
}
