package backend

import (
	"strings"
	"testing"

	"desktop-agent/backend/hooks"
)

// formatAskUserAnswer 是 hooks 答复到工具 result 的唯一收口：
// 措辞按 Choice/Text 区分，长度统一截断，未作答返回空串由工具层降级。

func TestFormatAskUserAnswerChoiceVsText(t *testing.T) {
	cases := []struct {
		name string
		ans  hooks.UserAnswer
		want string
	}{
		{"choice", hooks.UserAnswer{Choice: "粤菜"}, "用户选择：粤菜"},
		{"text", hooks.UserAnswer{Text: "清淡点，别太辣"}, "用户答复：清淡点，别太辣"},
		{"text wins when both set", hooks.UserAnswer{Choice: "粤菜", Text: "其实想吃火锅"}, "用户答复：其实想吃火锅"},
		{"blank text falls back to choice", hooks.UserAnswer{Choice: "粤菜", Text: "  \t "}, "用户选择：粤菜"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatAskUserAnswer(tc.ans); got != tc.want {
				t.Errorf("formatAskUserAnswer = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFormatAskUserAnswerCancelledIsEmpty(t *testing.T) {
	for _, ans := range []hooks.UserAnswer{
		{Cancelled: true},
		{Cancelled: true, Choice: "粤菜"}, // 异常残留也不当作答
		{},
	} {
		if got := formatAskUserAnswer(ans); got != "" {
			t.Errorf("未作答应返回空串，got %q", got)
		}
	}
}

func TestFormatAskUserAnswerTruncatesLongText(t *testing.T) {
	long := strings.Repeat("长", askUserMaxAnswerLen+100)
	got := formatAskUserAnswer(hooks.UserAnswer{Text: long})
	const prefix = "用户答复："
	if !strings.HasPrefix(got, prefix) {
		t.Fatalf("截断后应保留前缀，got %q", got[:min(20, len(got))])
	}
	body := strings.TrimPrefix(got, prefix)
	if len([]rune(body)) != askUserMaxAnswerLen {
		t.Errorf("答复正文未截断到 %d 字符，got %d", askUserMaxAnswerLen, len([]rune(body)))
	}
}
