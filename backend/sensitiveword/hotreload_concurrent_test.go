package sensitiveword

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	swd "github.com/kirklin/go-swd"
)

// 并发契约：热加载与 Check 交错时，任何一次检测都必须看到「完整旧词库」
// 或「完整新词库」，绝不能看到「旧词已删、新词未加」的残缺快照。
//
// 用两个探针把交错点钉死：B 先越过 reloadCustom 停在读引擎前，A 再把词库
// 换成只有新词的版本并停在两次 rebuild 之间。此时放行 B。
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

	// B：越过 reloadCustom，停在读引擎之前
	bAtCheck := make(chan struct{})
	bRelease := make(chan struct{})
	svc.checkProbe = func() { close(bAtCheck); <-bRelease }
	bResult := make(chan swd.Result, 1)
	go func() { bResult <- svc.Check("旧词alpha 新词beta") }()
	<-bAtCheck

	// 换词库：只留新词。Windows mtime 精度兜底。
	time.Sleep(1100 * time.Millisecond)
	if err := os.WriteFile(path, []byte("新词beta\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A：直接触发 reload，停在「新引擎已构造、尚未原子替换」
	aAtSwap := make(chan struct{})
	aRelease := make(chan struct{})
	svc.swapProbe = func() { close(aAtSwap); <-aRelease }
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
