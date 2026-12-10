package safeenv

// 子进程环境变量过滤：bash 工具与 MCP stdio 子进程 spawn 前统一过一层，
// 剥离主机侧敏感凭据（云密钥、令牌、密码等），防止一条 `env` 命令即可
// 取走 AWS_SECRET_ACCESS_KEY / GH_TOKEN 等主机秘密并经命令输出落入日志。
//
// 设计取舍：采用敏感键名黑名单而非白名单——全量白名单会让任意第三方
// MCP 服务器（需要各自的专有环境变量）无法工作；黑名单只挡凭据类键名，
// PATH/HOME/SystemRoot 等系统变量原样保留，兼顾安全与兼容。

import (
	"regexp"
	"strings"
)

// sensitiveKeyPattern 匹配键名含敏感词的环境变量（大小写不敏感）。
// 覆盖：*SECRET*、*PASSWORD/PASSWD/PASSPHRASE*、*CREDENTIAL*、
// *TOKEN*/*AUTH*（按分隔符边界匹配，避免 TOKENIZERS_PARALLELISM /
// AUTHOR / OAUTH 等无害变量被误杀）、API_KEY、ACCESS_KEY、PRIVATE_KEY、
// AUTHORIZATION 等常见凭据命名。
var sensitiveKeyPattern = regexp.MustCompile(
	`(?i)(secret|password|passwd|passphrase|credential|api[_-]?key|access[_-]?key|private[_-]?key|authorization|(?:^|_)token(?:$|_)|(?:^|_)auth(?:$|_))`)

// proxyUserInfoPattern 匹配值中内嵌凭据的代理地址（scheme://user:pass@host）。
// 凭据无法安全保留（改写会破坏可达性），命中即整个变量剥离。
var proxyUserInfoPattern = regexp.MustCompile(`(?i)^[a-z][a-z0-9+.\-]*://[^/@]*@`)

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
		if sensitiveKeyPattern.MatchString(key) ||
			(strings.Contains(strings.ToLower(key), "proxy") && proxyUserInfoPattern.MatchString(value)) {
			stripped = append(stripped, key)
			continue
		}
		clean = append(clean, entry)
	}
	return clean, stripped
}
