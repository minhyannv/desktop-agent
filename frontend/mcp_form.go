package frontend

import (
	"fmt"
	"strings"
)

// splitArgs 把参数串按 shell 风格切分：空白分隔，双引号/单引号可包裹
// 含空格的参数（如 `-y "@scope/name with spaces"`）。
func splitArgs(s string) []string {
	var args []string
	var cur strings.Builder
	hasToken := false
	inSingle, inDouble := false, false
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
			if r == '"' {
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
	flush()
	return args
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
