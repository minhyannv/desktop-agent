package hooks

import (
	"regexp"
	"strings"
)

// MaxHookContextChars 是所有 hook 附加上下文注入模型时的总长度上限（字符数）。
// 脚本输出不可信任，超长上下文会挤占模型窗口，统一截断并显式标注。
const MaxHookContextChars = 10000

// reminderTagRe 匹配任意大小写、带可选空白/附加属性的 system-reminder 开闭标签，
// 防止脚本输出用大小写或空格变体（</SYSTEM-REMINDER>、<system-reminder x>）提前闭合上下文块。
var reminderTagRe = regexp.MustCompile(`(?i)<\s*/?\s*system-reminder\b[^>]*>`)

// SystemReminder 把一段文本包装为 system-reminder 块；文本内嵌套的
// system-reminder 标签会转义，避免提前闭合模型看到的上下文块。
func SystemReminder(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	text = reminderTagRe.ReplaceAllStringFunc(text, func(tag string) string {
		return "&lt;" + tag[1:]
	})
	return "<system-reminder>\n" + text + "\n</system-reminder>"
}

// SystemReminderBlocks 把多段附加上下文包装为 reminder 块（空段跳过），
// 并对所有上下文合计限制在 MaxHookContextChars 字符内。
func SystemReminderBlocks(contexts ...string) string {
	blocks := make([]string, 0, len(contexts))
	budget := MaxHookContextChars
	for _, c := range contexts {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		runes := []rune(c)
		if len(runes) > budget {
			const suffix = "\n[hook context truncated]"
			keep := budget - len([]rune(suffix))
			if keep < 0 {
				keep = 0
			}
			c = string(runes[:keep]) + suffix
			budget = 0
		} else {
			budget -= len(runes)
		}
		if block := SystemReminder(c); block != "" {
			blocks = append(blocks, block)
		}
		if budget <= 0 {
			break
		}
	}
	return strings.Join(blocks, "\n")
}

// AppendSystemReminders 把附加上下文以 system-reminder 形式追加到输出之后。
func AppendSystemReminders(output string, contexts ...string) string {
	block := SystemReminderBlocks(contexts...)
	if block == "" {
		return output
	}
	if strings.TrimSpace(output) == "" {
		return block
	}
	return output + "\n\n" + block
}
