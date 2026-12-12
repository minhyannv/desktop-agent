package memory

import (
	"strings"
	"testing"
)

// 名称来自 LLM 输出，属于不可信输入：不能含路径分隔符或 ".."。
func TestSlugifyRejectsPathTraversal(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"Code Style", "code-style"},
		{"项目 偏好", "项目-偏好"},
		{"../../evil", "evil"},
		{`..\..\evil`, "evil"},
		{"/etc/passwd", "etc-passwd"},
		{"a  b", "a-b"},
		{"..", "memory"},
		{"", "memory"},
		{"   ", "memory"},
	}
	for _, c := range cases {
		got := slugify(c.in)
		if got != c.want {
			t.Errorf("slugify(%q) = %q, want %q", c.in, got, c.want)
		}
		if strings.ContainsAny(got, `/\`) || strings.Contains(got, "..") {
			t.Errorf("slugify(%q) = %q 仍含路径字符", c.in, got)
		}
	}
}

// 超长名称按 rune 截断，不切坏 UTF-8，也不产生超长文件名。
func TestSlugifyTruncatesLongNames(t *testing.T) {
	got := slugify(strings.Repeat("项", 200))
	if len([]rune(got)) != 80 || !strings.Contains(got, "项") {
		t.Errorf("超长名称截断异常: rune 数 %d", len([]rune(got)))
	}
}
