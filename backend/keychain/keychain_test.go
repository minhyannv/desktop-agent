package keychain

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestFileStoreSetGetDelete(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "keychain.json")
	store := NewFileStore(path)

	if store.Kind() != "file" {
		t.Fatalf("Kind() = %q, want file", store.Kind())
	}
	if !store.Available() {
		t.Fatal("文件存储在配置路径后应可用")
	}

	// 空存储返回空字符串且无错误。
	got, err := store.Get("missing")
	if err != nil || got != "" {
		t.Fatalf("读取不存在条目 = %q, err=%v", got, err)
	}

	if err := store.Set("alpha", "secret-1"); err != nil {
		t.Fatalf("Set 失败: %v", err)
	}
	got, err = store.Get("alpha")
	if err != nil || got != "secret-1" {
		t.Fatalf("Get = %q, err=%v", got, err)
	}

	if err := store.Set("alpha", "secret-2"); err != nil {
		t.Fatalf("覆盖 Set 失败: %v", err)
	}
	got, _ = store.Get("alpha")
	if got != "secret-2" {
		t.Fatalf("覆盖后 Get = %q", got)
	}

	if err := store.Delete("alpha"); err != nil {
		t.Fatalf("Delete 失败: %v", err)
	}
	got, err = store.Get("alpha")
	if err != nil || got != "" {
		t.Fatalf("删除后 Get = %q, err=%v", got, err)
	}
	// 删除不存在的条目应幂等。
	if err := store.Delete("alpha"); err != nil {
		t.Fatalf("重复 Delete 失败: %v", err)
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("文件权限 = %o, want 600", info.Mode().Perm())
		}
		dinfo, err := os.Stat(filepath.Dir(path))
		if err != nil {
			t.Fatal(err)
		}
		if dinfo.Mode().Perm() != 0o700 {
			t.Errorf("目录权限 = %o, want 700", dinfo.Mode().Perm())
		}
	}
}

func TestFileStoreEmptySecretAndReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keychain.json")
	store := NewFileStore(path)

	if err := store.Set("empty", ""); err != nil {
		t.Fatalf("写入空 secret 失败: %v", err)
	}
	got, err := store.Get("empty")
	if err != nil || got != "" {
		t.Fatalf("空 secret Get = %q, err=%v", got, err)
	}

	if err := store.Set("beta", "value"); err != nil {
		t.Fatal(err)
	}
	// 新实例重新加载同一路径应读到相同内容。
	reloaded := NewFileStore(path)
	got, err = reloaded.Get("beta")
	if err != nil || got != "value" {
		t.Fatalf("重载后 Get = %q, err=%v", got, err)
	}
	got, err = reloaded.Get("empty")
	if err != nil || got != "" {
		t.Fatalf("重载后空值 Get = %q, err=%v", got, err)
	}
}

func TestFileStoreCorruptFileDegrades(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "keychain.json")
	if err := os.WriteFile(path, []byte("{not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	store := NewFileStore(path, logger)

	got, err := store.Get("any")
	if err != nil || got != "" {
		t.Fatalf("损坏文件 Get = %q, err=%v", got, err)
	}
	if !strings.Contains(logs.String(), "损坏") {
		t.Fatalf("损坏文件应记录 warn，日志 = %q", logs.String())
	}

	// 损坏后仍可写入并覆盖修复。
	if err := store.Set("fixed", "ok"); err != nil {
		t.Fatalf("损坏后 Set 失败: %v", err)
	}
	got, err = store.Get("fixed")
	if err != nil || got != "ok" {
		t.Fatalf("修复后 Get = %q, err=%v", got, err)
	}
	// secret 不应出现在日志中。
	if strings.Contains(logs.String(), "ok") && strings.Contains(logs.String(), "secret") {
		t.Errorf("日志不应泄露 secret: %s", logs.String())
	}
}

func TestFileStoreErrors(t *testing.T) {
	if _, err := NewFileStore("").Get("a"); err == nil {
		t.Error("未配置路径 Get 应报错")
	}
	store := NewFileStore(filepath.Join(t.TempDir(), "k.json"))
	if _, err := store.Get(""); err == nil {
		t.Error("空 account Get 应报错")
	}
	if err := store.Set("", "x"); err == nil {
		t.Error("空 account Set 应报错")
	}
	if err := store.Delete(""); err == nil {
		t.Error("空 account Delete 应报错")
	}
}
