package backend

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveUserDataDirUsesHome(t *testing.T) {
	home := t.TempDir()
	got := resolveUserDataDir(home, nil)
	want := filepath.Join(home, ".desktop-agent")
	if got != want {
		t.Fatalf("resolveUserDataDir() = %q, want %q", got, want)
	}
}

func TestResolveUserDataDirFallbackDoesNotUseWorkingDirectory(t *testing.T) {
	got := resolveUserDataDir("", errors.New("home unavailable"))
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(got) {
		t.Fatalf("回退目录应为绝对路径，得到 %q", got)
	}
	if rel, err := filepath.Rel(cwd, got); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		t.Fatalf("回退目录 %q 落在工作区 %q 内，TightenTree 会递归改工作区权限", got, cwd)
	}
	if got == cwd {
		t.Fatalf("回退目录不能等于工作区 %q", cwd)
	}
}
