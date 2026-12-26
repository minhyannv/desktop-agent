package config

import (
	"os"
	"path/filepath"
	"testing"
)

// 记忆功能总开关默认开启，关闭/开启均持久化且重载后保持一致。
func TestMemoryEnabledDefaultAndPersistence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	cfg := LoadConfigFrom(path)
	if !cfg.MemoryEnabled() {
		t.Fatal("记忆功能默认应开启")
	}
	if err := cfg.SetMemoryEnabled(false); err != nil {
		t.Fatal(err)
	}
	if LoadConfigFrom(path).MemoryEnabled() {
		t.Error("关闭后重载应保持关闭")
	}
	if err := cfg.SetMemoryEnabled(true); err != nil {
		t.Fatal(err)
	}
	if !LoadConfigFrom(path).MemoryEnabled() {
		t.Error("重新开启后重载应保持开启")
	}

	// 最小配置（未写 memoryEnabled 字段）使用默认开启值。
	minimal := filepath.Join(dir, "minimal.json")
	if err := os.WriteFile(minimal, []byte(`{"model":{"active":"","models":[]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if !LoadConfigFrom(minimal).MemoryEnabled() {
		t.Error("未写 memoryEnabled 的配置应使用默认开启值")
	}
}
