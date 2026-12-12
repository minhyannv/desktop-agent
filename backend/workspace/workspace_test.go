package workspace

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// ResolvePath 是 SafePath 的可放行变体：allowOutside=false 时行为与 SafePath 完全一致，
// 为 true 时允许落在工作区外，但符号链接照常解析（返回真实路径）。
func TestResolvePathAllowOutside(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(filepath.Dir(root), "resolve-outside.txt")

	// allowOutside=false：与 SafePath 一致，越界即拒
	if _, err := ResolvePath(root, outside, false); err == nil {
		t.Error("未放行时越界路径应被拒绝")
	}
	// 工作区内路径：两种模式结果一致，且等于 SafePath
	got, err := ResolvePath(root, "a.txt", false)
	if err != nil {
		t.Fatalf("工作区内路径不应报错: %v", err)
	}
	want, _ := SafePath(root, "a.txt")
	if got != want {
		t.Errorf("工作区内路径应与 SafePath 一致，got %q want %q", got, want)
	}
	// allowOutside=true：放行越界，返回真实绝对路径
	got, err = ResolvePath(root, outside, true)
	if err != nil {
		t.Fatalf("放行后不应报错: %v", err)
	}
	if !filepath.IsAbs(got) || filepath.Base(got) != "resolve-outside.txt" {
		t.Errorf("放行后应返回真实绝对路径，got %q", got)
	}
}

// dirLinkers 返回测试覆盖的目录链接创建方式：符号链接，以及 Windows 的 junction。
// 两类链接在 Lstat / EvalSymlinks 上的表现不同，必须分别验证；建不了的子测试跳过。
func dirLinkers() map[string]func(t *testing.T, link, target string) {
	m := map[string]func(t *testing.T, link, target string){
		"symlink": func(t *testing.T, link, target string) {
			if err := os.Symlink(target, link); err != nil {
				t.Skipf("当前环境无法创建符号链接：%v", err)
			}
		},
	}
	if runtime.GOOS == "windows" {
		m["junction"] = func(t *testing.T, link, target string) {
			if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
				t.Skipf("无法创建 junction：%v %s", err, out)
			}
		}
	}
	return m
}

// HasLinkComponent 必须对符号链接与 junction 都成立：逐段 Readlink 判定，
// 不受 EvalSymlinks 对 junction 不解析的影响。
func TestHasLinkComponent(t *testing.T) {
	for linkType, makeLink := range dirLinkers() {
		t.Run(linkType, func(t *testing.T) {
			root := t.TempDir()
			if err := os.MkdirAll(filepath.Join(root, "a", "b"), 0o700); err != nil {
				t.Fatal(err)
			}
			makeLink(t, filepath.Join(root, "a", "lnk"), t.TempDir())

			for _, target := range []string{
				filepath.Join(root, "a", "lnk"),           // 链接本身
				filepath.Join(root, "a", "lnk", "x", "y"), // 穿过链接
			} {
				if !HasLinkComponent(root, target) {
					t.Errorf("%q 路径上有链接，应报告 true", target)
				}
			}
			for _, target := range []string{
				root,                                   // 根自身
				filepath.Join(root, "a"),               // 无链接的目录
				filepath.Join(root, "a", "b", "c.txt"), // 无链接的深层路径（尾段不存在也无妨）
			} {
				if HasLinkComponent(root, target) {
					t.Errorf("%q 路径上没有链接，应报告 false", target)
				}
			}
			if !HasLinkComponent(root, filepath.Join(filepath.Dir(root), "outside")) {
				t.Error("词法上在 root 之外的路径应报告 true")
			}
		})
	}
}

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

// 写新文件时的链接逃逸：EvalSymlinks 对 junction 不解析，
// 必须靠 HasLinkComponent 逐段判定，否则 write_file 会落到工作区外。
func TestSafePathRejectsLinkComponent(t *testing.T) {
	for linkType, makeLink := range dirLinkers() {
		t.Run(linkType, func(t *testing.T) {
			root := t.TempDir()
			outside := t.TempDir()
			link := filepath.Join(root, "lnk")
			makeLink(t, link, outside)
			newFile := filepath.Join(link, "new.txt")
			if PathInWorkspace(root, newFile) {
				t.Error("链接内的新文件路径不应被判为工作区内（应触发越界审批）")
			}
			if _, err := SafePath(root, newFile); err == nil {
				t.Error("未放行时链接内的新文件应被拒绝")
			}
			if _, err := ResolvePath(root, newFile, true); err != nil {
				t.Errorf("用户批准越过工作区后不应报错: %v", err)
			}
			// 链接之外的普通新文件不受影响
			if _, err := SafePath(root, "normal.txt"); err != nil {
				t.Errorf("普通新文件被误拒: %v", err)
			}
		})
	}
}
