package backend

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestExportLogsWritesPrivateZipToChosenPath(t *testing.T) {
	dataDir := t.TempDir()
	logsDir := filepath.Join(dataDir, "logs")
	if err := os.MkdirAll(logsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logsDir, "agent.log"), []byte("hello log"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &System{dataDir: dataDir}

	path := filepath.Join(t.TempDir(), "nested", "logs.zip")
	if err := s.ExportLogs(path); err != nil {
		t.Fatalf("ExportLogs: %v", err)
	}
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("打开导出 zip 失败: %v", err)
	}
	defer func() { _ = zr.Close() }()
	if len(zr.File) != 1 || zr.File[0].Name != "logs/agent.log" {
		t.Fatalf("zip 条目 = %+v，期望 logs/agent.log", zr.File)
	}
	rc, err := zr.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil || string(data) != "hello log" {
		t.Errorf("zip 内容 = %q, %v", data, err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("日志 zip 权限 = %o, want 600", info.Mode().Perm())
		}
	}
}

// 导出失败必须返回明确错误，供 UI 提示用户。
func TestExportLogsReturnsErrorOnFailure(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &System{dataDir: t.TempDir()}
	if err := s.ExportLogs(filepath.Join(blocker, "logs.zip")); err == nil {
		t.Error("目标目录不可创建时应返回错误")
	}
	if err := s.ExportLogs(""); err == nil {
		t.Error("空导出路径应返回错误")
	}
}
