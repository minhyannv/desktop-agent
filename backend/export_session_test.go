package backend

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/config"
	"desktop-agent/backend/memory"
	"desktop-agent/backend/plan"
	"desktop-agent/backend/session"
	"desktop-agent/backend/skill"
	"desktop-agent/backend/tools"
	"desktop-agent/backend/workspace"
)

func TestFormatSessionMarkdownIncludesTurnDetails(t *testing.T) {
	turns := []TurnSummary{{
		Items: []TurnItem{
			{Kind: TurnItemKindUser, Text: "帮我看看日志"},
			{Kind: TurnItemKindNotice, Text: "上下文已压缩"},
			{Kind: TurnItemKindTool, Step: &TurnStep{
				Action: "read_file", Detail: "app.log", Output: "line1\nline2", Status: "completed",
			}},
			{Kind: TurnItemKindUser, Text: "重点看昨天"},
		},
		Final:    "日志里是超时错误。",
		Thinking: "先检查最近日志",
		Result:   "done",
	}, {
		Items:  []TurnItem{{Kind: TurnItemKindUser, Text: "再跑一次"}},
		Result: "error",
		Error:  "模型超时",
	}}
	md := FormatSessionMarkdown("  排查日志  ", turns)
	for _, want := range []string{
		"# 排查日志", "## 用户", "帮我看看日志", "重点看昨天",
		"> 系统提示：上下文已压缩", "### 思考过程", "先检查最近日志",
		"### 工具调用", "`read_file` app.log（completed）", "line1", "line2",
		"### 助手", "日志里是超时错误。", "> 回合结束（error）：模型超时",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("导出 Markdown 缺少 %q:\n%s", want, md)
		}
	}
	i1 := strings.Index(md, "帮我看看日志")
	iNotice := strings.Index(md, "> 系统提示：上下文已压缩")
	iTool := strings.Index(md, "### 工具调用")
	i2 := strings.Index(md, "重点看昨天")
	iFinal := strings.Index(md, "### 助手")
	if !(i1 < iNotice && iNotice < iTool && iTool < i2 && i2 < iFinal) {
		t.Errorf("导出未按时间线顺序排列: %d %d %d %d %d\n%s", i1, iNotice, iTool, i2, iFinal, md)
	}
	if got := FormatSessionMarkdown("", nil); !strings.Contains(got, "# 未命名会话") {
		t.Errorf("空标题应回退未命名会话: %q", got)
	}
}

// newExportTestSystem 用给定会话存储构造 System（启动后按索引恢复最近会话）。
func newExportTestSystem(t *testing.T, dataDir string, store *session.Store) *System {
	t.Helper()
	cfg := config.LoadConfigFrom(filepath.Join(dataDir, "config.json"))
	mem := memory.NewMemorySystem(filepath.Join(dataDir, "memory"))
	t.Cleanup(mem.Close)
	ag := agent.NewAgent(agent.Params{
		Cfg:       cfg,
		Tools:     tools.NewToolRegistry(),
		Catalog:   skill.NewSkillCatalog(filepath.Join(dataDir, "skills")),
		Memory:    mem,
		Workspace: workspace.NewRoot(t.TempDir(), workspace.Options{}),
		DataDir:   dataDir,
		Todos:     plan.NewStore(),
		Sessions:  store,
	})
	ag.Start()
	return &System{dataDir: dataDir, agent: ag}
}

// newSessionExportSystem 构造一个带预置会话历史的 System，返回 System 与会话 ID。
func newSessionExportSystem(t *testing.T, dataDir string) (*System, string) {
	t.Helper()
	store := session.NewStore(filepath.Join(dataDir, "sessions"))
	id := session.NewSessionID()
	turns := []TurnSummary{{Items: []TurnItem{{Kind: TurnItemKindUser, Text: "你好"}}, Final: "你好！", Result: "done"}}
	if err := store.Save(id, nil, turns); err != nil {
		t.Fatal(err)
	}
	store.UpdateIndex(id, "问候")
	return newExportTestSystem(t, dataDir, store), id
}

func TestExportSessionWritesToChosenPath(t *testing.T) {
	dataDir := t.TempDir()
	s, id := newSessionExportSystem(t, dataDir)
	path := filepath.Join(t.TempDir(), "nested", "我的会话.md")
	if err := s.ExportSession(id, path); err != nil {
		t.Fatalf("ExportSession: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "# 问候") || !strings.Contains(string(data), "你好！") {
		t.Errorf("导出内容不完整:\n%s", data)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("导出文件权限 = %o, want 600", info.Mode().Perm())
		}
	}
}

func TestExportSessionHistoryAndErrors(t *testing.T) {
	dataDir := t.TempDir()
	store := session.NewStore(filepath.Join(dataDir, "sessions"))
	oldID := session.NewSessionID()
	if err := store.Save(oldID, nil, []TurnSummary{{Items: []TurnItem{{Kind: TurnItemKindUser, Text: "旧对话"}}, Final: "旧回复", Result: "done"}}); err != nil {
		t.Fatal(err)
	}
	store.UpdateIndex(oldID, "旧会话")
	newID := session.NewSessionID()
	if err := store.Save(newID, nil, []TurnSummary{{Items: []TurnItem{{Kind: TurnItemKindUser, Text: "新对话"}}, Final: "新回复", Result: "done"}}); err != nil {
		t.Fatal(err)
	}
	store.UpdateIndex(newID, "新会话")
	s := newExportTestSystem(t, dataDir, store)
	if s.SessionID() != newID {
		// 同一秒内写入索引时更新时间相同，恢复顺序不保证；显式切到新会话再验收。
		if !s.agent.SwitchSession(newID) {
			t.Fatalf("切换到新会话失败")
		}
	}
	if s.SessionID() != newID {
		t.Fatalf("当前会话 = %q, want %q", s.SessionID(), newID)
	}

	// 非当前的历史会话也能按 ID 导出。
	path := filepath.Join(t.TempDir(), "old.md")
	if err := s.ExportSession(oldID, path); err != nil {
		t.Fatalf("ExportSession(历史会话): %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "# 旧会话") || !strings.Contains(string(data), "旧回复") || strings.Contains(string(data), "新回复") {
		t.Errorf("历史会话导出内容不符:\n%s", data)
	}
	if err := s.ExportSession("missing", path); err == nil {
		t.Error("不存在的会话应导出失败")
	}
	if err := s.ExportSession(newID, ""); err == nil {
		t.Error("空导出路径应失败")
	}
}

func TestExportSessionEmptyReturnsError(t *testing.T) {
	dataDir := t.TempDir()
	store := session.NewStore(filepath.Join(dataDir, "sessions"))
	s := newExportTestSystem(t, dataDir, store)
	path := filepath.Join(t.TempDir(), "empty.md")
	if err := s.ExportSession(s.SessionID(), path); err == nil {
		t.Error("空会话应返回错误")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("导出失败不应写出文件: stat err=%v", err)
	}
}
