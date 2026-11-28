package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSafePathRejectsParentTraversal(t *testing.T) {
	root := t.TempDir()
	for _, p := range []string{
		"../outside.txt",
		filepath.Join("..", "outside.txt"),
		filepath.Join("a", "..", "..", "outside.txt"),
		filepath.Join(filepath.Dir(root), "outside.txt"),
	} {
		if _, err := SafePath(root, p); err == nil {
			t.Errorf("%q 应被判定为逃逸", p)
		}
	}
}

// "..config" 是合法文件名，不能被 HasPrefix("..") 误判成越界。
func TestSafePathAllowsNormalAndDotPrefixNames(t *testing.T) {
	root := t.TempDir()
	for _, p := range []string{"a/b.txt", "..config", "notes.md"} {
		got, err := SafePath(root, p)
		if err != nil {
			t.Errorf("%q 被误拒: %v", p, err)
			continue
		}
		if filepath.Base(got) != filepath.Base(p) {
			t.Errorf("%q 解析成 %q，文件名被改动", p, got)
		}
	}
}

// 工作区内的软链接若指向工作区外，词法检查会放行，必须靠物理检查拦住。
func TestSafePathRejectsSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(root, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("当前环境无法创建符号链接：%v", err)
	}
	p := filepath.Join("link", "secret.txt")
	if _, err := SafePath(root, p); err == nil {
		t.Error("通过软链接指向工作区外的路径应被拒绝")
	}
	if PathInWorkspace(root, p) {
		t.Error("PathInWorkspace 也应拒绝软链接逃逸")
	}
	if !strings.Contains(safePathError(root, p), "symlink") {
		t.Error("错误原因应指明是软链接逃逸，便于定位")
	}
}

// 指向工作区内部的软链接应当正常放行，且返回解析后的真实路径。
func TestSafePathAllowsInternalSymlink(t *testing.T) {
	root := t.TempDir()
	inner := filepath.Join(root, "inner")
	if err := os.MkdirAll(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "alias")
	if err := os.Symlink(inner, link); err != nil {
		t.Skipf("当前环境无法创建符号链接：%v", err)
	}
	got, err := SafePath(root, filepath.Join("alias", "f.txt"))
	if err != nil {
		t.Fatalf("工作区内部的软链接应允许: %v", err)
	}
	realInner, err := filepath.EvalSymlinks(inner)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(got) != realInner {
		t.Errorf("应返回解析后的真实路径 %q，实际 %q", realInner, filepath.Dir(got))
	}
}

func safePathError(workDir, p string) string {
	_, err := SafePath(workDir, p)
	if err == nil {
		return ""
	}
	return err.Error()
}

// 写新文件主路径：多层不存在的目录逐级上溯到实存祖先，
// 前缀与 EvalSymlinks 后的真实祖先一致，尾段按原名逐级保留。
func TestSafePathNewFileDeepMissingAncestors(t *testing.T) {
	root := t.TempDir()
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join("a", "b", "c", "new.txt")
	got, err := SafePath(root, p)
	if err != nil {
		t.Fatalf("写新文件路径被误拒: %v", err)
	}
	if !strings.HasPrefix(got, realRoot+string(filepath.Separator)) {
		t.Errorf("返回 %q, 真实前缀应为 %q", got, realRoot)
	}
	if !strings.HasSuffix(got, p) {
		t.Errorf("尾段应逐级保留: %q", got)
	}
}

// resolveExistingSymlinks 的尾段拼接分支：目标与多层祖先均不存在时，
// 上溯到最近的实存祖先解析，不存在的尾段按原名拼回。
func TestResolveExistingSymlinksMissingAncestors(t *testing.T) {
	base := t.TempDir()
	realBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatal(err)
	}
	got, err := resolveExistingSymlinks(filepath.Join(base, "x", "y", "new.txt"))
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(realBase, "x", "y", "new.txt")
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// root 尚不存在（写新文件场景）时，词法逃逸检查仍必须生效。
func TestSafePathMissingRootStillRejectsEscape(t *testing.T) {
	root := filepath.Join(t.TempDir(), "workspace") // 未创建
	for _, p := range []string{"../outside.txt", filepath.Join("..", "escape.txt")} {
		if _, err := SafePath(root, p); err == nil {
			t.Errorf("root 不存在时 %q 逃逸检查仍应生效", p)
		}
	}
}
