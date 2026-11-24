package fileutil

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWriteFileIsAtomicAndPrivate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "config.json")

	if err := WriteFile(path, []byte(`{"apiKey":"sk-secret"}`)); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != `{"apiKey":"sk-secret"}` {
		t.Fatalf("首次写入内容不对: %q, err=%v", data, err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != FilePerm {
			t.Errorf("文件权限 = %o, want %o", info.Mode().Perm(), FilePerm)
		}
		dinfo, err := os.Stat(filepath.Dir(path))
		if err != nil {
			t.Fatal(err)
		}
		if dinfo.Mode().Perm() != DirPerm {
			t.Errorf("目录权限 = %o, want %o", dinfo.Mode().Perm(), DirPerm)
		}
	}

	// 覆盖已存在文件：内容完整替换，且不留临时文件
	if err := WriteFile(path, []byte("second")); err != nil {
		t.Fatalf("覆盖写失败: %v", err)
	}
	data, _ = os.ReadFile(path)
	if string(data) != "second" {
		t.Errorf("覆盖写内容 = %q", data)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Errorf("留下了临时文件 %s", e.Name())
		}
	}
}

func TestWriteFileReturnsErrorOnUnwritableTarget(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "as-dir")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(target, []byte("x")); err == nil {
		t.Error("目标是目录时应返回错误（供上层给真实回执）")
	}
}
