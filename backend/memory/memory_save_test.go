package memory

// 记忆子系统的行为测试：全部跑真实 SQLite（t.TempDir 下的 memory.db），
// 覆盖新建/改名/删除、保留名守卫、凭据遮蔽、并发写、索引上限、
// BM25 注入链路、分词口径与 UTF-8 截断。

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/openai/openai-go/v3"
)

// newTestMemory 打开真实 SQLite 测试库。打开失败会降级为 st == nil 的
// 空系统，后续所有写断言只会因 ErrStoreUnavailable 假阴性，故直接终止。
func newTestMemory(t *testing.T) *MemorySystem {
	t.Helper()
	ms := NewMemorySystem(t.TempDir())
	if ms.st == nil {
		t.Fatal("测试记忆库打开失败（降级模式），后续断言会是假阴性")
	}
	// Windows 上不关闭句柄会导致 TempDir 清理失败。
	t.Cleanup(ms.Close)
	return ms
}

// 新建记忆生成 slug id（无 .md 后缀），GetMemory 能完整读回。
func TestSaveMemoryCreateAndGet(t *testing.T) {
	ms := newTestMemory(t)

	id, err := ms.SaveMemory("", "My Pref", "标题", "正文")
	if err != nil {
		t.Fatalf("SaveMemory 失败: %v", err)
	}
	if id != "my-pref" {
		t.Errorf("id = %q, want my-pref（slug，无 .md 后缀）", id)
	}
	m, ok := ms.GetMemory(id)
	if !ok {
		t.Fatalf("GetMemory 找不到 %s", id)
	}
	if m.Filename != "my-pref" || m.Title != "标题" || m.Body != "正文" {
		t.Errorf("读回字段不符: %+v", m)
	}
	if got := ms.ListFiles(); len(got) != 1 {
		t.Errorf("ListFiles 长度 = %d, want 1", len(got))
	}
}

// 编辑改名 = 先存新条目再删旧条目；同名编辑原地覆盖，不产生孤儿。
func TestSaveMemoryEditRenames(t *testing.T) {
	ms := newTestMemory(t)

	old, err := ms.SaveMemory("", "My Pref", "t1", "b1")
	if err != nil {
		t.Fatal(err)
	}
	newID, err := ms.SaveMemory(old, "My Pref Renamed", "t2", "b2")
	if err != nil {
		t.Fatal(err)
	}
	if newID != "my-pref-renamed" {
		t.Errorf("改名后 id = %q, want my-pref-renamed", newID)
	}
	if _, ok := ms.GetMemory(old); ok {
		t.Errorf("旧 id %q 改名后仍存在（孤儿条目）", old)
	}
	if m, ok := ms.GetMemory(newID); !ok || m.Body != "b2" {
		t.Errorf("改名后读回异常: ok=%v %+v", ok, m)
	}
	if got := ms.ListFiles(); len(got) != 1 {
		t.Errorf("改名后 ListFiles 长度 = %d, want 1", len(got))
	}

	// 同名编辑：id 不变，内容覆盖
	same, err := ms.SaveMemory(newID, "My Pref Renamed", "t3", "b3")
	if err != nil {
		t.Fatal(err)
	}
	if same != newID {
		t.Errorf("同名编辑 id 变化: %q -> %q", newID, same)
	}
	if m, _ := ms.GetMemory(same); m.Title != "t3" || m.Body != "b3" {
		t.Errorf("同名覆盖未生效: %+v", m)
	}
}

// 空名经 slugify 回退 memory，与保留名同路拦截：MEMORY 索引不可被覆盖。
func TestSaveMemoryRejectsReservedID(t *testing.T) {
	ms := newTestMemory(t)
	for _, name := range []string{"", "..", ".", "   ", "memory", "MEMORY"} {
		if _, err := ms.SaveMemory("", name, "t", "b"); !errors.Is(err, os.ErrInvalid) {
			t.Errorf("SaveMemory(%q) 错误 = %v, want os.ErrInvalid", name, err)
		}
	}
	if got := ms.ListFiles(); len(got) != 0 {
		t.Errorf("被拒写入后仍有 %d 条记忆", len(got))
	}
}

// 凭据遮蔽收口在 SaveMemory：title/body 的密钥形态不落库。
func TestSaveMemoryRedactsSecrets(t *testing.T) {
	ms := newTestMemory(t)

	title := "部署凭据 bearer abc.def-ghi_jkl"
	body := "api_key: super-secret-123\n备用 sk-abcdefghijklmnop99\n正文安全内容"
	id, err := ms.SaveMemory("", "creds", title, body)
	if err != nil {
		t.Fatal(err)
	}
	m, _ := ms.GetMemory(id)
	for _, leak := range []string{"abc.def-ghi_jkl", "super-secret-123", "abcdefghijklmnop99"} {
		if strings.Contains(m.Title+m.Body, leak) {
			t.Errorf("凭据 %q 泄漏进存储: title=%q body=%q", leak, m.Title, m.Body)
		}
	}
	if !strings.Contains(m.Title, "[REDACTED]") || !strings.Contains(m.Body, "[REDACTED]") {
		t.Errorf("遮蔽标记缺失: title=%q body=%q", m.Title, m.Body)
	}
	if !strings.Contains(m.Body, "正文安全内容") {
		t.Error("非凭据内容不应被改写")
	}
}

