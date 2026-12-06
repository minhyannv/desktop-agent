package logger

import (
	"path/filepath"
	"testing"
)

// Init 登记全局 writer，Close 释放且幂等（重复 Close / 未初始化 Close 均安全）。
func TestInitClose(t *testing.T) {
	dataDir := t.TempDir()
	path := Init(dataDir)
	if path == "" {
		t.Fatal("Init 应返回日志文件路径")
	}
	if filepath.Dir(path) != logDir(dataDir) {
		t.Errorf("日志路径=%q, want 位于 %q", path, logDir(dataDir))
	}
	Close()
	Close() // 幂等：重复 Close 不得 panic
}
