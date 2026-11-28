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
	s := &System{dataDir: dataDir, workDir: workDir}

	path := s.ExportLogs()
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
