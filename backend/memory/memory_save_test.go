package memory

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// 新建记忆生成 slug 文件名，且 GetMemory 能完整读回元数据与正文。
func TestSaveMemoryCreateAndGet(t *testing.T) {
	dir := t.TempDir()
	idx := filepath.Join(dir, "MEMORY.md")
	ms := &MemorySystem{memoryDir: dir, memoryIndex: idx}

	fn, err := ms.SaveMemory("", "My Pref", "描述一行", "正文内容")
	if err != nil {
		t.Fatalf("SaveMemory 失败: %v", err)
	}
	if fn != "my-pref.md" {
		t.Errorf("文件名=%q, want my-pref.md", fn)
	}
	if _, err := os.Stat(filepath.Join(dir, fn)); err != nil {
		t.Errorf("记忆文件未写出: %v", err)
	}

	m, ok := ms.GetMemory(fn)
	if !ok {
		t.Fatalf("GetMemory 找不到 %s", fn)
	}
	if m.Name != "My Pref" || m.Description != "描述一行" || m.Body != "正文内容" {
		t.Errorf("读回字段不符: %+v", m)
	}

	if got := ms.ListFiles(); len(got) != 1 {
		t.Errorf("ListFiles 长度=%d, want 1", len(got))
	}
}

// 编辑改名时应删除旧文件、写入新文件；未改名则不产生孤儿文件。
func TestSaveMemoryEditRenames(t *testing.T) {
	dir := t.TempDir()
	idx := filepath.Join(dir, "MEMORY.md")
	ms := &MemorySystem{memoryDir: dir, memoryIndex: idx}

	old, _ := ms.SaveMemory("", "My Pref", "d", "b")
	// 改名为不同 slug
	fn, _ := ms.SaveMemory(old, "My Pref Renamed", "d2", "b2")
	if fn != "my-pref-renamed.md" {
		t.Errorf("新文件名=%q, want my-pref-renamed.md", fn)
	}
	if _, err := os.Stat(filepath.Join(dir, old)); err == nil {
		t.Errorf("旧文件 %s 未被删除（残留孤儿文件）", old)
	}
	if m, ok := ms.GetMemory(fn); !ok || m.Body != "b2" {
		t.Errorf("改名后读回异常: ok=%v %+v", ok, m)
	}
	if got := ms.ListFiles(); len(got) != 1 {
		t.Errorf("改名后 ListFiles 长度=%d, want 1", len(got))
	}

	// 同名编辑不删文件
	fn2, _ := ms.SaveMemory(fn, "My Pref Renamed", "d3", "b3")
	if fn2 != fn {
		t.Errorf("同名编辑文件名变化: %q -> %q", fn, fn2)
	}
}

// 删除记忆后索引重建、文件消失；删除 MEMORY.md 或不存在文件应报错。
func TestDeleteMemoryAndGuards(t *testing.T) {
	dir := t.TempDir()
	idx := filepath.Join(dir, "MEMORY.md")
	ms := &MemorySystem{memoryDir: dir, memoryIndex: idx}

	fn, _ := ms.SaveMemory("", "Some Mem", "d", "b")
	if err := ms.DeleteMemory(fn); err != nil {
		t.Fatalf("DeleteMemory 失败: %v", err)
	}
	if _, ok := ms.GetMemory(fn); ok {
		t.Errorf("删除后 GetMemory 仍能找到")
	}
	if got := ms.ListFiles(); len(got) != 0 {
		t.Errorf("删除后 ListFiles 长度=%d, want 0", len(got))
	}

	// 不能删除索引文件
	if err := ms.DeleteMemory("MEMORY.md"); err == nil {
		t.Errorf("删除 MEMORY.md 应被拒绝")
	}
	// 不存在的文件
	if err := ms.DeleteMemory("ghost.md"); err == nil {
		t.Errorf("删除不存在文件应报错")
	}
}

// 记忆文件名必须落在 .memory/ 内：即便传入逃逸名也会被 slug 化限制。
func TestSaveMemoryStaysInDir(t *testing.T) {
	dir := t.TempDir()
	idx := filepath.Join(dir, "MEMORY.md")
	ms := &MemorySystem{memoryDir: dir, memoryIndex: idx}

	for _, name := range []string{`..\..\escaped`, "../../escaped", "/etc/passwd", ".."} {
		fn, err := ms.SaveMemory("", name, "d", "b")
		if err != nil {
			t.Fatalf("SaveMemory(%q) 报错: %v", name, err)
		}
		if strings.Contains(fn, "..") || filepath.IsAbs(fn) {
			t.Errorf("文件名 %q 含逃逸路径", fn)
		}
		if !strings.HasSuffix(fn, ".md") {
			t.Errorf("文件名 %q 缺少 .md 后缀", fn)
		}
	}
}

// 编辑改名撞上既有记忆：返回冲突错误，既有记忆内容不被覆盖。
func TestSaveMemoryRenameConflict(t *testing.T) {
	dir := t.TempDir()
	ms := &MemorySystem{memoryDir: dir, memoryIndex: filepath.Join(dir, "MEMORY.md")}

	a, _ := ms.SaveMemory("", "Alpha", "da", "ba")
	if _, err := ms.SaveMemory("", "Beta", "db", "bb"); err != nil {
		t.Fatal(err)
	}
	// 编辑 Beta 改名为 Alpha：撞名应报错
	if _, err := ms.SaveMemory("beta.md", "Alpha", "d", "b"); err == nil {
		t.Error("改名撞名应返回冲突错误")
	}
	// Alpha 内容未被覆盖
	m, ok := ms.GetMemory(a)
	if !ok || m.Body != "ba" || m.Description != "da" {
		t.Errorf("撞名后 Alpha 被覆盖: ok=%v %+v", ok, m)
	}
	if got := ms.ListFiles(); len(got) != 2 {
		t.Errorf("撞名后文件数=%d, want 2", len(got))
	}
}

// 并发 SaveMemory（opsMu 串行化复合操作）：全部落盘、无一丢失。
func TestSaveMemoryConcurrent(t *testing.T) {
	dir := t.TempDir()
	ms := &MemorySystem{memoryDir: dir, memoryIndex: filepath.Join(dir, "MEMORY.md")}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := ms.SaveMemory("", fmt.Sprintf("mem-%d", i), "d", "b"); err != nil {
				t.Errorf("并发 SaveMemory 失败: %v", err)
			}
		}(i)
	}
	wg.Wait()

	if got := ms.ListFiles(); len(got) != 8 {
		t.Errorf("并发写入后文件数=%d, want 8", len(got))
	}
}

// name 含换行与 "---" 时写入后元数据仍完整（frontmatter 结构不被破坏）。
func TestSaveMemorySanitizesFrontmatter(t *testing.T) {
	dir := t.TempDir()
	ms := &MemorySystem{memoryDir: dir, memoryIndex: filepath.Join(dir, "MEMORY.md")}

	fn, err := ms.SaveMemory("", "Bad\nName", "desc---ription", "body")
	if err != nil {
		t.Fatal(err)
	}
	m, ok := ms.GetMemory(fn)
	if !ok {
		t.Fatal("GetMemory 找不到写入的记忆")
	}
	if strings.ContainsAny(m.Name, "\r\n") || strings.Contains(m.Name, "---") {
		t.Errorf("name 未消毒: %q", m.Name)
	}
	if strings.ContainsAny(m.Description, "\r\n") || strings.Contains(m.Description, "---") {
		t.Errorf("description 未消毒: %q", m.Description)
	}
	if m.Body != "body" {
		t.Errorf("body 不应被消毒: %q", m.Body)
	}
}
