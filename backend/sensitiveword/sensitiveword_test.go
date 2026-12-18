package sensitiveword

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func newTestService(t *testing.T, customPath string) *Service {
	t.Helper()
	svc := New(customPath)
	if svc.engine.Load() != nil {
		t.Fatal("New 不应加载内置词库（应在首次启用/检测时懒加载）")
	}
	return svc
}

func TestLazyLoadBuiltinDict(t *testing.T) {
	svc := newTestService(t, "")
	// 关闭状态检测：不命中也不加载引擎。
	if r := svc.Check("赌博色情测试"); r.Hit() {
		t.Fatal("关闭时不应命中")
	}
	if svc.engine.Load() != nil {
		t.Fatal("关闭状态检测不应触发词库加载")
	}
	// 首次启用加载词库。
	svc.SetEnabled(true)
	engine := svc.engine.Load()
	if engine == nil || engine.Len() < 10000 {
		t.Fatalf("启用后内置词库加载异常: %v", engine)
	}
}

func TestCheckLazyLoadsWhenEnabledWithoutSetEnabled(t *testing.T) {
	svc := newTestService(t, "")
	svc.enabled.Store(true) // 模拟配置直接开启开关，引擎尚未加载
	r := svc.Check("法轮功")
	if !r.Hit() {
		t.Fatal("首次检测应懒加载并命中内置敏感词")
	}
	if svc.engine.Load() == nil {
		t.Fatal("Check 后应已加载引擎")
	}
}

func TestConcurrentFirstCheckLoadsOnce(t *testing.T) {
	svc := newTestService(t, "")
	svc.enabled.Store(true)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if r := svc.Check("法轮功"); !r.Hit() {
				t.Error("并发首次检测应命中")
			}
		}()
	}
	wg.Wait()
	if svc.engine.Load() == nil {
		t.Fatal("并发首次检测后引擎应已加载")
	}
}

func TestCheckDisabled(t *testing.T) {
	svc := newTestService(t, "")
	if r := svc.Check("赌博色情测试"); r.Hit() {
		t.Fatal("关闭时不应命中")
	}
}

func TestCheckEnabledWithCustomDict(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sensitive-words.txt")
	if err := os.WriteFile(path, []byte("# 注释\n内部代号xyz998\n赌博\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc := newTestService(t, path)
	svc.SetEnabled(true)

	r := svc.Check("这段话里有内部代号xyz998出现")
	if !r.Hit() {
		t.Fatal("自定义词应命中")
	}
	found := false
	for _, m := range r.Matches {
		if m.Word == "内部代号xyz998" {
			found = true
		}
	}
	if !found {
		t.Fatalf("命中词列表应包含自定义词, got %v", r.Matches)
	}

	if r := svc.Check("干净文本abc123"); r.Hit() {
		t.Fatal("干净文本不应命中")
	}
}

func TestCustomDictHotReload(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sensitive-words.txt")
	if err := os.WriteFile(path, []byte("旧词alpha\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc := newTestService(t, path)
	svc.SetEnabled(true)

	if r := svc.Check("旧词alpha出现"); !r.Hit() {
		t.Fatal("初始自定义词应命中")
	}

	// 热更新：替换词库内容（mtime 变化）。
	time.Sleep(1100 * time.Millisecond) // Windows mtime 精度兜底。
	if err := os.WriteFile(path, []byte("新词beta\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if r := svc.Check("新词beta出现"); !r.Hit() {
		t.Fatal("热加载后新词应命中")
	}
	if r := svc.Check("旧词alpha出现"); r.Hit() {
		t.Fatal("旧词应已移除")
	}
}

func TestReadWordsFormat(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "w.txt")
	content := "# 全行注释\n词一\n\n  词二  \n词三 # 行尾注释保留原词\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	words, err := readWords(path)
	if err != nil {
		t.Fatal(err)
	}
	// 行尾注释不剥离：一行一词的朴素语义。
	want := []string{"词一", "词二", "词三 # 行尾注释保留原词"}
	if len(words) != len(want) {
		t.Fatalf("got %v, want %v", words, want)
	}
	for i := range want {
		if words[i] != want[i] {
			t.Fatalf("got %v, want %v", words, want)
		}
	}
	if strings.Contains(strings.Join(words, ","), "全行注释") {
		t.Fatal("全行注释不应加载")
	}
}
