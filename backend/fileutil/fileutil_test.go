package fileutil

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWriteFileIsAtomicAndPrivate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "config.json")

	if err := WriteFile(path, []byte(`{"apiKey":"sk-secret"}`)); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != `{"apiKey":"sk-secret"}` {
		t.Fatalf("首次写入内容不对: %q, err=%v", data, err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != FilePerm {
			t.Errorf("文件权限 = %o, want %o", info.Mode().Perm(), FilePerm)
		}
		dinfo, err := os.Stat(filepath.Dir(path))
		if err != nil {
			t.Fatal(err)
		}
		if dinfo.Mode().Perm() != DirPerm {
			t.Errorf("目录权限 = %o, want %o", dinfo.Mode().Perm(), DirPerm)
		}
	}

	// 覆盖已存在文件：内容完整替换，且不留临时文件。
	if err := WriteFile(path, []byte("second")); err != nil {
		t.Fatalf("覆盖写失败: %v", err)
	}
	data, _ = os.ReadFile(path)
	if string(data) != "second" {
		t.Errorf("覆盖写内容 = %q", data)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Errorf("留下了临时文件 %s", e.Name())
		}
	}
}

func TestAppendFilePersistsAndRollsBack(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "session.jsonl")
	if err := AppendFile(path, []byte("line1\n")); err != nil {
		t.Fatalf("首次追加失败: %v", err)
	}
	if err := AppendFile(path, []byte("line2\n")); err != nil {
		t.Fatalf("再次追加失败: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "line1\nline2\n" {
		t.Fatalf("追加内容不对: %q, err=%v", data, err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != FilePerm {
			t.Errorf("文件权限 = %o, want %o", info.Mode().Perm(), FilePerm)
		}
	}
	// 目标为目录时打开失败，原目录不受影响。
	target := filepath.Join(dir, "as-dir")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := AppendFile(target, []byte("x")); err == nil {
		t.Error("目标是目录时应返回错误")
	}
}

func TestWriteFileReturnsErrorOnUnwritableTarget(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "as-dir")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(target, []byte("x")); err == nil {
		t.Error("目标是目录时应返回错误（供上层给真实回执）")
	}
}

// CleanTempFiles 只按 AtomicWrite 的临时命名约定（前导 "." 且含 ".tmp-"）
// 删除残留，其余文件一律保留。
func TestCleanTempFiles(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "sessions", "abc")
	if err := os.MkdirAll(nested, DirPerm); err != nil {
		t.Fatal(err)
	}

	// 残留临时文件（含嵌套目录里的）应删除，正常文件与名字相近但不符合约定的应保留。
	residue := map[string]bool{
		filepath.Join(root, ".config.json.tmp-1234567890"): true,
		filepath.Join(nested, ".session.json.tmp-42"):      true,
		filepath.Join(root, "config.json"):                 false,
		filepath.Join(root, ".hidden"):                     false, // 前导点但无 .tmp-
		filepath.Join(root, "notes.tmp-x"):                 false, // 有 .tmp- 但无前导点
		filepath.Join(root, ".memory.tmp"):                 false, // 无 "-"
		filepath.Join(root, "sub"):                         false, // 目录不删
	}
	for p := range residue {
		if strings.HasSuffix(p, "sub") {
			if err := os.MkdirAll(p, DirPerm); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.WriteFile(p, []byte("x"), FilePerm); err != nil {
			t.Fatal(err)
		}
	}

	CleanTempFiles(root)

	for p, wantGone := range residue {
		_, err := os.Stat(p)
		gone := os.IsNotExist(err)
		if gone != wantGone {
			t.Errorf("%s 存在=%v, want 残留被删=%v", p, !gone, wantGone)
		}
	}
}

func TestWriteStringCreatesParentAndOverwrites(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "dir", "note.txt")
	if err := WriteString(path, "第一版"); err != nil {
		t.Fatalf("WriteString: %v", err)
	}
	if err := WriteString(path, "第二版"); err != nil {
		t.Fatalf("覆盖写失败: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "第二版" {
		t.Errorf("内容 = %q", data)
	}
}
