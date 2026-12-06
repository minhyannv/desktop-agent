package safego

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

// syncBuf 让 slog 在后台 goroutine 写、测试 goroutine 读时不产生 data race。
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// panic 被吞掉：任务正常结束，测试进程不崩溃。
func TestGoSwallowsPanic(t *testing.T) {
	done := make(chan struct{})
	Go("test.panic", func() {
		defer close(done) // fn 内部 defer 必须照常执行
		panic("boom")
	})
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("带 panic 的任务未结束")
	}
}

// 无 panic 时 fn 完整执行。
func TestGoRunsNormally(t *testing.T) {
	done := make(chan int, 1)
	Go("test.normal", func() { done <- 42 })
	select {
	case got := <-done:
		if got != 42 {
			t.Errorf("got %d, want 42", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("正常任务未执行")
	}
}

// panic 发生在 fn 内部的 defer 之前时，调用方传入的清理 defer 仍执行
// （wg.Done / close(done) / 归还名额都依赖这一点）。
func TestGoRunsInnerDefersOnPanic(t *testing.T) {
	const n = 5
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		Go("test.defers", func() {
			defer wg.Done()
			panic(errors.New("fail"))
		})
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("panic 后内部 defer 未执行，Wait 卡死")
	}
}

// panic 被记录：日志必须含任务名、panic 值与调用栈；以日志出现作为
// recover 完成的同步点（fn 里的 defer 先于外层 recover 执行）。
func TestGoLogsPanicWithNameAndStack(t *testing.T) {
	old := slog.Default()
	buf := &syncBuf{}
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, nil)))
	defer slog.SetDefault(old)

	Go("ui.example", func() { panic("logged-boom") })

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !strings.Contains(buf.String(), "logged-boom") {
		time.Sleep(5 * time.Millisecond)
	}
	got := buf.String()
	for _, want := range []string{"ui.example", "logged-boom", "stack=", "safego.Go"} {
		if !strings.Contains(got, want) {
			t.Errorf("panic 日志缺少 %q，实际日志：%s", want, got)
		}
	}
}

// 并发多任务：一个 panic 不影响其余任务完成。
func TestGoPanicDoesNotAffectPeers(t *testing.T) {
	var ok sync.WaitGroup
	ok.Add(3)
	Go("test.peer-panic", func() { panic("one fails") })
	for i := 0; i < 3; i++ {
		Go("test.peer-ok", func() { defer ok.Done() })
	}
	done := make(chan struct{})
	go func() { ok.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("一个任务的 panic 影响了其他任务")
	}
}
