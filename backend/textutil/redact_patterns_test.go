package textutil

import (
	"strings"
	"testing"
)

// TestRedactSecretPatternsKeepsFullText 断言记忆正文等场景只遮蔽凭据、不截断文本，区别于 RedactSecrets 的 512 字节上限。
func TestRedactSecretPatternsKeepsFullText(t *testing.T) {
	long := strings.Repeat("用户偏好使用空格缩进。", 200) // 远超 512 字节。
	got := RedactSecretPatterns(long)
	if got != long {
		t.Error("无凭据的普通文本应原样返回，不得截断")
	}

	withSecret := long + " sk-abcdef123456 Bearer abcdef1234567890"
	got = RedactSecretPatterns(withSecret)
	if !strings.Contains(got, strings.Repeat("用户偏好使用空格缩进。", 200)) {
		t.Error("脱敏后长文本正文应完整保留")
	}
	if strings.Contains(got, "sk-abcdef123456") || strings.Contains(got, "abcdef1234567890") {
		t.Error("凭据未被遮蔽")
	}
	if !strings.Contains(got, "[REDACTED]") {
		t.Error("应写入 [REDACTED] 占位")
	}
}

func TestRedactSecretsStillTruncates(t *testing.T) {
	got := RedactSecrets(strings.Repeat("x", 900))
	if !strings.Contains(got, "…[截断]") {
		t.Error("RedactSecrets 的日志场景长度上限不应被重构破坏")
	}
}
