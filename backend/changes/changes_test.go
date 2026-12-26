package changes

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRecordNewAndEditFiles(t *testing.T) {
	dir := t.TempDir()
	workspace := t.TempDir()
	tr := NewTracker(dir)

	// 新建文件：无 before 备份，Diff 非空且包含新增行。
	newFile := filepath.Join(workspace, "sub", "new.txt")
	tr.RecordForSession("s1", newFile, "sub/new.txt", "write", nil, false, []byte("hello\nworld\n"))

	list := tr.ListForSession("s1")
	if len(list) != 1 {
		t.Fatalf("记录数量 = %d, want 1", len(list))
	}
	rec := list[0]
	if rec.Op != "write" || rec.Path != "sub/new.txt" || rec.BeforeExists {
		t.Fatalf("新建记录字段不对: %+v", rec)
	}
	if rec.AfterSize != len("hello\nworld\n") || rec.BeforeSize != 0 {
		t.Fatalf("大小字段不对: %+v", rec)
	}
	if rec.Diff == "" || !strings.Contains(rec.Diff, "+hello") {
		t.Fatalf("新建文件 diff 不对: %q", rec.Diff)
	}
	if _, ok := tr.Get(rec.ID); !ok {
		t.Fatal("Get 应能查到刚写入的记录")
	}

	// 编辑已有文件：保存 before 备份，diff 同时含删除与新增行。
	editFile := filepath.Join(workspace, "edit.txt")
	before := []byte("a\nb\nc\n")
	after := []byte("a\nB\nc\n")
	tr.RecordForSession("s1", editFile, "edit.txt", "edit", before, true, after)

	list = tr.ListForSession("s1")
	if len(list) != 2 {
		t.Fatalf("记录数量 = %d, want 2", len(list))
	}
	// 最新在前：edit 记录应排在前面。
	if list[0].Op != "edit" || list[1].Op != "write" {
		t.Fatalf("List 排序不对: %+v", list)
	}
	editRec := list[0]
	if editRec.Diff == "" || !strings.Contains(editRec.Diff, "-b") || !strings.Contains(editRec.Diff, "+B") {
		t.Fatalf("编辑 diff 不对: %q", editRec.Diff)
	}
	if editRec.BeforeSize != len(before) || editRec.AfterSize != len(after) {
		t.Fatalf("编辑大小字段不对: %+v", editRec)
	}
	backup := filepath.Join(dir, ".change-backups", editRec.ID)
	data, err := os.ReadFile(backup)
	if err != nil || string(data) != string(before) {
		t.Fatalf("备份内容不对: %q, err=%v", data, err)
	}
}

