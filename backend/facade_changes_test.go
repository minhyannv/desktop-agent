package backend

import (
	"os"
	"path/filepath"
	"testing"

	"desktop-agent/backend/session"
)

// 门面的文件变更接口只暴露当前会话：列表、回滚与清空都按会话隔离，
// 删除会话时同步清理该会话的记录与备份。
func TestFacadeFileChangesScopedToSession(t *testing.T) {
	sys := newFacadeTestSystem(t, func(store *session.Store) {
		for _, id := range []string{"s-a", "s-b"} {
			if err := store.Save(id, nil, []TurnSummary{{Prompt: id, Result: "done"}}); err != nil {
				t.Fatal(err)
			}
			store.UpdateIndex(id, id)
		}
	})
	current := sys.SessionID()
	other := "s-a"
	if current == other {
		other = "s-b"
	}
	if current == "" || current == other {
		t.Fatalf("会话装配异常: current=%q other=%q", current, other)
	}

	dir := t.TempDir()
	fileCur := filepath.Join(dir, "cur.txt")
	fileOther := filepath.Join(dir, "other.txt")
	for _, f := range []string{fileCur, fileOther} {
		if err := os.WriteFile(f, []byte("after"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	record := func(sessionID, abs, rel string) string {
		t.Helper()
		sys.changes.RecordForSession(sessionID, abs, rel, "edit",
			[]byte("before-"+rel), true, []byte("after"))
		recs := sys.changes.ListForSession(sessionID)
		if len(recs) == 0 {
			t.Fatalf("会话 %s 未记录变更", sessionID)
		}
		return recs[0].ID
	}
	curID := record(current, fileCur, "cur.txt")
	otherID := record(other, fileOther, "other.txt")

	got := sys.ListFileChanges()
	if len(got) != 1 || got[0].ID != curID {
		t.Fatalf("当前会话列表 = %+v, want 仅 %s", got, curID)
	}
	if err := sys.RollbackFileChange(otherID); err == nil {
		t.Fatal("跨会话回滚应被拒绝")
	}
	if data, _ := os.ReadFile(fileOther); string(data) != "after" {
		t.Fatalf("拒绝跨会话回滚不应改写文件: %q", data)
	}
	if err := sys.RollbackFileChange(curID); err != nil {
		t.Fatalf("回滚当前会话记录失败: %v", err)
	}
	if data, _ := os.ReadFile(fileCur); string(data) != "before-cur.txt" {
		t.Fatalf("回滚后内容 = %q", data)
	}

	if !sys.SwitchSession(other) {
		t.Fatal("切换会话失败")
	}
	got = sys.ListFileChanges()
	if len(got) != 1 || got[0].ID != otherID {
		t.Fatalf("切换后列表 = %+v, want 仅 %s", got, otherID)
	}
	// 清空只影响当前会话；切回原会话后重新记录，删除另一会话时不影响当前会话记录。
	sys.ClearFileChanges()
	if len(sys.ListFileChanges()) != 0 || len(sys.changes.ListForSession(other)) != 0 {
		t.Fatal("清空当前会话记录失败")
	}
	if _, err := os.Stat(filepath.Join(sys.dataDir, ".change-backups", otherID)); !os.IsNotExist(err) {
		t.Fatalf("清空后备份应删除, err=%v", err)
	}
	if !sys.SwitchSession(current) {
		t.Fatal("切回原会话失败")
	}
	cur2 := record(current, fileCur, "cur2.txt")
	other2 := record(other, fileOther, "other2.txt")
	if !sys.DeleteSession(other) {
		t.Fatal("删除会话失败")
	}
	if recs := sys.changes.ListForSession(other); len(recs) != 0 {
		t.Fatalf("删除会话后记录应清理: %+v", recs)
	}
	if _, err := os.Stat(filepath.Join(sys.dataDir, ".change-backups", other2)); !os.IsNotExist(err) {
		t.Fatalf("删除会话后备份应清理, err=%v", err)
	}
	got = sys.ListFileChanges()
	if len(got) != 1 || got[0].ID != cur2 {
		t.Fatalf("删除其他会话不应影响当前会话: %+v", got)
	}
}
