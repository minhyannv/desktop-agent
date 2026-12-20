package safeenv

import (
	"regexp"
	"strings"
)

// sensitiveKeyPattern 匹配键名含敏感词的环境变量（大小写不敏感）。
// 覆盖：*SECRET*、*PASSWORD/PASSWD/PASSPHRASE*、*CREDENTIAL*、
// *TOKEN*（按分隔符边界或 authToken 形态匹配，避免 TOKENIZERS_PARALLELISM
// 等无害变量被误杀）、AUTH（仅独立或后缀，避免误杀 SSH_AUTH_SOCK）、
// API_KEY、ACCESS_KEY、PRIVATE_KEY、任意前缀的 *_KEY（STRIPE_KEY /
// ENCRYPTION_KEY / SIGNING_KEY 等）、*_PAT、AUTHORIZATION、*_PWD 等常见凭据命名。
var sensitiveKeyPattern = regexp.MustCompile(
	`(?i)(secret|password|passwd|passphrase|credential|api[_-]?key|access[_-]?key|private[_-]?key|authorization|(?:^|_)key(?:$|_)|(?:^|_)token(?:$|_)|auth[_-]?token|(?:^|_)auth$|(?:^|_)pat(?:$|_)|(?:^|_)pwd(?:$|_))`)

// urlUserInfoPattern 匹配值中内嵌凭据的地址（scheme://user:pass@host），
// 涵盖 DATABASE_URL / 回调地址等而不只是 *_PROXY。
// 凭据无法安全保留（改写会破坏可达性），命中即整个变量剥离。
var urlUserInfoPattern = regexp.MustCompile(`(?i)^[a-z][a-z0-9+.\-]*://[^/@]*@`)

// Filter 返回剥离敏感项后的环境变量副本（保持原有顺序），stripped 为被剥离的键名列表。
// 无 '=' 的畸形条目无法判定归属，原样保留交由子进程自行处理。
func Filter(env []string) (clean []string, stripped []string) {
	clean = make([]string, 0, len(env))
	for _, entry := range env {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			clean = append(clean, entry)
			continue
		}
		if sensitiveKeyPattern.MatchString(key) || urlUserInfoPattern.MatchString(value) {
			stripped = append(stripped, key)
			continue
		}
		clean = append(clean, entry)
	}
	return clean, stripped
}
