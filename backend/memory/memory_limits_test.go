package memory

import (
	"errors"
	"strings"
	"testing"
)

// 新建达到总条数上限后拒绝新标题；覆盖已有标题不受上限影响，删除后可再新建。
func TestSaveMemoryLimitRejectsNewTitlesOnly(t *testing.T) {
	ms := newTestMemory(t)
	old := maxEntries
	maxEntries = 2
	t.Cleanup(func() { maxEntries = old })

	if err := ms.SaveMemory("a", "1"); err != nil {
		t.Fatal(err)
	}
	if err := ms.SaveMemory("b", "2"); err != nil {
		t.Fatal(err)
	}
	// 大小写不同的同名标题视为覆盖，不受上限影响。
	if err := ms.SaveMemory("A", "1-updated"); err != nil {
		t.Fatalf("覆盖已有标题不应受限: %v", err)
	}
	if err := ms.SaveMemory("c", "3"); !errors.Is(err, ErrLimitReached) {
		t.Fatalf("超出上限错误 = %v, want ErrLimitReached", err)
	}
	if err := ms.DeleteMemory("b"); err != nil {
		t.Fatal(err)
	}
	if err := ms.SaveMemory("c", "3"); err != nil {
		t.Fatalf("删除后应可新建: %v", err)
	}
}

// 总容量上限：新写入或覆盖后全部记忆的估算渲染容量不得超过 maxMemoryBytes；
// 覆盖已有标题会替换旧条目容量，被拒写入不破坏旧内容，删除后释放容量。
func TestSaveMemoryCapacityLimit(t *testing.T) {
	ms := newTestMemory(t)
	old := maxMemoryBytes
	maxMemoryBytes = 400
	t.Cleanup(func() { maxMemoryBytes = old })

	if err := ms.SaveMemory("a", strings.Repeat("x", 200)); err != nil { // 64+1+200=265
		t.Fatal(err)
	}
	if err := ms.SaveMemory("b", strings.Repeat("x", 60)); err != nil { // 64+1+60=125，合计 390
		t.Fatal(err)
	}
	if err := ms.SaveMemory("c", "x"); !errors.Is(err, ErrCapacityReached) {
		t.Fatalf("超出总容量错误 = %v, want ErrCapacityReached", err)
	} else if !strings.Contains(err.Error(), "容量") {
		t.Errorf("错误应说明是容量超限: %v", err)
	}
	// 覆盖已有标题同样受容量约束，被拒时保留旧正文。
	if err := ms.SaveMemory("a", strings.Repeat("x", 300)); !errors.Is(err, ErrCapacityReached) {
		t.Fatalf("覆盖超出总容量错误 = %v, want ErrCapacityReached", err)
	}
	if e, ok := ms.GetMemory("a"); !ok || len(e.Body) != 200 {
		t.Errorf("被拒覆盖不应改动旧记忆: ok=%v len=%d", ok, len(e.Body))
	}
	// 缩短已有记忆后释放容量，可写入新条目。
	if err := ms.SaveMemory("a", strings.Repeat("x", 100)); err != nil { // 替换后合计 64+1+100+125=290
		t.Fatalf("缩短覆盖应成功: %v", err)
	}
	if err := ms.SaveMemory("c", "x"); err != nil { // 合计 290+66=356
		t.Fatalf("释放容量后应可新建: %v", err)
	}
	if err := ms.DeleteMemory("b"); err != nil {
		t.Fatal(err)
	}
	if err := ms.SaveMemory("d", strings.Repeat("x", 20)); err != nil {
		t.Fatalf("删除后应释放容量: %v", err)
	}
}

// 同标题覆盖更新正文并保持原有文件顺序；新标题追加到末尾。
func TestSaveMemoryOverwriteKeepsFileOrder(t *testing.T) {
	ms := newTestMemory(t)
	for _, title := range []string{"第一条", "第二条", "第三条"} {
		if err := ms.SaveMemory(title, "正文"); err != nil {
			t.Fatal(err)
		}
	}
	if err := ms.SaveMemory("第二条", "新正文"); err != nil {
		t.Fatal(err)
	}
	if e, ok := ms.GetMemory("第二条"); !ok || e.Body != "新正文" {
		t.Fatalf("覆盖后 GetMemory = %+v ok=%v", e, ok)
	}
	var titles []string
	for _, e := range ms.ListEntries() {
		titles = append(titles, e.Title)
	}
	if want := []string{"第一条", "第二条", "第三条"}; len(titles) != len(want) || titles[0] != want[0] || titles[1] != want[1] || titles[2] != want[2] {
		t.Errorf("覆盖后顺序 = %v, want %v", titles, want)
	}
}

// 总开关关闭后读写与注入全部短路，已有数据保持不变，重新开启即恢复。
func TestSetEnabledDisablesMemory(t *testing.T) {
	ms := newTestMemory(t)
	if err := ms.SaveMemory("保留", "正文内容"); err != nil {
		t.Fatal(err)
	}
	ms.SetEnabled(false)
	if ms.Enabled() {
		t.Fatal("SetEnabled(false) 后 Enabled 应为 false")
	}
	if err := ms.SaveMemory("新", "x"); !errors.Is(err, ErrDisabled) {
		t.Errorf("停用后 SaveMemory = %v, want ErrDisabled", err)
	}
	if err := ms.DeleteMemory("保留"); !errors.Is(err, ErrDisabled) {
		t.Errorf("停用后 DeleteMemory = %v, want ErrDisabled", err)
	}
	if _, ok := ms.GetMemory("保留"); ok {
		t.Error("停用后 GetMemory 应返回 false")
	}
	if _, ok := ms.LookupMemory("保留"); ok {
		t.Error("停用后 LookupMemory 应返回 false")
	}
	if len(ms.ListEntries()) != 0 || len(ms.ListSummaries()) != 0 {
		t.Error("停用后列表应为空")
	}
	if got := ms.ReadIndex(); got != "" {
		t.Errorf("停用后 ReadIndex = %q", got)
	}
	if got := ms.LoadMemories(); got != "" {
		t.Errorf("停用后 LoadMemories = %q", got)
	}

	ms.SetEnabled(true)
	if _, ok := ms.GetMemory("保留"); !ok {
		t.Error("重新启用后原有记忆应可读")
	}
	if got := ms.LoadMemories(); got == "" {
		t.Error("重新启用后 LoadMemories 应恢复正常")
	}
}