// 删除幂等（不存在返回 nil）、MEMORY 保留名拒绝、.md 后缀容错。
func TestDeleteMemory(t *testing.T) {
	ms := newTestMemory(t)

	id, err := ms.SaveMemory("", "Some Mem", "t", "b")
	if err != nil {
		t.Fatal(err)
	}
	if err := ms.DeleteMemory(id); err != nil {
		t.Fatalf("DeleteMemory 失败: %v", err)
	}
	if _, ok := ms.GetMemory(id); ok {
		t.Error("删除后 GetMemory 仍能找到")
	}
	if got := ms.ListFiles(); len(got) != 0 {
		t.Errorf("删除后 ListFiles 长度 = %d, want 0", len(got))
	}

	// 幂等：重复删、删不存在均不报错
	if err := ms.DeleteMemory(id); err != nil {
		t.Errorf("重复删除应幂等, got %v", err)
	}
	if err := ms.DeleteMemory("ghost"); err != nil {
		t.Errorf("删除不存在的记忆应幂等, got %v", err)
	}

	// .md 后缀容错：旧 UI 传展示名也能删到
	id2, err := ms.SaveMemory("", "Again", "t", "b")
	if err != nil {
		t.Fatal(err)
	}
	if err := ms.DeleteMemory(id2 + ".md"); err != nil {
		t.Fatalf("带 .md 删除失败: %v", err)
	}
	if _, ok := ms.GetMemory(id2); ok {
		t.Error(".md 后缀删除未生效")
	}

	// 保留名与无效名拒绝：MEMORY.md / 空名 / ".." 都归一到 memory 被拦
	for _, name := range []string{"MEMORY.md", "", ".."} {
		if err := ms.DeleteMemory(name); !errors.Is(err, os.ErrInvalid) {
			t.Errorf("DeleteMemory(%q) 错误 = %v, want os.ErrInvalid", name, err)
		}
	}
}

// 并发 SaveMemory：SQLite 事务串行化，8 条全部落库无一丢失。
func TestSaveMemoryConcurrent(t *testing.T) {
	ms := newTestMemory(t)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := ms.SaveMemory("", fmt.Sprintf("mem-%d", i), "t", "b"); err != nil {
				t.Errorf("并发 SaveMemory 失败: %v", err)
			}
		}(i)
	}
	wg.Wait()
	if got := ms.ListFiles(); len(got) != 8 {
		t.Errorf("并发写入后记忆数 = %d, want 8", len(got))
	}
}

// ReadIndex 只列最近 maxIndex 条：防系统提示随记忆数线性膨胀。
func TestReadIndexCapsAtMaxIndex(t *testing.T) {
	ms := newTestMemory(t)
	for i := 0; i < maxIndex+5; i++ {
		if _, err := ms.SaveMemory("", fmt.Sprintf("mem-%02d", i), fmt.Sprintf("标题%02d", i), "b"); err != nil {
			t.Fatalf("写入第 %d 条失败: %v", i, err)
		}
	}
	lines := strings.Split(ms.ReadIndex(), "\n")
	if len(lines) != maxIndex {
		t.Errorf("ReadIndex 行数 = %d, want %d", len(lines), maxIndex)
	}
	for i, line := range lines {
		if !strings.HasPrefix(line, "- mem-") || !strings.Contains(line, " — 标题") {
			t.Errorf("第 %d 行索引格式异常: %q", i, line)
		}
	}
}

// 检索链路端到端：含独特词的记忆按 BM25 命中注入，无关查询不注入噪音。
func TestLoadMemoriesInjectsMatches(t *testing.T) {
	ms := newTestMemory(t)
	if _, err := ms.SaveMemory("", "zanzibar-notes", "桑给巴尔笔记", "关于 zanzibar 岛的旅行记录"); err != nil {
		t.Fatal(err)
	}
	if _, err := ms.SaveMemory("", "cooking", "烹饪偏好", "我爱吃辣"); err != nil {
		t.Fatal(err)
	}

	hit := ms.LoadMemories(context.Background(), []openai.ChatCompletionMessageParamUnion{
		openai.UserMessage("告诉我 zanzibar 的攻略"),
	})
	if !strings.Contains(hit, "<relevant_memories>") || !strings.Contains(hit, "桑给巴尔笔记") {
		t.Errorf("相关查询未注入命中记忆: %q", hit)
	}

	miss := ms.LoadMemories(context.Background(), []openai.ChatCompletionMessageParamUnion{
		openai.UserMessage("今天天气怎么样"),
	})
	if miss != "" {
		t.Errorf("无关查询不应注入: %q", miss)
	}
}

// 检索只看最新一条用户消息：更早输入能命中的记忆，
// 当前输入查不到就不注入，不回看对话历史。
func TestLoadMemoriesOnlyQueriesLatestInput(t *testing.T) {
	ms := newTestMemory(t)
	if _, err := ms.SaveMemory("", "zanzibar-notes", "桑给巴尔笔记", "关于 zanzibar 岛的旅行记录"); err != nil {
		t.Fatal(err)
	}

	stale := ms.LoadMemories(context.Background(), []openai.ChatCompletionMessageParamUnion{
		openai.UserMessage("告诉我 zanzibar 的攻略"),
		openai.UserMessage("再检查一下"),
	})
	if stale != "" {
		t.Errorf("检索应只看最新输入，不应回看更早输入命中: %q", stale)
	}

	hit := ms.LoadMemories(context.Background(), []openai.ChatCompletionMessageParamUnion{
		openai.UserMessage("再检查一下"),
		openai.UserMessage("zanzibar 还有什么好玩的"),
	})
	if !strings.Contains(hit, "桑给巴尔笔记") {
		t.Errorf("最新输入命中时应注入: %q", hit)
	}
}

// 分词口径：ASCII 整词（统一小写）、CJK 相邻二元组、孤立单字保留。
func TestTokenize(t *testing.T) {
	got := Tokenize("Hello 数据库 hello 中")
	want := map[string]int{
		"hello": 2,
		"数据":    1,
		"据库":    1,
		"中":     1,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Tokenize = %v, want %v", got, want)
	}
}
