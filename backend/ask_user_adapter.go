package backend

import (
	"context"
	"strings"

	"desktop-agent/backend/hooks"
	"desktop-agent/backend/textutil"
	"desktop-agent/backend/tools"
)

// askUserMaxAnswerLen 是用户自由答复回传模型前的字符上限，避免一次超长输入
// 撑爆上下文；选项上限 80 字符，实际只会触及自由文本。
const askUserMaxAnswerLen = 2000

// askUserAdapter 把 hooks 的提问通道适配成 tools.AskUserFunc：tools 包不反向
// 依赖 hooks，答复文案与长度上限都在这里收口。返回值依次为：带前缀的答复
// 文本、是否未作答、通道是否可用。
func askUserAdapter(hookSys *hooks.HookSystem) tools.AskUserFunc {
	return func(ctx context.Context, question string, options []string) (string, bool, bool) {
		ans, ok := hookSys.AskUser(ctx, hooks.UserQuestion{
			Question: question,
			Options:  append([]string(nil), options...),
		})
		return formatAskUserAnswer(ans), ans.Cancelled, ok
	}
}

// formatAskUserAnswer 把一次用户答复转成回传给模型的 tool result 文本：
// 自由文本优先用「用户答复」，否则快捷选项用「用户选择」。已取消、空白或
// 截断后为空返回空串，由工具层按未作答降级。
func formatAskUserAnswer(ans hooks.UserAnswer) string {
	if ans.Cancelled {
		return ""
	}
	// 先 trim 再决定用文本还是选项：仅含空白的自由文本不算答复，
	// 有选项时回退到选项，避免拼出「用户答复：」后跟空内容。
	prefix, value := "用户选择：", strings.TrimSpace(ans.Choice)
	if text := strings.TrimSpace(ans.Text); text != "" {
		prefix, value = "用户答复：", text
	}
	value = textutil.TruncateStr(value, askUserMaxAnswerLen)
	if value == "" {
		return ""
	}
	return prefix + value
}
