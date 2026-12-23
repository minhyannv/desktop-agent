package keychain

import (
	"bytes"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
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

	// 损坏文件应被备份保留，随后 Set 写入新文件不会覆盖原始损坏数据。
	if data, err := os.ReadFile(path + ".corrupt"); err != nil || string(data) != "{not-json" {
		t.Fatalf("损坏文件未备份保留: data=%q err=%v", data, err)
	}
	if err := store.Set("fixed", "ok"); err != nil {
		t.Fatalf("损坏后 Set 失败: %v", err)
	}
	got, err = store.Get("fixed")
	if err != nil || got != "ok" {
		t.Fatalf("修复后 Get = %q, err=%v", got, err)
	}
	if data, err := os.ReadFile(path + ".corrupt"); err != nil || string(data) != "{not-json" {
		t.Fatalf("写入后损坏备份不应被覆盖: data=%q err=%v", data, err)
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

func TestNewCachesSystemProbePerService(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("仅 Linux 使用 secret-tool 探测")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	calls := filepath.Join(dir, "calls.log")
	storeDir := filepath.Join(dir, "store")
	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := `#!/usr/bin/env bash
echo "$@" >> "` + calls + `"
cmd="$1"
shift
svc=""; acct=""
while [ $# -gt 0 ]; do
  case "$1" in
    service) svc="$2"; shift 2;;
    account) acct="$2"; shift 2;;
    *) shift;;
  esac
done
f="` + storeDir + `/${svc}_${acct}"
case "$cmd" in
  store) cat > "$f";;
  lookup) [ -f "$f" ] && cat "$f" || exit 1;;
  clear) rm -f "$f";;
esac
`
	stub := filepath.Join(binDir, "secret-tool")
	if err := os.WriteFile(stub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	service := "desktop-agent-probe-cache-test-" + filepath.Base(dir)
	s1 := New(service, filepath.Join(dir, "fallback.json"))
	s2 := New(service, filepath.Join(dir, "fallback.json"))
	if s1.Kind() != "system" || s2.Kind() != "system" {
		t.Fatalf("Kinds = %q / %q, want system", s1.Kind(), s2.Kind())
	}
	data, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	// 只应有第一次探测的 store/lookup/clear 三次调用。
	var count atomic.Int64
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line != "" {
			count.Add(1)
		}
	}
	if count.Load() != 3 {
		t.Fatalf("系统钥匙串探测调用次数 = %d, want 3（第二次应命中缓存）\n%s", count.Load(), data)
	}
}
