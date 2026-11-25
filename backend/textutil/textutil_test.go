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
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RedactSecrets(tc.in)
			if !strings.Contains(got, tc.want) {
				t.Errorf("RedactSecrets(%q) = %q, 应含 %q", tc.in, got, tc.want)
			}
			if strings.Contains(got, "verysecret123") || strings.Contains(got, "hunter2") ||
				strings.Contains(got, "sk-abcdefgh12345") {
				t.Errorf("明文密钥未被遮蔽: %q", got)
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

func TestParseFrontmatterLoose(t *testing.T) {
	meta, body := ParseFrontmatter("---\nname: 记忆A\ndescription: \"描述\"\n---\n\n正文内容")
	if meta["name"] != "记忆A" || meta["description"] != "描述" {
		t.Errorf("元数据解析错误: %v", meta)
	}
	if body != "正文内容" {
		t.Errorf("正文解析错误: %q", body)
	}
	if _, b := ParseFrontmatter("无 frontmatter"); b != "无 frontmatter" {
		t.Errorf("无分隔行时应原样返回正文")
	}
}

func TestSanitizeFrontmatterValue(t *testing.T) {
	cases := []struct{ in, want string }{
		{"a\nb\nc", "a b c"},
		{"a---b", "a—b"},
		{"  trim  ", "trim"},
	}
	for _, tc := range cases {
		if got := SanitizeFrontmatterValue(tc.in); got != tc.want {
			t.Errorf("SanitizeFrontmatterValue(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
