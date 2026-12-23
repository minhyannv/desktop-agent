package memory

import (
	"errors"
	"strings"
	"testing"

	"github.com/openai/openai-go/v3"
)

// 显式搜索是宽松模式：正文命中、但未达到自动注入相关性门槛的记忆也要能搜到，
// 并返回标题、摘要与更新时间。
func TestSearchMemoriesLooseAndSummary(t *testing.T) {
	ms := newTestMemory(t)
	if err := ms.SaveMemoryAt("项目约定", "接口命名统一使用驼峰风格", 1600000000); err != nil {
		t.Fatal(err)
	}
	if err := ms.SaveMemory("无关记忆", "今天天气不错"); err != nil {
		t.Fatal(err)
	}
	// "驼峰" 只出现在正文且是单个 CJK 二元组：严格模式（自动注入）会因
	// 标题未命中而过滤，显式搜索必须能返回。
	if got := ms.LoadMemories([]openai.ChatCompletionMessageParamUnion{openai.UserMessage("驼峰")}); got != "" {
		t.Fatalf("自动注入不应命中正文单词, got %q", got)
	}
	hits := ms.SearchMemories("驼峰", 5)
	if len(hits) != 1 {
		t.Fatalf("搜索命中数 = %d, want 1: %+v", len(hits), hits)
	}
	h := hits[0]
	if h.Title != "项目约定" || !strings.Contains(h.Preview, "驼峰") || h.UpdatedAt != 1600000000 {
		t.Errorf("命中字段不符: %+v", h)
	}
	if got := ms.SearchMemories("   ", 5); got != nil {
		t.Errorf("空查询应返回 nil, got %+v", got)
	}
	if got := ms.SearchMemories("不存在的词zzz", 5); len(got) != 0 {
		t.Errorf("无命中应返回空, got %+v", got)
	}
}

// 搜索结果受 limit 限制，默认 limit<=0 时最多返回 10 条。
func TestSearchMemoriesLimit(t *testing.T) {
	ms := newTestMemory(t)
	for i := 0; i < 12; i++ {
		if err := ms.SaveMemory("golang 记忆 "+string(rune('a'+i)), "golang 使用说明"); err != nil {
			t.Fatal(err)
		}
	}
	if got := ms.SearchMemories("golang", 3); len(got) != 3 {
		t.Errorf("limit=3 命中数 = %d", len(got))
	}
	if got := ms.SearchMemories("golang", 0); len(got) != 10 {
		t.Errorf("默认 limit 命中数 = %d, want 10", len(got))
	}
}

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

// SaveMemoryAt 保留备份恢复的更新时间，且不影响后续覆盖更新时间。
func TestSaveMemoryAtPreservesUpdatedAt(t *testing.T) {
	ms := newTestMemory(t)
	if err := ms.SaveMemoryAt("旧记忆", "正文", 1600000000); err != nil {
		t.Fatal(err)
	}
	e, ok := ms.GetMemory("旧记忆")
	if !ok || e.UpdatedAt != 1600000000 {
		t.Fatalf("GetMemory = %+v, ok=%v", e, ok)
	}
	sums := ms.ListSummaries()
	if len(sums) != 1 || sums[0].UpdatedAt != 1600000000 {
		t.Fatalf("ListSummaries = %+v", sums)
	}
	if err := ms.SaveMemoryAt("旧记忆", "新正文", 1700000000); err != nil {
		t.Fatal(err)
	}
	if e, _ := ms.GetMemory("旧记忆"); e.UpdatedAt != 1700000000 {
		t.Errorf("覆盖后 UpdatedAt = %d, want 1700000000", e.UpdatedAt)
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
	msgs := []openai.ChatCompletionMessageParamUnion{openai.UserMessage("保留 正文内容")}
	if err := ms.SaveMemory("新", "x"); !errors.Is(err, ErrDisabled) {
		t.Errorf("停用后 SaveMemory = %v, want ErrDisabled", err)
	}
	if err := ms.SaveMemoryAt("新", "x", 1); !errors.Is(err, ErrDisabled) {
		t.Errorf("停用后 SaveMemoryAt = %v, want ErrDisabled", err)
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
	if got := ms.SearchMemories("正文", 5); got != nil {
		t.Errorf("停用后 SearchMemories = %+v", got)
	}
	if got := ms.ReadIndex(); got != "" {
		t.Errorf("停用后 ReadIndex = %q", got)
	}
	if got := ms.LoadMemories(msgs); got != "" {
		t.Errorf("停用后 LoadMemories = %q", got)
	}

	ms.SetEnabled(true)
	if _, ok := ms.GetMemory("保留"); !ok {
		t.Error("重新启用后原有记忆应可读")
	}
	if got := ms.LoadMemories(msgs); got == "" {
		t.Error("重新启用后 LoadMemories 应恢复正常")
	}
}
