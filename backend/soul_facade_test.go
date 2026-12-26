package backend

import (
	"path/filepath"
	"strings"
	"testing"

	"desktop-agent/backend/soul"
)

func TestFacadeSoulReadWriteAndClear(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)
	if got := sys.GetSoul(); got != "" {
		t.Fatalf("初始人格应为空: %q", got)
	}
	if err := sys.WriteSoul("语气简洁直接。\n"); err != nil {
		t.Fatalf("WriteSoul: %v", err)
	}
	if got := sys.GetSoul(); got != "语气简洁直接。\n" {
		t.Errorf("GetSoul = %q", got)
	}
	if _, err := filepath.Abs(filepath.Join(sys.dataDir, soul.FileName)); err != nil {
		t.Fatal(err)
	}
	// 超过上限由后端拒绝，已有内容不变。
	if err := sys.WriteSoul(strings.Repeat("x", soul.MaxBytes+1)); err == nil {
		t.Fatal("超限人格应被拒绝")
	}
	if got := sys.GetSoul(); got != "语气简洁直接。\n" {
		t.Errorf("被拒写入不应改动已有内容: %q", got)
	}
	// 凭据形态保存前遮蔽。
	if err := sys.WriteSoul("api_key: super-secret-123\n"); err != nil {
		t.Fatal(err)
	}
	if got := sys.GetSoul(); strings.Contains(got, "super-secret-123") || !strings.Contains(got, "[REDACTED]") {
		t.Errorf("凭据未遮蔽: %q", got)
	}
	// 空内容清除人格文件。
	if err := sys.WriteSoul("   "); err != nil {
		t.Fatal(err)
	}
	if got := sys.GetSoul(); got != "" {
		t.Errorf("清空后 GetSoul = %q", got)
	}
}
