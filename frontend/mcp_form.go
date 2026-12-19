package frontend

import (
	"fmt"
	"sort"
	"strings"
)

// splitArgs 把参数串按 shell 风格切分：空白分隔，双引号/单引号可包裹
// 含空格的参数（如 `-y "@scope/name with spaces"`）；双引号内支持 `\"` 与 `\\` 转义。
func splitArgs(s string) []string {
	var args []string
	var cur strings.Builder
	hasToken := false
	inSingle, inDouble, escaped := false, false, false
	flush := func() {
		if hasToken {
			args = append(args, cur.String())
			cur.Reset()
			hasToken = false
		}
	}
	for _, r := range s {
		switch {
		case inSingle:
			if r == '\'' {
				inSingle = false
			} else {
				cur.WriteRune(r)
			}
		case inDouble:
			if escaped {
				if r != '"' && r != '\\' {
					cur.WriteRune('\\')
				}
				cur.WriteRune(r)
				escaped = false
			} else if r == '\\' {
				escaped = true
			} else if r == '"' {
				inDouble = false
			} else {
				cur.WriteRune(r)
			}
		case r == '\'':
			inSingle = true
			hasToken = true // 引号本身即空参数（"" -> 空串）
		case r == '"':
			inDouble = true
			hasToken = true
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			flush()
		default:
			cur.WriteRune(r)
			hasToken = true
		}
	}
	if escaped {
		cur.WriteRune('\\')
	}
	flush()
	return args
}

// formatArgs 把参数列表格式化成 splitArgs 可无损解析的输入串（MCP 与脚本 hook 共用）。
// 含空白、引号或空串的参数用双引号包裹，并转义 `"` 与 `\`。
func formatArgs(args []string) string {
	parts := make([]string, 0, len(args))
	for _, arg := range args {
		if arg == "" || strings.ContainsAny(arg, " \t\n\r\"") {
			var b strings.Builder
			b.WriteByte('"')
			for _, r := range arg {
				if r == '"' || r == '\\' {
					b.WriteByte('\\')
				}
				b.WriteRune(r)
			}
			b.WriteByte('"')
			parts = append(parts, b.String())
			continue
		}
		parts = append(parts, arg)
	}
	return strings.Join(parts, " ")
}

// formatMCPEnv 把环境变量列表格式化为每行一条 KEY=VALUE。
func formatMCPEnv(env []string) string {
	return strings.Join(env, "\n")
}

// formatMCPHeaders 把 HTTP 头格式化为每行一条 Key: Value（按键排序，回填稳定）。
func formatMCPHeaders(headers map[string]string) string {
	if len(headers) == 0 {
		return ""
	}
	keys := make([]string, 0, len(headers))
	for k := range headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	lines := make([]string, 0, len(keys))
	for _, k := range keys {
		lines = append(lines, k+": "+headers[k])
	}
	return strings.Join(lines, "\n")
}

// parseMCPHeaders 解析 HTTP 头草稿（多行文本，每行一条 "Key: Value"）：
// 空行跳过；无冒号或 Key 为空的行返回错误（就地反馈给用户）。
func parseMCPHeaders(s string) (map[string]string, error) {
	headers := map[string]string{}
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		k, v, found := strings.Cut(line, ":")
		if !found || strings.TrimSpace(k) == "" {
			return nil, fmt.Errorf("HTTP 头格式应为 Key: Value，当前为 %q", line)
		}
		headers[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return headers, nil
}

// parseMCPEnv 解析环境变量草稿（多行文本，每行一条 "KEY=VALUE"）：
// 空行跳过；无等号或 KEY 为空的行返回错误（就地反馈给用户）。
// 只切第一个等号：VALUE 里允许再出现 "="（如 base64 / URL 查询串）。
func parseMCPEnv(s string) ([]string, error) {
	var env []string
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		k, v, found := strings.Cut(line, "=")
		if !found || strings.TrimSpace(k) == "" {
			return nil, fmt.Errorf("环境变量格式应为 KEY=VALUE，当前为 %q", line)
		}
		env = append(env, strings.TrimSpace(k)+"="+strings.TrimSpace(v))
	}
	return env, nil
}