func TestRollbackRestoreAndDelete(t *testing.T) {
	dir := t.TempDir()
	workspace := t.TempDir()
	tr := NewTracker(dir)

	// 编辑后回滚：恢复 before 内容。
	editFile := filepath.Join(workspace, "nested", "edit.txt")
	if err := os.MkdirAll(filepath.Dir(editFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(editFile, []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tr.RecordForSession("s1", editFile, "nested/edit.txt", "edit", []byte("original\n"), true, []byte("changed\n"))
	editID := tr.ListForSession("s1")[0].ID
	if err := tr.RollbackForSession("s1", editID); err != nil {
		t.Fatalf("回滚编辑失败: %v", err)
	}
	got, err := os.ReadFile(editFile)
	if err != nil || string(got) != "original\n" {
		t.Fatalf("回滚后内容 = %q, err=%v", got, err)
	}
	if len(tr.ListForSession("s1")) != 0 {
		t.Fatalf("回滚后记录应移除: %+v", tr.ListForSession("s1"))
	}
	if _, err := os.Stat(filepath.Join(dir, ".change-backups", editID)); !os.IsNotExist(err) {
		t.Fatalf("回滚后备份应删除, err=%v", err)
	}

	// 新建文件回滚：删除文件。
	newFile := filepath.Join(workspace, "created.txt")
	if err := os.WriteFile(newFile, []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tr.RecordForSession("s1", newFile, "created.txt", "write", nil, false, []byte("new\n"))
	newID := tr.ListForSession("s1")[0].ID
	if err := tr.RollbackForSession("s1", newID); err != nil {
		t.Fatalf("回滚新建失败: %v", err)
	}
	if _, err := os.Stat(newFile); !os.IsNotExist(err) {
		t.Fatalf("新建文件应被删除, err=%v", err)
	}
	// 再次回滚同一 ID 应返回错误。
	if err := tr.RollbackForSession("s1", newID); err == nil {
		t.Fatal("不存在的记录回滚应报错")
	}
}

func TestRecordRetentionLimit(t *testing.T) {
	dir := t.TempDir()
	workspace := t.TempDir()
	tr := NewTracker(dir)

	ids := make([]string, 0, maxRecords+5)
	for i := 0; i < maxRecords+5; i++ {
		abs := filepath.Join(workspace, "f.txt")
		tr.RecordForSession("s1", abs, "f.txt", "edit", []byte("before"), true, []byte("after"))
		list := tr.ListForSession("s1")
		ids = append(ids, list[0].ID)
	}

	list := tr.ListForSession("s1")
	if len(list) != maxRecords {
		t.Fatalf("记录数量 = %d, want %d", len(list), maxRecords)
	}
	// 最新记录是最后写入的，最旧记录已被淘汰。
	if list[0].ID != ids[len(ids)-1] {
		t.Fatalf("最前记录 ID = %s, want %s", list[0].ID, ids[len(ids)-1])
	}
	if list[len(list)-1].ID != ids[len(ids)-maxRecords] {
		t.Fatalf("最后记录 ID = %s, want %s", list[len(list)-1].ID, ids[len(ids)-maxRecords])
	}
	for _, evicted := range ids[:len(ids)-maxRecords] {
		if _, ok := tr.Get(evicted); ok {
			t.Fatalf("已淘汰记录仍存在: %s", evicted)
		}
		if _, err := os.Stat(filepath.Join(dir, ".change-backups", evicted)); !os.IsNotExist(err) {
			t.Fatalf("已淘汰备份仍存在: %s, err=%v", evicted, err)
		}
	}
}

func TestPersistenceReload(t *testing.T) {
	dir := t.TempDir()
	workspace := t.TempDir()
	tr := NewTracker(dir)

	abs := filepath.Join(workspace, "persist.txt")
	tr.RecordForSession("s1", abs, "persist.txt", "edit", []byte("old\n"), true, []byte("new\n"))
	want := tr.ListForSession("s1")
	if len(want) != 1 {
		t.Fatalf("记录数量 = %d, want 1", len(want))
	}

	reloaded := NewTracker(dir)
	got := reloaded.ListForSession("s1")
	if len(got) != 1 {
		t.Fatalf("重载后记录数量 = %d, want 1", len(got))
	}
	if got[0].ID != want[0].ID || got[0].Path != want[0].Path || got[0].Diff != want[0].Diff {
		t.Fatalf("重载记录不一致: got=%+v want=%+v", got[0], want[0])
	}
	// 重载后仍可回滚。
	if err := os.WriteFile(abs, []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := reloaded.RollbackForSession("s1", got[0].ID); err != nil {
		t.Fatalf("重载后回滚失败: %v", err)
	}
	data, err := os.ReadFile(abs)
	if err != nil || string(data) != "old\n" {
		t.Fatalf("重载后回滚内容 = %q, err=%v", data, err)
	}
}

func TestClearAndCorruptRecovery(t *testing.T) {
	dir := t.TempDir()
	workspace := t.TempDir()
	tr := NewTracker(dir)
	tr.RecordForSession("s1", filepath.Join(workspace, "a.txt"), "a.txt", "edit", []byte("a"), true, []byte("b"))
	if len(tr.ListForSession("s1")) != 1 {
		t.Fatal("应有一条记录")
	}
	tr.Clear()
	if len(tr.ListForSession("s1")) != 0 {
		t.Fatal("Clear 后应为空")
	}
	if entries, err := os.ReadDir(filepath.Join(dir, ".change-backups")); err != nil || len(entries) != 0 {
		t.Fatalf("Clear 后备份目录应为空: entries=%v err=%v", entries, err)
	}

	// 写入损坏元数据，新 Tracker 应降级为空并保留 .corrupt 文件。
	if err := os.WriteFile(filepath.Join(dir, ".changes.json"), []byte("{bad json"), 0o600); err != nil {
		t.Fatal(err)
	}
	re := NewTracker(dir)
	if len(re.ListForSession("s1")) != 0 {
		t.Fatal("损坏元数据应降级为空记录")
	}
	corrupt := filepath.Join(dir, ".changes.json.corrupt")
	if _, err := os.Stat(corrupt); err != nil {
		t.Fatalf("损坏元数据应重命名为 .corrupt: %v", err)
	}
}

func TestRollbackRejectsFileModifiedAfterRecord(t *testing.T) {
	dir := t.TempDir()
	workspace := t.TempDir()
	tr := NewTracker(dir)

	file := filepath.Join(workspace, "edit.txt")
	if err := os.WriteFile(file, []byte("after\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tr.RecordForSession("s1", file, "edit.txt", "edit", []byte("before\n"), true, []byte("after\n"))
	id := tr.ListForSession("s1")[0].ID
	// 记录后用户再次修改文件：回滚必须拒绝并保留新内容。
	if err := os.WriteFile(file, []byte("newer\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := tr.RollbackForSession("s1", id); err == nil || !strings.Contains(err.Error(), "已被修改") {
		t.Fatalf("回滚被修改文件应报错, got %v", err)
	}
	if data, _ := os.ReadFile(file); string(data) != "newer\n" {
		t.Fatalf("拒绝回滚不应改写文件: %q", data)
	}
	if len(tr.ListForSession("s1")) != 1 {
		t.Fatal("拒绝回滚不应删除记录")
	}

	// 新建文件同样在记录后被改写时拒绝删除。
	created := filepath.Join(workspace, "created.txt")
	if err := os.WriteFile(created, []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tr.RecordForSession("s1", created, "created.txt", "write", nil, false, []byte("one\n"))
	newID := tr.ListForSession("s1")[0].ID
	if err := os.WriteFile(created, []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := tr.RollbackForSession("s1", newID); err == nil {
		t.Fatal("新建文件被再次修改后回滚应拒绝")
	}
	if _, err := os.Stat(created); err != nil {
		t.Fatalf("拒绝回滚不应删除文件: %v", err)
	}
}

// 变更按会话隔离：列表、回滚与删除只作用于指定会话。
func TestSessionIsolationRollbackAndDelete(t *testing.T) {
	dir := t.TempDir()
	workspace := t.TempDir()
	tr := NewTracker(dir)

	fileA := filepath.Join(workspace, "a.txt")
	fileB := filepath.Join(workspace, "b.txt")
	fileC := filepath.Join(workspace, "c.txt")
	for _, f := range []string{fileA, fileB, fileC} {
		if err := os.WriteFile(f, []byte("after"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tr.RecordForSession("s1", fileA, "a.txt", "edit", []byte("before-a"), true, []byte("after"))
	tr.RecordForSession("s2", fileB, "b.txt", "edit", []byte("before-b"), true, []byte("after"))
	tr.RecordForSession("s3", fileC, "c.txt", "edit", []byte("before-c"), true, []byte("after"))

	s1 := tr.ListForSession("s1")
	s2 := tr.ListForSession("s2")
	if len(s1) != 1 || s1[0].SessionID != "s1" || s1[0].Path != "a.txt" {
		t.Fatalf("s1 列表不对: %+v", s1)
	}
	if len(s2) != 1 || s2[0].SessionID != "s2" || s2[0].Path != "b.txt" {
		t.Fatalf("s2 列表不对: %+v", s2)
	}
	if got := tr.ListForSession("missing"); len(got) != 0 {
		t.Fatalf("未知会话应返回空列表: %+v", got)
	}
	if got := tr.ListForSession(""); len(got) != 0 {
		t.Fatalf("空会话不应列出记录: %+v", got)
	}

	// 空会话 ID 不得记录任何变更。
	tr.RecordForSession("", fileA, "empty.txt", "write", nil, false, []byte("after"))
	if got := tr.ListForSession(""); len(got) != 0 {
		t.Fatalf("空会话不应记录变更: %+v", got)
	}

	// 跨会话回滚被拒绝，且不改文件、不删记录。
	if err := tr.RollbackForSession("s2", s1[0].ID); err == nil || !strings.Contains(err.Error(), "不属于当前会话") {
		t.Fatalf("跨会话回滚应被拒绝, got %v", err)
	}
	if data, _ := os.ReadFile(fileA); string(data) != "after" {
		t.Fatalf("拒绝跨会话回滚不应改写文件: %q", data)
	}
	if len(tr.ListForSession("s1")) != 1 {
		t.Fatal("拒绝跨会话回滚不应删除记录")
	}

	// 本会话回滚正常恢复并移除记录。
	if err := tr.RollbackForSession("s1", s1[0].ID); err != nil {
		t.Fatalf("本会话回滚失败: %v", err)
	}
	if data, _ := os.ReadFile(fileA); string(data) != "before-a" {
		t.Fatalf("回滚后内容 = %q", data)
	}
	if got := tr.ListForSession("s1"); len(got) != 0 {
		t.Fatalf("回滚后 s1 应为空: %+v", got)
	}

	// 删除会话只清该会话记录与备份，其他会话保持。
	tr.DeleteSession("s2")
	if got := tr.ListForSession("s2"); len(got) != 0 {
		t.Fatalf("删除 s2 后列表应为空: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, ".change-backups", s2[0].ID)); !os.IsNotExist(err) {
		t.Fatalf("删除会话后备份应被清理, err=%v", err)
	}
	if got := tr.ListForSession("s3"); len(got) != 1 {
		t.Fatalf("删除 s2 不应影响 s3: %+v", got)
	}
	tr.DeleteSession("")
	if got := tr.ListForSession("s3"); len(got) != 1 {
		t.Fatalf("空会话删除不应影响记录: %+v", got)
	}
}

// 每个会话独立限额：一个会话记录超限只淘汰本会话最旧记录，不挤占其他会话额度。
func TestSessionRetentionLimitIsPerSession(t *testing.T) {
	dir := t.TempDir()
	workspace := t.TempDir()
	tr := NewTracker(dir)

	absA := filepath.Join(workspace, "a.txt")
	absB := filepath.Join(workspace, "b.txt")
	tr.RecordForSession("s2", absB, "b.txt", "edit",
		[]byte("same"), true, []byte("same"))
	s2ID := tr.ListForSession("s2")[0].ID

	var firstS1ID string
	for i := 0; i < maxRecords+5; i++ {
		tr.RecordForSession("s1", absA, "a.txt", "edit",
			[]byte("same"), true, []byte("same"))
		list := tr.ListForSession("s1")
		if i == 0 {
			// 第一条 s1 记录最终会被淘汰，记下其 ID 验证备份清理。
			firstS1ID = list[0].ID
		}
	}

	if got := len(tr.ListForSession("s1")); got != maxRecords {
		t.Fatalf("s1 记录数 = %d, want %d", got, maxRecords)
	}
	s2List := tr.ListForSession("s2")
	if len(s2List) != 1 || s2List[0].ID != s2ID {
		t.Fatalf("s2 记录应完整保留: %+v", s2List)
	}
	if _, ok := tr.Get(s2ID); !ok {
		t.Fatal("s2 记录不应被 s1 的超限淘汰")
	}
	if _, ok := tr.Get(firstS1ID); ok {
		t.Fatalf("s1 最旧记录应被淘汰: %s", firstS1ID)
	}
	if _, err := os.Stat(filepath.Join(dir, ".change-backups", firstS1ID)); !os.IsNotExist(err) {
		t.Fatalf("被淘汰的 s1 备份应删除, err=%v", err)
	}
}
