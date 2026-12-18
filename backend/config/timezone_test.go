package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTimezoneDefaultAndPersistence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	c := LoadConfigFrom(path)
	if got := c.TimezoneInfo(); got != "" {
		t.Fatalf("默认时区应跟随系统（空串），得到 %q", got)
	}

	if err := c.SetTimezone("Asia/Shanghai"); err != nil {
		t.Fatalf("合法时区保存失败: %v", err)
	}
	if got := c.TimezoneInfo(); got != "Asia/Shanghai" {
		t.Fatalf("保存后 TimezoneInfo = %q, want Asia/Shanghai", got)
	}

	// 重新加载应读到持久化的时区。
	reloaded := LoadConfigFrom(path)
	if got := reloaded.TimezoneInfo(); got != "Asia/Shanghai" {
		t.Fatalf("重启加载后 TimezoneInfo = %q, want Asia/Shanghai", got)
	}

	// 空串表示恢复跟随系统。
	if err := reloaded.SetTimezone("  "); err != nil {
		t.Fatalf("清空时区失败: %v", err)
	}
	if got := LoadConfigFrom(path).TimezoneInfo(); got != "" {
		t.Fatalf("清空后重启 TimezoneInfo = %q, want 空", got)
	}
}

func TestSetTimezoneRejectsInvalidWithoutWriting(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	c := LoadConfigFrom(path)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetTimezone("Mars/Olympus"); err == nil {
		t.Fatal("非法时区应返回错误")
	}
	if got := c.TimezoneInfo(); got != "" {
		t.Errorf("非法时区不应改动内存配置: %q", got)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("非法时区不应写盘: before=%q after=%q", before, after)
	}
}

func TestTimezoneInvalidOnDiskFallsBackToSystem(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"timezone":"Not/AZone"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c := LoadConfigFrom(path)
	if got := c.TimezoneInfo(); got != "" {
		t.Fatalf("磁盘非法时区应回退为跟随系统，得到 %q", got)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("加载配置不应改动原文件: %v", err)
	}
	// 写回时不再保留非法值。
	if err := c.SetTimezone("UTC"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "Not/AZone") {
		t.Error("保存后不应保留磁盘上的非法时区")
	}
}

func TestTimezoneOptionsIncludeCommonZones(t *testing.T) {
	opts := TimezoneOptions()
	if len(opts) == 0 {
		t.Fatal("常用时区列表不应为空")
	}
	foundUTC, foundShanghai := false, false
	for _, tz := range opts {
		if tz == "" {
			t.Error("常用时区列表不应包含空串（跟随系统由 UI 单独提供）")
		}
		if _, err := time.LoadLocation(tz); err != nil {
			t.Errorf("常用时区 %q 无法加载: %v", tz, err)
		}
		switch tz {
		case "UTC":
			foundUTC = true
		case "Asia/Shanghai":
			foundShanghai = true
		}
	}
	if !foundUTC || !foundShanghai {
		t.Errorf("常用时区缺少 UTC/Asia/Shanghai: %v", opts)
	}
	// 返回副本，修改不影响后续调用。
	opts[0] = "Mutated"
	if TimezoneOptions()[0] == "Mutated" {
		t.Error("TimezoneOptions 应返回副本")
	}
}
