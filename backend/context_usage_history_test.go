package backend

import (
	"testing"

	"desktop-agent/backend/config"
	"desktop-agent/backend/session"
	"desktop-agent/backend/workspace"
)

// TestContextUsageRestoresColdSessionFromStore 断言尚无运行实例的历史会话
// 直接读取会话索引里的 ContextTokens，不解析 session.jsonl，并按当前模型窗口计算百分比。
func TestContextUsageRestoresColdSessionFromStore(t *testing.T) {
	const sessionID = "s-cold-usage"
	const storedTokens = 12345
	sys := newFacadeTestSystem(t, func(store *session.Store, ws workspace.Workspace) {
		if !store.Create(session.SessionMeta{
			ID: sessionID, Title: "历史会话", WorkspaceID: ws.ID, WorkDir: ws.Path,
		}) {
			t.Fatal("创建测试会话失败")
		}
		store.UpdateIndex(sessionID, "历史会话", storedTokens)
	})
	if err := sys.cfg.SetModels([]config.ModelConfig{{
		Name: "m", BaseURL: "https://example.com/v1", APIKey: "k", ContextWindow: 32768,
	}}, "m"); err != nil {
		t.Fatal(err)
	}

	got := sys.ContextUsage(sessionID)
	if got.Tokens != storedTokens {
		t.Errorf("Tokens=%d, want %d", got.Tokens, storedTokens)
	}
	if got.ContextWindow != 32768 {
		t.Errorf("ContextWindow=%d, want 32768", got.ContextWindow)
	}
	if want := storedTokens * 100 / 32768; got.Percent != want {
		t.Errorf("Percent=%d, want %d", got.Percent, want)
	}
}
