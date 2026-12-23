package usage

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestRecordAccumulatesAllDimensions(t *testing.T) {
	store := NewStore("")
	store.Record("s1", "gpt-a", 10, 5, 2)
	store.Record("s1", "gpt-a", 20, 10, 3)
	store.Record("s2", "gpt-b", 7, 1, 0)

	snap := store.Snapshot("s1")
	want := Bucket{Calls: 2, PromptTokens: 30, CompletionTokens: 15, CachedTokens: 5}
	if snap.Session != want {
		t.Fatalf("会话统计不对: %+v", snap.Session)
	}
	if snap.Today.Calls != 3 || snap.Today.PromptTokens != 37 || snap.Today.CompletionTokens != 16 ||
		snap.Today.CachedTokens != 5 {
		t.Fatalf("今日统计不对: %+v", snap.Today)
	}
	if snap.Total != snap.Today {
		t.Fatalf("总量应等于今日汇总: today=%+v total=%+v", snap.Today, snap.Total)
	}
	if got := snap.Models["gpt-a"]; got.Calls != 2 || got.PromptTokens != 30 || got.CompletionTokens != 15 || got.CachedTokens != 5 {
		t.Fatalf("模型 gpt-a 统计不对: %+v", got)
	}
	if got := snap.Models["gpt-b"]; got.Calls != 1 || got.PromptTokens != 7 || got.CompletionTokens != 1 {
		t.Fatalf("模型 gpt-b 统计不对: %+v", got)
	}
}

func TestSnapshotSessionIsolationAndCopy(t *testing.T) {
	store := NewStore("")
	store.Record("s1", "m1", 1, 1, 0)
	store.Record("s2", "m1", 2, 2, 0)
	store.Record("s2", "m1", 2, 2, 0)

	s1 := store.Snapshot("s1")
	s2 := store.Snapshot("s2")
	empty := store.Snapshot("missing")
	if s1.Session.Calls != 1 || s1.Session.PromptTokens != 1 {
		t.Fatalf("s1 会话统计不对: %+v", s1.Session)
	}
	if s2.Session.Calls != 2 || s2.Session.PromptTokens != 4 {
		t.Fatalf("s2 会话统计不对: %+v", s2.Session)
	}
	if empty.Session != (Bucket{}) {
		t.Fatalf("不存在的会话应为零值: %+v", empty.Session)
	}

	// 修改快照不应影响存储内部状态。
	s1.Models["m1"] = Bucket{Calls: 99}
	if again := store.Snapshot("s1"); again.Models["m1"].Calls != 3 {
		t.Fatalf("快照 map 未隔离: %+v", again.Models["m1"])
	}
}

func TestRecordClampsNegativeInputs(t *testing.T) {
	store := NewStore("")
	store.Record("s", "m", -5, -2, -1)

	snap := store.Snapshot("s")
	if snap.Today.Calls != 1 || snap.Today.PromptTokens != 0 || snap.Today.CompletionTokens != 0 ||
		snap.Today.CachedTokens != 0 {
		t.Fatalf("负数输入归零处理不对: %+v", snap.Today)
	}
}

func TestPersistenceReload(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "usage.json")

	store := NewStore(path)
	store.Record("s1", "m1", 10, 5, 1)
	store.Record("s2", "m2", 3, 4, 0)

	reloaded := NewStore(path)
	snap := reloaded.Snapshot("s1")
	if snap.Session.Calls != 1 || snap.Session.PromptTokens != 10 {
		t.Fatalf("会话未持久化: %+v", snap.Session)
	}
	if snap.Total.Calls != 2 || snap.Total.PromptTokens != 13 {
		t.Fatalf("总量未持久化: %+v", snap.Total)
	}
	if snap.Models["m1"].Calls != 1 || snap.Models["m2"].Calls != 1 {
		t.Fatalf("按模型统计未持久化: %+v", snap.Models)
	}
	if other := reloaded.Snapshot("s2"); other.Session.Calls != 1 || other.Session.CompletionTokens != 4 {
		t.Fatalf("第二个会话未持久化: %+v", other.Session)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Windows 不支持 POSIX 权限位，Chmod 后仍为 0666，仅在 POSIX 上断言。
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("文件权限 = %o, want 600", info.Mode().Perm())
	}
}

func TestCorruptFileDegradesToEmpty(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "usage.json")
	if err := os.WriteFile(path, []byte("{not-json"), 0o600); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	store := NewStore(path, log)

	snap := store.Snapshot("s1")
	if snap.Today != (Bucket{}) || snap.Session != (Bucket{}) || snap.Total != (Bucket{}) {
		t.Fatalf("损坏文件应降级为空统计: %+v", snap)
	}
	if snap.Models == nil || len(snap.Models) != 0 {
		t.Fatalf("Models 应为空但非 nil: %#v", snap.Models)
	}
	if !strings.Contains(buf.String(), "level=WARN") {
		t.Fatalf("损坏文件应记录 warn 日志: %q", buf.String())
	}

	// 降级后仍可正常记录并写入。
	store.Record("s1", "m", 1, 2, 0)
	if got := store.Snapshot("s1"); got.Total.Calls != 1 {
		t.Fatalf("降级后记录失败: %+v", got)
	}
}

