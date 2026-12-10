package textutil

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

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

// TruncateBytesUTF8 把字节切片截到不超过 maxBytes，并回退到 UTF-8 rune 边界，
// 避免截断点落在多字节字符中间、产生半个字符（非法 UTF-8）进入 LLM 上下文。
func TruncateBytesUTF8(b []byte, maxBytes int) []byte {
	if maxBytes <= 0 {
		return b[:0]
	}
	if len(b) <= maxBytes {
		return b
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(b[cut]) {
		cut--
	}
	return b[:cut]
}

// 日志脱敏：工具参数会被原样写入按天滚动的日志，且可能被「导出日志」
// 打包外发。这里对常见密钥形态做保守遮蔽，并对长文本截断。
var (
	secretFieldRe  = regexp.MustCompile(`(?i)(api[_-]?key|authorization|token|password|passwd|secret|credential|private[_-]?key|授权码|smtp)`)
	bearerRe       = regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9._\-]+`)
	skKeyRe        = regexp.MustCompile(`\bsk-[A-Za-z0-9_\-]{8,}`)
	inlineSecretRe = regexp.MustCompile(`(?i)(api[_-]?key|token|password|passwd|secret|authorization)\s*[:=]\s*["']?([^\s"',}&]+)`)
)

// RedactSecretPatterns 只做凭据形态遮蔽，不截断文本：供记忆正文、
// 会话内容等必须保留全文的场景使用。日志等有长度预算的场景走 RedactSecrets。
func RedactSecretPatterns(s string) string {
	s = bearerRe.ReplaceAllString(s, "${1}[REDACTED]")
	s = skKeyRe.ReplaceAllString(s, "sk-[REDACTED]")
	s = inlineSecretRe.ReplaceAllString(s, "${1}=[REDACTED]")
	return s
}

// RedactSecrets 遮蔽字符串中的常见凭据形态并限制长度。
// 判定与截断统一按 rune 计，避免「字节判定超限、按 rune 截断」导致
// 中文等多字节内容的长度预算实际未生效。
func RedactSecrets(s string) string {
	s = RedactSecretPatterns(s)
	if utf8.RuneCountInString(s) > 512 {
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

// SanitizeFilename 把不可信 ID（任务 ID / LLM 返回的 toolUseID 等）规整为
// 安全的文件名片段：仅保留字母数字/下划线/连字符，其余替换为下划线，
// 长度封顶 60，空结果回退 "job"。避免含分隔符的 ID 把文件写到目录外。
func SanitizeFilename(id string) string {
	var b strings.Builder
	for _, c := range id {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '_', c == '-':
			b.WriteRune(c)
		default:
			b.WriteByte('_')
		}
		if b.Len() >= 60 {
			break
		}
	}
	out := b.String()
	if out == "" {
		out = "job"
	}
	return out
}

// Slugify 把名称转成安全的 slug（目录/文件名用）：小写化后仅保留
// 字母/数字/下划线/连字符，其余字符（含空格、路径分隔符、"." 与控制
// 字符）一律折叠成连字符；去除尾部连字符；空名回退 fallback，
// 超长按 rune 截到 maxLen（按 rune 截，不切坏 UTF-8）。
// 名称来自 LLM 输出或用户输入，必须按不可信输入做白名单处理，
// 防止经 filepath.Join 逃出目标目录造成任意路径写。
func Slugify(name, fallback string, maxLen int) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' {
			b.WriteRune(r)
			dash = false
			continue
		}
		if b.Len() > 0 && !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	runes := []rune(b.String())
	for len(runes) > 0 && runes[len(runes)-1] == '-' {
		runes = runes[:len(runes)-1]
	}
	if len(runes) == 0 {
		return fallback
	}
	if maxLen > 0 && len(runes) > maxLen {
		runes = runes[:maxLen]
	}
	return string(runes)
}

// ParseFrontmatter 宽松解析 markdown 头部 frontmatter，返回元数据和正文。
// 适用于结构松散的自管文件（如记忆文件的 name/description 两值结构）；
// 严格校验场景（如 SKILL.md）应使用专门的严格解析器。
func ParseFrontmatter(text string) (map[string]string, string) {
	if !strings.HasPrefix(text, "---") {
		return nil, text
	}
	parts := strings.SplitN(text, "---", 3)
	if len(parts) < 3 {
		return nil, text
	}
	meta := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(parts[1]), "\n") {
		idx := strings.Index(line, ":")
		if idx < 0 {
			continue
		}
		k := strings.TrimSpace(line[:idx])
		v := strings.TrimSpace(line[idx+1:])
		v = strings.Trim(v, `"'`)
		meta[k] = v
	}
	return meta, strings.TrimSpace(parts[2])
}

// SanitizeFrontmatterValue 消毒写入 frontmatter 的单行值：
// 换行（\r\n/\r/\n）会破坏「key: value」行结构，"---" 会提前终止
// frontmatter 块，一律替换为空格/破折号；首尾空白去除。
func SanitizeFrontmatterValue(s string) string {
	return strings.TrimSpace(strings.NewReplacer(
		"\r\n", " ",
		"\r", " ",
		"\n", " ",
		"---", "—",
	).Replace(s))
}
