package memory

import (
	"os"
	"path/filepath"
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

// 写记忆文件必须始终落在 .memory/ 内，Windows 反斜杠逃逸尤其要拦住。
func TestWriteMemoryFileStaysInMemoryDir(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".memory")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ms := &MemorySystem{memoryDir: dir, memoryIndex: filepath.Join(dir, "MEMORY.md")}

	for _, name := range []string{`..\..\escaped`, "../../escaped", "/etc/passwd", "..", ""} {
		got := ms.WriteMemoryFile(name, "描述", "正文")
		rel, err := filepath.Rel(dir, got)
		if err != nil || filepath.IsAbs(rel) || rel == ".." ||
			strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			t.Errorf("name=%q 写出到 %s（rel=%q, err=%v）", name, got, rel, err)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "escaped.md")); err == nil {
		t.Error("记忆文件写到了目标目录之外")
	}
}
