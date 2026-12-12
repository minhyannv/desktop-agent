package textutil

import (
	"strings"
	"testing"
)

func TestRedactSecrets(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"Bearer", `curl -H "Authorization: Bearer sk-abcdefgh12345"`, "REDACTED"},
		{"inline key", `api_key=verysecret123`, "REDACTED"},
		{"password", `password: hunter2`, "REDACTED"},
		{"MYSQL_PWD", "MYSQL_PWD=supersecret123", "REDACTED"},
		{"db url userinfo", "postgres://admin:hunter2@db.internal:5432/app", "REDACTED"},
		{"https userinfo", "https://user:p4ssw0rd@example.com/path", "REDACTED"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RedactSecrets(tc.in)
			if !strings.Contains(got, tc.want) {
				t.Errorf("RedactSecrets(%q) = %q, 应含 %q", tc.in, got, tc.want)
			}
			for _, secret := range []string{"verysecret123", "hunter2", "sk-abcdefgh12345",
				"supersecret123", "p4ssw0rd"} {
				if strings.Contains(got, secret) {
					t.Errorf("明文密钥 %q 未被遮蔽: %q", secret, got)
				}
			}
		})
	}
}

func TestRedactToolArgs(t *testing.T) {
	in := map[string]any{
		"apiKey":  "sk-should-not-appear",
		"path":    "/tmp/notes.md",
		"content": "connect with password=abc123 now",
	}
	out, ok := RedactToolArgs(in).(map[string]any)
	if !ok {
		t.Fatal("map 输入应返回 map")
	}
	if out["apiKey"] != "[REDACTED]" {
		t.Errorf("敏感键应整值遮蔽，got %v", out["apiKey"])
	}
	if out["path"] != "/tmp/notes.md" {
		t.Errorf("普通字段不应改动，got %v", out["path"])
	}
	content, _ := out["content"].(string)
	if strings.Contains(content, "abc123") || !strings.Contains(content, "REDACTED") {
		t.Errorf("字符串内密钥应脱敏，got %q", content)
	}
}

func TestSlugify(t *testing.T) {
	cases := []struct {
		name  string
		in    string
		want  string
		fb    string
		maxLn int
	}{
		{"普通", "My Memory", "my-memory", "fb", 80},
		{"路径逃逸折叠", "../../etc/passwd", "etc-passwd", "fb", 80},
		{"空名回退", "  ", "fb", "fb", 80},
		{"超长截断", strings.Repeat("a", 100), strings.Repeat("a", 80), "fb", 80},
		{"中文保留", "项目记忆", "项目记忆", "fb", 80},
		{"尾部连字符去除", "abc---", "abc", "fb", 80},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Slugify(tc.in, tc.fb, tc.maxLn); got != tc.want {
				t.Errorf("Slugify(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
