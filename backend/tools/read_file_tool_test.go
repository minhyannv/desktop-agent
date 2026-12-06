package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TOCTOU：路径在 Stat 与读取之间被替换（删旧文件 + rename 新文件换 inode），
// 单句柄实现必须读回打开时绑定的那个文件，而不是替换后的内容。
func TestReadFileBytesSurvivesPathSwapAfterStat(t *testing.T) {
	dir := t.TempDir()
	abs := filepath.Join(dir, "target.txt")
	if err := os.WriteFile(abs, []byte("SAFE"), 0o600); err != nil {
		t.Fatal(err)
	}

	swapped := false
	data, err := readFileBytes(abs, maxReadFileSize, func() {
		swapped = true
		tmp := filepath.Join(dir, "replacement.txt")
		if err := os.WriteFile(tmp, []byte("PWNED"), 0o600); err != nil {
			t.Error(err)
			return
		}
		_ = os.Remove(abs)
		// Windows 上目标文件已被 fd 打开时 rename 会失败（Access is denied），
		// 这恰是单句柄修复的额外保障；忽略错误，读回 SAFE 即可。
		// 若实现退回两步式（无 fd 占用），rename 成功、读到 PWNED，测试变红。
		_ = os.Rename(tmp, abs)
	})
	if err != nil {
		t.Fatalf("readFileBytes: %v", err)
	}
	if !swapped {
		t.Fatal("探针未触发，测试无效")
	}
	// 修复后：句柄绑定打开时的 inode，路径替换后仍读到原始内容。
	if string(data) != "SAFE" {
		t.Errorf("路径替换后应读回打开时的 SAFE，实际 %q", data)
	}
}

// 体积上限必须在读取前生效，且错误文案给出分段读取指引。
func TestReadFileBytesRejectsOversize(t *testing.T) {
	dir := t.TempDir()
	abs := filepath.Join(dir, "big.txt")
	if err := os.WriteFile(abs, []byte(strings.Repeat("x", 1024)), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := readFileBytes(abs, 16, nil)
	if err == nil || !strings.Contains(err.Error(), "file too large") {
		t.Errorf("超限文件应被拒绝并给出指引，got %v", err)
	}
}

// Stat 通过后、读取之前，文件经同一 inode 追加暴涨（不是换路径）：
// f.Stat 看到的还是旧大小，但 LimitReader 卡在 limit+1，读后检查必须判定超限，
// 绝不能把暴涨后的大文件整段载入内存/返回。
func TestReadFileBytesCapsGrowingFile(t *testing.T) {
	dir := t.TempDir()
	abs := filepath.Join(dir, "growing.txt")
	if err := os.WriteFile(abs, []byte("small"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := readFileBytes(abs, 16, func() {
		f, ferr := os.OpenFile(abs, os.O_WRONLY|os.O_APPEND, 0)
		if ferr != nil {
			t.Error(ferr)
			return
		}
		_, _ = f.WriteString(strings.Repeat("y", 4096))
		_ = f.Close()
	})
	if err == nil || !strings.Contains(err.Error(), "file too large") {
		t.Errorf("文件在 Stat 后暴涨，必须判定超限，got %v", err)
	}
}
