package textutil

import "regexp"

// TruncateStr 截断字符串到指定长度（按 rune 计）。
// n 为负时返回空串：截断到负长度等价于全截断，绝不能让切片下界为负 panic。
func TruncateStr(s string, n int) string {
	if n < 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n])
}

// 日志脱敏：工具参数会被原样写入按天滚动的日志，且可能被「导出日志」
// 打包外发。这里对常见密钥形态做保守遮蔽，并对长文本截断。
var (
	secretFieldRe  = regexp.MustCompile(`(?i)(api[_-]?key|authorization|token|password|passwd|secret|credential|private[_-]?key|授权码|smtp)`)
	bearerRe       = regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9._\-]+`)
	skKeyRe        = regexp.MustCompile(`\bsk-[A-Za-z0-9_\-]{8,}`)
	inlineSecretRe = regexp.MustCompile(`(?i)(api[_-]?key|token|password|passwd|secret|authorization)\s*[:=]\s*["']?([^\s"',}&]+)`)
)

// RedactSecrets 遮蔽字符串中的常见凭据形态并限制长度。
func RedactSecrets(s string) string {
	s = bearerRe.ReplaceAllString(s, "${1}[REDACTED]")
	s = skKeyRe.ReplaceAllString(s, "sk-[REDACTED]")
	s = inlineSecretRe.ReplaceAllString(s, "${1}=[REDACTED]")
	if len(s) > 512 {
		return TruncateStr(s, 512) + "…[截断]"
	}
	return s
}

// RedactToolArgs 递归脱敏工具参数：敏感键整值遮蔽，字符串值做模式脱敏。
func RedactToolArgs(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if secretFieldRe.MatchString(k) {
				out[k] = "[REDACTED]"
				continue
			}
			out[k] = RedactToolArgs(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i := range x {
			out[i] = RedactToolArgs(x[i])
		}
		return out
	case string:
		return RedactSecrets(x)
	default:
		return v
	}
}

// GetString 从 map 中安全提取字符串值。
func GetString(m map[string]any, k string) string {
	if v, ok := m[k]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}
