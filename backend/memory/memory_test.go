package memory

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

func newTestMemory(t *testing.T) *MemorySystem {
	t.Helper()
	ms := NewMemorySystem(t.TempDir())
	if !ms.available {
		t.Fatal("测试记忆库打开失败（降级模式），后续断言会是假阴性")
	}
	t.Cleanup(ms.Close)
	return ms
}

// 单文件纯文本存储：MEMORY.md 直接保存整份内容，无分节、无标题、无元数据。
func TestStoreUsesSingleMemoryMarkdown(t *testing.T) {
	ms := newTestMemory(t)
	dir := filepath.Dir(ms.Path())
	content := "- 偏好：简洁直接\n- 约定：测试命令 CGO_ENABLED=0 go test ./..."
	if err := ms.Save(content); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != FileName {
		t.Fatalf("目录内应只有单个 %s, got %v", FileName, entries)
	}
	data, err := os.ReadFile(ms.Path())
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != content {
		t.Errorf("文件内容 = %q, want %q", data, content)
	}
	if got := ms.Read(); got != content {
		t.Errorf("Read = %q, want %q", got, content)
	}
	info, err := os.Stat(ms.Path())
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("MEMORY.md 权限 = %o, want 0600", perm)
		}
	}
	// 外部直接用编辑器改动文件后，下一次读取立即看到新内容。
	edited := "外部编辑后的整份记忆\n## 任意二级标题无需转义\n"
	if err := os.WriteFile(ms.Path(), []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ms.Read(); got != edited {
		t.Errorf("外部编辑未生效: %q", got)
	}
}

func TestStoreReadWriteAndRemoveEmpty(t *testing.T) {
	ms := newTestMemory(t)
	if got := ms.Read(); got != "" {
		t.Fatalf("未设置记忆时应为空: %q", got)
	}
	content := "- 偏好：回答先给结论\n## 标题也可自由书写，不会被当成分节\n"
	if err := ms.Save(content); err != nil {
		t.Fatal(err)
	}
	if got := ms.Read(); got != content {
		t.Errorf("Read = %q, want %q", got, content)
	}
	// 仅空白内容视为清空：删除文件，读取回到空串。
	if err := ms.Save("  \n\t "); err != nil {
		t.Fatalf("清空 Save: %v", err)
	}
	if _, err := os.Stat(ms.Path()); !os.IsNotExist(err) {
		t.Errorf("清空后应移除 MEMORY.md, err=%v", err)
	}
	if got := ms.Read(); got != "" {
		t.Errorf("清空后 Read = %q", got)
	}
}

func TestStoreEnforcesLimit(t *testing.T) {
	ms := newTestMemory(t)
	long := strings.Repeat("x", MaxBytes+1)
	if err := ms.Save(long); err == nil || !strings.Contains(err.Error(), "超过") {
		t.Fatalf("超限应拒绝, err=%v", err)
	}
	if err := ms.Save(strings.Repeat("x", MaxBytes)); err != nil {
		t.Fatalf("边界长度应允许: %v", err)
	}
}

func TestStoreTruncatesOversizedExternalFile(t *testing.T) {
	ms := newTestMemory(t)
	huge := strings.Repeat("人", MaxBytes+100)
	if err := os.WriteFile(ms.Path(), []byte(huge), 0o600); err != nil {
		t.Fatal(err)
	}
	got := ms.Read()
	if len(got) > MaxBytes {
		t.Fatalf("读取长度 = %d, 超过上限 %d", len(got), MaxBytes)
	}
	if !utf8.ValidString(got) {
		t.Error("截断结果不是合法 UTF-8")
	}
}

func TestStoreRejectsSymlink(t *testing.T) {
	ms := newTestMemory(t)
	dir := filepath.Dir(ms.Path())
	target := filepath.Join(dir, "outside.md")
	if err := os.WriteFile(target, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(ms.Path())
	if err := os.Symlink(target, ms.Path()); err != nil {
		t.Skipf("当前平台不支持符号链接: %v", err)
	}
	if got := ms.Read(); got != "" {
		t.Errorf("符号链接不应被读取: %q", got)
	}
	if err := ms.Save("new content"); err == nil {
		t.Error("符号链接文件应拒绝写入")
	}
	data, _ := os.ReadFile(target)
	if string(data) != "outside" {
		t.Errorf("符号链接目标被改写: %q", data)
	}
}

// 总开关关闭后读写短路，已有数据保持不变，重新开启即恢复。
func TestSetEnabledDisablesMemory(t *testing.T) {
	ms := newTestMemory(t)
	if err := ms.Save("保留的内容"); err != nil {
		t.Fatal(err)
	}
	ms.SetEnabled(false)
	if ms.Enabled() {
		t.Fatal("SetEnabled(false) 后 Enabled 应为 false")
	}
	if err := ms.Save("新内容"); !errors.Is(err, ErrDisabled) {
		t.Errorf("停用后 Save = %v, want ErrDisabled", err)
	}
	if got := ms.Read(); got != "" {
		t.Errorf("停用后 Read = %q", got)
	}
	ms.SetEnabled(true)
	if got := ms.Read(); got != "保留的内容" {
		t.Errorf("重新启用后原有内容应可读: %q", got)
	}
}

func TestCloseDegradesGracefully(t *testing.T) {
	ms := newTestMemory(t)
	if err := ms.Save("内容"); err != nil {
		t.Fatal(err)
	}
	ms.Close()
	if got := ms.Read(); got != "" {
		t.Errorf("关闭后 Read = %q", got)
	}
	if err := ms.Save("新内容"); !errors.Is(err, ErrStoreUnavailable) {
		t.Errorf("关闭后 Save = %v, want ErrStoreUnavailable", err)
	}
	ms.Close() // 幂等
}

func TestCloseConcurrentWithAccessors(t *testing.T) {
	ms := newTestMemory(t)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_ = ms.Read()
				_ = ms.Save(strings.Repeat("x", (i+j)%16))
			}
		}(i)
	}
	ms.Close()
	wg.Wait()
}

func TestSaveConcurrent(t *testing.T) {
	ms := newTestMemory(t)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				if err := ms.Save(strings.Repeat("x", (i+j)%16)); err != nil {
					t.Errorf("并发保存失败: %v", err)
					return
				}
				_ = ms.Read()
			}
		}(i)
	}
	wg.Wait()
}

func TestNewMemorySystemDegradesOnInvalidFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, FileName), 0o700); err != nil {
		t.Fatal(err)
	}
	ms := NewMemorySystem(dir)
	if ms.available {
		t.Fatal("MEMORY.md 是目录时应降级")
	}
	if got := ms.Read(); got != "" {
		t.Errorf("降级实例 Read = %q", got)
	}
	if err := ms.Save("x"); !errors.Is(err, ErrStoreUnavailable) {
		t.Errorf("降级实例 Save = %v, want ErrStoreUnavailable", err)
	}
}
