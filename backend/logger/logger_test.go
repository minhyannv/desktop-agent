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
