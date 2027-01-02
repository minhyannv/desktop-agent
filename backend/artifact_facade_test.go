package backend

import (
	"context"
	"testing"
	"time"

	"desktop-agent/backend/artifact"
	"desktop-agent/backend/session"
	"desktop-agent/backend/workspace"
)

// 删除会话时一并清理该会话的产物目录，避免已删会话的产物残留占盘。
func TestFacadeDeleteSessionCleansArtifacts(t *testing.T) {
	const sid = "s-artifact"
	sys := newFacadeTestSystem(t, func(store *session.Store, ws workspace.Workspace) {
		if err := store.Save(sid, nil, []TurnSummary{{
			Items: []TurnItem{{Kind: TurnItemKindUser, Text: "hi"}}, Final: "ok", Result: "done",
		}}); err != nil {
			t.Fatal(err)
		}
		if !store.Create(SessionMeta{ID: sid, Title: "产物测试", UpdatedAt: time.Now().Unix(), WorkspaceID: ws.ID, WorkDir: ws.Path}) {
			t.Fatal("创建测试会话索引失败")
		}
	})
	ctx := context.Background()
	info := artifact.Info{SessionID: sid}
	if _, err := sys.artifacts.SaveArtifact(ctx, info, "report.txt", &artifact.Artifact{Data: []byte("内容")}); err != nil {
		t.Fatalf("保存产物失败: %v", err)
	}
	if keys, err := sys.artifacts.ListArtifactKeys(ctx, info); err != nil || len(keys) != 1 {
		t.Fatalf("保存后产物列表 = %v, err=%v", keys, err)
	}
	if err := sys.DeleteSession(sid, false); err != nil {
		t.Fatalf("删除会话失败: %v", err)
	}
	if keys, err := sys.artifacts.ListArtifactKeys(ctx, info); err != nil || len(keys) != 0 {
		t.Errorf("删除会话后产物应清理: %v, err=%v", keys, err)
	}
}

// 新的内置工具必须出现在门面工具快照里，设置页才能展示并开关。
func TestFacadeListsArtifactTools(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)
	byName := make(map[string]ToolInfo)
	for _, info := range sys.ListTools() {
		byName[info.Name] = info
	}
	for _, name := range []string{"save_artifact", "load_artifact", "list_artifacts", "list_artifact_versions", "delete_artifact"} {
		if _, ok := byName[name]; !ok {
			t.Errorf("ListTools 缺少产物工具 %q", name)
		}
	}
}
