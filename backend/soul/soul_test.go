package soul

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestStoreReadWriteAndRemoveEmpty(t *testing.T) {
	dir := t.TempDir()
	st := NewStore(dir)
	if got := st.Read(); got != "" {
		t.Fatalf("未设置人格时应为空: %q", got)
	}
	content := "语气简洁直接。\n先给结论，再给依据。\n"
	if err := st.Save(content); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if got := st.Read(); got != content {
		t.Errorf("Read = %q, want %q", got, content)
	}
	info, err := os.Stat(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("SOUL.md 权限 = %o, want 0600", perm)
	}
	// 仅空白内容视为清空：删除文件，读取回到空串。
	if err := st.Save("  \n\t "); err != nil {
		t.Fatalf("清空 Save: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, FileName)); !os.IsNotExist(err) {
		t.Errorf("清空后应移除 SOUL.md, err=%v", err)
	}
	if got := st.Read(); got != "" {
		t.Errorf("清空后 Read = %q", got)
	}
}

func TestStoreRedactsSecretsAndEnforcesLimit(t *testing.T) {
	dir := t.TempDir()
	st := NewStore(dir)
	if err := st.Save("api_key: super-secret-123\n语气温和"); err != nil {
		t.Fatal(err)
	}
	got := st.Read()
	if strings.Contains(got, "super-secret-123") {
		t.Errorf("凭据不应落盘: %q", got)
	}
	if !strings.Contains(got, "[REDACTED]") || !strings.Contains(got, "语气温和") {
		t.Errorf("遮蔽后仍应保留安全内容: %q", got)
	}

	long := strings.Repeat("x", MaxBytes+1)
	if err := st.Save(long); err == nil || !strings.Contains(err.Error(), "超过") {
		t.Fatalf("超限应拒绝, err=%v", err)
	}
	if err := st.Save(strings.Repeat("x", MaxBytes)); err != nil {
		t.Fatalf("边界长度应允许: %v", err)
	}
}

func TestStoreTruncatesOversizedExternalFile(t *testing.T) {
	dir := t.TempDir()
	// 外部直接写入超过上限的内容（含多字节字符边界），读取应截断在预算内且仍是合法 UTF-8。
	huge := strings.Repeat("人", MaxBytes)
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(huge), 0o600); err != nil {
		t.Fatal(err)
	}
	got := NewStore(dir).Read()
	if len(got) > MaxBytes {
		t.Fatalf("读取长度 = %d, 超过上限 %d", len(got), MaxBytes)
	}
	if !utf8.ValidString(got) {
		t.Errorf("截断结果不是合法 UTF-8")
	}
}

func TestStoreRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "outside.md")
	if err := os.WriteFile(target, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, FileName)); err != nil {
		t.Skipf("当前平台不支持符号链接: %v", err)
	}
	st := NewStore(dir)
	if got := st.Read(); got != "" {
		t.Errorf("符号链接不应被读取: %q", got)
	}
	if err := st.Save("new content"); err == nil {
		t.Error("符号链接文件应拒绝写入")
	}
	// 目标文件不得被覆盖。
	data, _ := os.ReadFile(target)
	if string(data) != "outside" {
		t.Errorf("符号链接目标被改写: %q", data)
	}
}
