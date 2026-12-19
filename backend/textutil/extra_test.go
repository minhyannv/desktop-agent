package textutil

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncateBytesUTF8StaysOnRuneBoundary(t *testing.T) {
	// "你好" = 6 字节；截到 4 字节必须回退到 3 字节（一个完整汉字）。
	got := string(TruncateBytesUTF8([]byte("你好"), 4))
	if got != "你" {
		t.Errorf("截断结果 = %q, want 你", got)
	}
	if !utf8.ValidString(got) {
		t.Error("截断结果必须是合法 UTF-8")
	}
	if s := string(TruncateBytesUTF8([]byte("abc"), 10)); s != "abc" {
		t.Errorf("未超限应原样返回: %q", s)
	}
	for _, max := range []int{0, -1} {
		if got := TruncateBytesUTF8([]byte("abc"), max); len(got) != 0 {
			t.Errorf("max=%d 应返回空, got %q", max, got)
		}
	}
}

func TestGetStringHandlesMissingAndNonString(t *testing.T) {
	m := map[string]any{"s": "v", "n": 1, "nil": nil}
	if got := GetString(m, "s"); got != "v" {
		t.Errorf("GetString(s) = %q", got)
	}
	for _, k := range []string{"n", "nil", "missing"} {
		if got := GetString(m, k); got != "" {
			t.Errorf("GetString(%q) = %q, want 空", k, got)
		}
	}
}

func TestSanitizeFilenameBlocksTraversal(t *testing.T) {
	got := SanitizeFilename("../../etc/passwd")
	if strings.ContainsAny(got, `/\`) || strings.Contains(got, "..") {
		t.Errorf("应去掉路径分隔符与点号: %q", got)
	}
	if got == "" {
		t.Error("不应返回空文件名")
	}
	if got := SanitizeFilename(""); got != "job" {
		t.Errorf("空 ID 应回退 job, got %q", got)
	}
	if got := SanitizeFilename(strings.Repeat("a", 100)); len(got) != 60 {
		t.Errorf("超长应封顶 60, got %d", len(got))
	}
	if got := SanitizeFilename("ok_Name-1"); got != "ok_Name-1" {
		t.Errorf("合法字符应保留: %q", got)
	}
}
