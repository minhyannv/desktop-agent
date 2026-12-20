package sensitiveword

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	swd "github.com/kirklin/go-swd"
)

// TestConcurrentCheckNeverSeesPartialDict 断言热加载与 Check 交错时，检测只看到完整旧词库或完整新词库。
// 用两个探针钉死交错点：B 越过 reloadCustom 停在读引擎前，A 替换词库并停在新引擎构造完成、原子替换之前。
// 此时放行 B，验证不会漏检。
func TestConcurrentCheckNeverSeesPartialDict(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sensitive-words.txt")
	if err := os.WriteFile(path, []byte("旧词alpha\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc := newTestService(t, path)
	svc.SetEnabled(true)
	if !svc.Check("旧词alpha").Hit() {
		t.Fatal("初始词库未加载")
	}

	// B：越过 reloadCustom，停在读引擎之前。
	bAtCheck := make(chan struct{})
	bRelease := make(chan struct{})
	setProbe(t, &checkProbe, func() { close(bAtCheck); <-bRelease })
	bResult := make(chan swd.Result, 1)
	go func() { bResult <- svc.Check("旧词alpha 新词beta") }()
	<-bAtCheck

	// 换词库：只留新词。Windows mtime 精度兜底。
	time.Sleep(1100 * time.Millisecond)
	if err := os.WriteFile(path, []byte("新词beta\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A：直接触发 reload，停在「新引擎已构造、尚未原子替换」。
	aAtSwap := make(chan struct{})
	aRelease := make(chan struct{})
	setProbe(t, &swapProbe, func() { close(aAtSwap); <-aRelease })
	aDone := make(chan struct{})
	go func() { svc.reloadCustom(); close(aDone) }()
	<-aAtSwap

	close(bRelease)
	r := <-bResult
	if !r.Hit() {
		t.Error("交错时漏检：旧词已删、新词未加，两个词都没命中")
	}

	close(aRelease)
	<-aDone
}

// setProbe 注入测试探针并在用例结束时复位，避免影响其他用例。
func setProbe(t *testing.T, slot *atomic.Pointer[func()], fn func()) {
	t.Helper()
	slot.Store(&fn)
	t.Cleanup(func() { slot.Store(nil) })
}
