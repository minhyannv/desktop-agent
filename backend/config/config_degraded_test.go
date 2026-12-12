package config

import (
	"os"
	"path/filepath"
	"testing"
)

// 启动时配置读取失败（被占用/权限）后内存是默认配置，
// 之后保存任意设置都不能用默认值覆盖原文件，直到 Reload 成功。
func TestLoadFailureBlocksSaveUntilReload(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	// 目录冒充文件：os.ReadFile 返回非 ErrNotExist 的读取失败。
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := LoadConfigFrom(path)
	if ok, _ := cfg.LoadDegraded(); !ok {
		t.Fatal("读取失败应置降级标志")
	}
	if err := cfg.SetSensitiveWordEnabled(true); err == nil {
		t.Error("降级状态下保存应失败，不能覆盖原文件")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Reload(); err != nil {
		t.Fatalf("修复文件后应可恢复: %v", err)
	}
	if ok, _ := cfg.LoadDegraded(); ok {
		t.Error("Reload 后应解除降级")
	}
	if err := cfg.SetSensitiveWordEnabled(true); err != nil {
		t.Errorf("恢复后应可正常保存: %v", err)
	}
}

// 配置文件损坏时同样禁止后续保存覆盖原文件（原文已备份为 .corrupt）。
func TestCorruptConfigBlocksSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := LoadConfigFrom(path)
	if err := cfg.SetToolEnabled("bash", false); err == nil {
		t.Error("损坏配置下保存应失败")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "{broken" {
		t.Errorf("原文件被覆盖: %q, %v", data, err)
	}
}
