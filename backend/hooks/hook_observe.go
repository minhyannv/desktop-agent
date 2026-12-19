package hooks

// 观察类 hook：调用日志、大输出告警、上下文注入日志与敏感词输入拦截。

import (
	"fmt"
	"log/slog"
	"strings"

	logkit "desktop-agent/backend/logger"
	"desktop-agent/backend/sensitiveword"
	"desktop-agent/backend/textutil"
	"desktop-agent/backend/workspace"
)

// NewLogHook 返回 PreToolUse 日志 hook：打印工具调用的简要日志。
func NewLogHook(loggers ...*slog.Logger) PreToolUseHook {
	log := logkit.Or(loggers...)
	return func(tc *ToolCallCtx) string {
		var vals []string
		count := 0
		for _, v := range tc.Input {
			if count >= 2 {
				break
			}
			vals = append(vals, fmt.Sprintf("%v", v))
			count++
		}
		// 按 rune 截断：工具参数普遍含中文等多字节字符，
		// 字节截断会产生无效 UTF-8 序列，导致日志乱码甚至整条被丢弃。
		preview := textutil.RedactSecrets(fmt.Sprintf("%v", vals))
		preview = textutil.TruncateStr(preview, 60)
		log.Info("hook: tool call", "tool", tc.Name, "args", preview)
		return ""
	}
}

// NewLargeOutputHook 返回 PostToolUse 大输出告警 hook（仅观察）。
func NewLargeOutputHook(loggers ...*slog.Logger) PostToolUseHook {
	log := logkit.Or(loggers...)
	return func(tc *ToolCallCtx, output string) {
		if len(output) > 100000 {
			log.Warn("hook: large tool output", "tool", tc.Name, "chars", len(output))
		}
	}
}

// NewContextInjectHook 返回 UserPromptSubmit 上下文注入 hook：打印当前工作目录信息。
func NewContextInjectHook(ws workspace.Provider, loggers ...*slog.Logger) UserPromptSubmitHook {
	log := logkit.Or(loggers...)
	return func(prompt string) string {
		dir := workspace.Cwd()
		if ws != nil {
			if current := ws.Current(); current != "" {
				dir = current
			}
		}
		log.Info("hook: user prompt submit", "cwd", dir)
		return ""
	}
}

// NewSensitiveWordPromptHook 返回 UserPromptSubmit 敏感词拦截 hook：
// 输入命中即拦截（不发给模型），返回拦截原因展示给用户。
// 服务未启用时 Check 恒不命中，hook 保持静默注册、开关即时生效。
func NewSensitiveWordPromptHook(svc *sensitiveword.Service, loggers ...*slog.Logger) UserPromptSubmitHook {
	log := logkit.Or(loggers...)
	return func(prompt string) string {
		r := svc.Check(prompt)
		if !r.Hit() {
			return ""
		}
		seen := make(map[string]bool, len(r.Matches))
		words := make([]string, 0, len(r.Matches))
		for _, m := range r.Matches {
			if !seen[m.Word] {
				seen[m.Word] = true
				words = append(words, m.Word)
			}
		}
		log.Warn("sensitiveword: prompt blocked", "words", words)
		return "输入包含敏感词（" + strings.Join(words, "、") + "），已拦截"
	}
}