func TestRolloverResetsTodayAndModels(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "usage.json")
	old := diskState{
		Date:     "2000-01-01",
		Today:    Bucket{Calls: 5, PromptTokens: 50},
		Total:    Bucket{Calls: 5, PromptTokens: 50},
		Models:   map[string]Bucket{"old": {Calls: 5}},
		Sessions: map[string]Bucket{"s1": {Calls: 5, PromptTokens: 50}},
	}
	data, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}

	store := NewStore(path)
	snap := store.Snapshot("s1")
	if snap.Today != (Bucket{}) {
		t.Fatalf("跨日后今日应清零: %+v", snap.Today)
	}
	if len(snap.Models) != 0 {
		t.Fatalf("跨日后按模型今日统计应清零: %+v", snap.Models)
	}
	if snap.Total.Calls != 5 || snap.Session.Calls != 5 {
		t.Fatalf("总量与会话应保留: total=%+v session=%+v", snap.Total, snap.Session)
	}
	if snap.Models == nil {
		t.Fatal("Models 不应为 nil")
	}
}

func TestResetClearsAndPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.json")
	store := NewStore(path)
	store.Record("s1", "m", 1, 2, 3)
	store.Reset()

	snap := NewStore(path).Snapshot("s1")
	if snap.Today != (Bucket{}) || snap.Total != (Bucket{}) || snap.Session != (Bucket{}) || len(snap.Models) != 0 {
		t.Fatalf("Reset 后应全部清空: %+v", snap)
	}
	if snap.Models == nil {
		t.Fatal("Models 不应为 nil")
	}
}

func TestRecordWriteFailureDoesNotPanic(t *testing.T) {
	dir := t.TempDir()
	// 目标路径是目录，写入必然失败。
	path := filepath.Join(dir, "usage.json")
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	store := NewStore(path, log)
	store.Record("s1", "m", 1, 2, 0)
	if got := store.Snapshot("s1"); got.Total.Calls != 1 {
		t.Fatalf("落盘失败仍应更新内存: %+v", got)
	}
	if !strings.Contains(buf.String(), "level=WARN") {
		t.Fatalf("落盘失败应记录 warn: %q", buf.String())
	}
}

func TestModelTotalSessionModelsAndHistory(t *testing.T) {
	store := NewStore("")
	store.Record("s1", "m1", 10, 5, 2)
	store.Record("s1", "m2", 4, 1, 0)
	snap := store.Snapshot("s1")
	if snap.ModelTotal["m1"].Calls != 1 || snap.ModelTotal["m2"].PromptTokens != 4 {
		t.Errorf("ModelTotal = %+v", snap.ModelTotal)
	}
	if snap.SessionModels["m1"].PromptTokens != 10 || snap.SessionModels["m2"].Calls != 1 {
		t.Errorf("SessionModels = %+v", snap.SessionModels)
	}
	if len(snap.History) != 1 || snap.History[0].Calls != 2 {
		t.Errorf("History = %+v", snap.History)
	}
	// 持久化后仍保留累计按模型与历史。
	dir := t.TempDir()
	path := filepath.Join(dir, "usage.json")
	p := NewStore(path)
	p.Record("s1", "m1", 1, 1, 0)
	reloaded := NewStore(path)
	got := reloaded.Snapshot("s1")
	if got.ModelTotal["m1"].Calls != 1 || got.SessionModels["m1"].Calls != 1 || len(got.History) == 0 {
		t.Errorf("reloaded snapshot = %+v", got)
	}
}

func TestHistoryRetentionAndCrossDayNoDoubleCount(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "usage.json")
	history := map[string]Bucket{}
	for i := 0; i < 35; i++ {
		d := time.Date(2020, 1, 1+i, 0, 0, 0, 0, time.UTC).Format(dateLayout)
		history[d] = Bucket{Calls: int64(i + 1)}
	}
	yesterday := time.Now().AddDate(0, 0, -1).Format(dateLayout)
	history[yesterday] = Bucket{Calls: 5, PromptTokens: 50}
	state := diskState{
		Date:    yesterday,
		Today:   Bucket{Calls: 5, PromptTokens: 50},
		Total:   Bucket{Calls: 5, PromptTokens: 50},
		History: history,
	}
	data, _ := json.Marshal(state)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	store := NewStore(path)
	snap := store.Snapshot("")
	if len(snap.History) != historyRetentionDays {
		t.Fatalf("History len = %d, want %d", len(snap.History), historyRetentionDays)
	}
	if len(snap.History) == 0 || snap.History[0].Date != yesterday || snap.History[0].Calls != 5 {
		t.Fatalf("跨日重复计数或排序错误: %+v", snap.History[:min(2, len(snap.History))])
	}
	// 写入新记录后仍只保留 30 天。
	store.Record("s1", "m", 1, 1, 0)
	if got := store.Snapshot(""); len(got.History) != historyRetentionDays {
		t.Fatalf("Record 后 History len = %d, want %d", len(got.History), historyRetentionDays)
	}
}

func TestDeleteSessionClearsUsageAndPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.json")
	store := NewStore(path)
	store.Record("s1", "m1", 10, 5, 0)
	store.Record("s2", "m2", 3, 1, 0)
	store.DeleteSession("s1")
	store.DeleteSession("s1") // 幂等

	snap := store.Snapshot("s1")
	if snap.Session != (Bucket{}) || len(snap.SessionModels) != 0 {
		t.Fatalf("删除会话后统计未清理: %+v", snap)
	}
	if other := store.Snapshot("s2"); other.Session.Calls != 1 || other.SessionModels["m2"].Calls != 1 {
		t.Fatalf("其他会话受影响: %+v", other)
	}
	// 总用量与模型总量不随会话删除回溯。
	if snap.Total.Calls != 2 || snap.ModelTotal["m1"].Calls != 1 {
		t.Fatalf("总统计不应改变: %+v", snap)
	}
	reloaded := NewStore(path).Snapshot("s1")
	if reloaded.Session != (Bucket{}) || len(reloaded.SessionModels) != 0 {
		t.Fatalf("删除未落盘: %+v", reloaded)
	}
}
