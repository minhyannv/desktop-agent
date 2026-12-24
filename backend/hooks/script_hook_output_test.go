package hooks

import (
	"reflect"
	"strings"
	"testing"
)

func TestScriptAdditionalContextsAliasesAndDedup(t *testing.T) {
	if got := scriptAdditionalContexts(nil); got != nil {
		t.Fatalf("nil 输出应返回 nil, got %v", got)
	}

	cases := []struct {
		name string
		raw  string
		want []string
	}{
		{
			name: "嵌套 additional_context",
			raw:  `{"hookSpecificOutput":{"hookEventName":"PostToolUse","additional_context":"nested snake"}}`,
			want: []string{"nested snake"},
		},
		{
			name: "顶层 additional_context",
			raw:  `{"additional_context":"top snake"}`,
			want: []string{"top snake"},
		},
		{
			name: "四种字段一起收集并按序去重",
			raw: `{
				"additionalContext": " shared ",
				"additional_context": "top-only",
				"hookSpecificOutput": {
					"additionalContext": "nested-only",
					"additional_context": "shared"
				}
			}`,
			want: []string{"nested-only", "shared", "top-only"},
		},
		{
			name: "完全相同字段全部去重后只剩一个",
			raw: `{
				"additionalContext": "same",
				"additional_context": " same ",
				"hookSpecificOutput": {
					"additionalContext": "same",
					"additional_context": "same"
				}
			}`,
			want: []string{"same"},
		},
		{
			name: "空白值忽略",
			raw:  `{"additional_context":"   ","hookSpecificOutput":{"additional_context":""}}`,
			want: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, ok := parseScriptOutput(tc.raw)
			if !ok {
				t.Fatalf("parseScriptOutput 失败: %s", tc.raw)
			}
			if got := scriptAdditionalContexts(out); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("scriptAdditionalContexts = %q, want %q", got, tc.want)
			}
		})
	}
}

// additional_context 注入时仍受 SystemReminderBlocks 的 10000 字符总上限约束。
func TestAdditionalContextSnakeReminderLimit(t *testing.T) {
	out, ok := parseScriptOutput(`{"hookSpecificOutput":{"additional_context":"` + strings.Repeat("x", MaxHookContextChars+500) + `"}}`)
	if !ok {
		t.Fatal("JSON 解析失败")
	}
	contexts := scriptAdditionalContexts(out)
	if len(contexts) != 1 {
		t.Fatalf("应提取 1 段上下文, got %d", len(contexts))
	}
	block := SystemReminderBlocks(contexts...)
	if !strings.Contains(block, "[hook context truncated]") {
		t.Fatal("超过 10000 字符的上下文应截断并标注")
	}
}
