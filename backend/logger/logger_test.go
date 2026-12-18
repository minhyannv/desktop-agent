package logger

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestInitClose 断言 Init 登记全局 writer，Close 释放且幂等（重复 Close、未初始化 Close 均安全）。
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
	Close() // 幂等，重复 Close 不得 panic。
}

// TestInitRedactsSecretsBeforePersist 断言日志在落盘前统一脱敏，不依赖各调用点自觉调用 RedactSecrets。
func TestInitRedactsSecretsBeforePersist(t *testing.T) {
	dataDir := t.TempDir()
	path := Init(dataDir)
	t.Cleanup(Close)
	slog.Info("tool: output", "preview",
		"MYSQL_PWD=supersecret123 postgres://admin:hunter2@db.internal/app api_key=verysecret123")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"supersecret123", "hunter2", "verysecret123"} {
		if strings.Contains(string(data), secret) {
			t.Errorf("日志中出现明文 %q: %s", secret, data)
		}
	}
	if !strings.Contains(string(data), "REDACTED") {
		t.Errorf("日志中应有脱敏标记: %s", data)
	}
}

// Files 只返回日志目录下以 agent 词干开头的文件（含滚动/压缩产物），按名排序。
func TestFilesListsLogFilesSorted(t *testing.T) {
	dataDir := t.TempDir()
	dir := logDir(dataDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"agent.log", "agent-20260101.log.gz", "other.txt", "agents-backup.log"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "agent-dir.log"), 0o700); err != nil {
		t.Fatal(err)
	}
	got := Files(dataDir)
	want := []string{"agent-20260101.log.gz", "agent.log", "agents-backup.log"}
	if len(got) != len(want) {
		t.Fatalf("Files = %v, want %v", got, want)
	}
	for i := range want {
		if filepath.Base(got[i]) != want[i] {
			t.Errorf("Files[%d] = %q, want %q", i, filepath.Base(got[i]), want[i])
		}
	}
	if Files(filepath.Join(dataDir, "missing")) != nil {
		t.Error("日志目录不存在应返回 nil")
	}
}
