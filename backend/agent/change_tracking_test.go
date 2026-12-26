package agent

import (
	"path/filepath"
	"testing"

	"desktop-agent/backend/changes"
	"desktop-agent/backend/config"
	"desktop-agent/backend/session"
	"desktop-agent/backend/tools"
	"desktop-agent/backend/workspace"
)

// 每个 Agent 的文件工具绑定自己的当前会话：共享同一个 Tracker 与共享工具注册表时，
// 主代理、子代理与后续会话切换的记录必须各自归属正确会话，互不串扰。
func TestChangeTrackingBoundPerAgentAndSession(t *testing.T) {
	dataDir := t.TempDir()
	cfg := config.LoadConfigFrom(filepath.Join(dataDir, "config.json"))
	wsDir := t.TempDir()
	ws := workspace.NewRoot(wsDir, workspace.Options{})
	tr := changes.NewTracker(filepath.Join(dataDir, "changes"))
	shared := tools.NewToolRegistry()
	tools.RegisterWorkspaceTools(shared, ws)

	newAgent := func(id, storeName string) *Agent {
		ag := NewAgent(Params{
			Cfg:       cfg,
			Tools:     shared,
			Workspace: ws,
			DataDir:   dataDir,
			Sessions:  session.NewStore(filepath.Join(dataDir, storeName)),
			Changes:   tr,
			SessionID: id,
		})
		ag.Start()
		return ag
	}
	ag1 := newAgent("s1", ".sessions-1")
	ag2 := newAgent("s2", ".sessions-2")

	write := func(tool tools.Tool, path string) {
		t.Helper()
		if out, st := tool.Execute(`{"path":"` + path + `","content":"x"}`); st != tools.ToolStatusSuccess {
			t.Fatalf("写入 %s 失败: (%s, %q)", path, st, out)
		}
	}
	write(ag1.tools.Get("write_file"), "a.txt")
	write(ag2.tools.Get("write_file"), "b.txt")
	write(ag1.subTools.Get("write_file"), "c.txt")
	write(ag2.subTools.Get("write_file"), "d.txt")

	// ag1 切换到另一个会话后，同一工具实例必须按新的当前会话归属。
	if !ag1.ensureSession("s1-next", "") {
		t.Fatal("切换内部会话失败")
	}
	write(ag1.tools.Get("write_file"), "e.txt")

	paths := func(sessionID string) []string {
		recs := tr.ListForSession(sessionID)
		out := make([]string, 0, len(recs))
		for _, rec := range recs {
			out = append(out, rec.Path)
		}
		return out
	}
	want := map[string][]string{
		"s1":      {"c.txt", "a.txt"}, // 最新在前
		"s2":      {"d.txt", "b.txt"},
		"s1-next": {"e.txt"},
	}
	for sessionID, wantPaths := range want {
		got := paths(sessionID)
		if len(got) != len(wantPaths) {
			t.Fatalf("会话 %s 记录 = %v, want %v", sessionID, got, wantPaths)
		}
		for i := range wantPaths {
			if got[i] != wantPaths[i] {
				t.Fatalf("会话 %s 记录 = %v, want %v", sessionID, got, wantPaths)
			}
		}
	}
}
