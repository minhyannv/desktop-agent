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
		Prompt:   "帮我看看日志",
		Final:    "日志里是超时错误。",
		Thinking: "先检查最近日志",
		Result:   "done",
		Steers:   []string{"重点看昨天"},
		Notices:  []string{"上下文已压缩"},
		Steps: []TurnStep{{
			Action: "read_file", Detail: "app.log", Output: "line1\nline2", Status: "completed",
		}},
	}, {
		Prompt: "再跑一次",
		Result: "error",
		Error:  "模型超时",
	}}
	md := FormatSessionMarkdown("  排查日志  ", turns)
	for _, want := range []string{
		"# 排查日志", "## 用户", "帮我看看日志", "> 运行中补充：重点看昨天",
		"> 系统提示：上下文已压缩", "### 思考过程", "先检查最近日志",
		"### 工具调用", "`read_file` app.log（completed）", "line1", "line2",
		"### 助手", "日志里是超时错误。", "> 回合结束（error）：模型超时",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("导出 Markdown 缺少 %q:\n%s", want, md)
		}
	}
	if got := FormatSessionMarkdown("", nil); !strings.Contains(got, "# 未命名会话") {
		t.Errorf("空标题应回退未命名会话: %q", got)
	}
}

// newSessionExportSystem 构造一个带预置会话历史的 System，用于导出测试。
func newSessionExportSystem(t *testing.T, dataDir string) *System {
	t.Helper()
	store := session.NewStore(filepath.Join(dataDir, "sessions"))
	id := session.NewSessionID()
	turns := []TurnSummary{{Prompt: "你好", Final: "你好！", Result: "done"}}
	if err := store.Save(id, nil, turns); err != nil {
		t.Fatal(err)
	}
	store.UpdateIndex(id, "问候")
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
	return &System{dataDir: dataDir, agent: ag}
}

func TestExportSessionWritesPrivateMarkdown(t *testing.T) {
	dataDir := t.TempDir()
	s := newSessionExportSystem(t, dataDir)
	path, err := s.ExportSession()
	if err != nil {
		t.Fatalf("ExportSession: %v", err)
	}
	if rel, err := filepath.Rel(filepath.Join(dataDir, "exports"), path); err != nil || strings.HasPrefix(rel, "..") {
		t.Fatalf("导出文件应写入数据根 exports/: %s", path)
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

func TestExportSessionEmptyReturnsError(t *testing.T) {
	dataDir := t.TempDir()
	store := session.NewStore(filepath.Join(dataDir, "sessions"))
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
	s := &System{dataDir: dataDir, agent: ag}
	if path, err := s.ExportSession(); err == nil || path != "" {
		t.Errorf("空会话应返回错误且无路径: path=%q err=%v", path, err)
	}
}
