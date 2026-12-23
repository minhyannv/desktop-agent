package config

import (
	"os"
	"path/filepath"
	"testing"
)

// 记忆功能总开关默认开启，关闭/开启均持久化且重载后保持一致；
// 旧配置文件缺少该字段时仍按开启处理。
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

	// 手工写入的最小配置（无 memoryEnabled 字段）按默认开启处理。
	legacy := filepath.Join(dir, "legacy.json")
	if err := os.WriteFile(legacy, []byte(`{"model":{"active":"","models":[]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if !LoadConfigFrom(legacy).MemoryEnabled() {
		t.Error("缺省字段的旧配置应按开启处理")
	}
}
