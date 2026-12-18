package backend

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestExportLogsWritesPrivateZipOutsideWorkspace(t *testing.T) {
	dataDir := t.TempDir()
	workDir := t.TempDir()
	s := &System{dataDir: dataDir}

	path, err := s.ExportLogs()
	if err != nil {
		t.Fatalf("ExportLogs: %v", err)
	}
	if path == "" {
		t.Fatal("导出日志应返回 zip 路径")
	}
	exportDir := filepath.Join(dataDir, "exports")
	if rel, err := filepath.Rel(exportDir, path); err != nil || strings.HasPrefix(rel, "..") {
		t.Fatalf("zip 应写入 %s，实际 %s", exportDir, path)
	}
	if rel, err := filepath.Rel(workDir, path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		t.Fatalf("zip 不应写入工作区 %s", workDir)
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

// 导出失败必须返回明确错误，供 UI 提示用户，而不是空路径假装成功。
func TestExportLogsReturnsErrorOnFailure(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &System{dataDir: blocker}
	path, err := s.ExportLogs()
	if err == nil {
		t.Fatal("导出目录不可创建时应返回错误")
	}
	if path != "" {
		t.Errorf("失败时路径应为空, got %q", path)
	}
}
