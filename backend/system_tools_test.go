package backend

import (
	"path/filepath"
	"testing"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/config"
	"desktop-agent/backend/cron"
	"desktop-agent/backend/memory"
	"desktop-agent/backend/plan"
	"desktop-agent/backend/session"
	"desktop-agent/backend/skill"
	"desktop-agent/backend/tools"
	"desktop-agent/backend/workspace"
)

// 锁住显式记忆写入通道的隔离契约：memory_write 绝不能进共享工具表。
// 每个 Agent 克隆共享表并绑定自身工作区；spawn_subagent / 记忆工具 / ask_user
// 只挂在主 Agent 实例的工具表里，共享表本身不得出现。
func TestRegisterMainOnlyToolsKeepsMemoryWritePrivate(t *testing.T) {
	dir := t.TempDir()
	workDir := filepath.Join(dir, "work")
	cfg := config.LoadConfigFrom(filepath.Join(dir, "config.json"))
	shared := tools.NewToolRegistry()
	memSys := memory.NewMemorySystem(filepath.Join(dir, ".memory"))
	t.Cleanup(memSys.Close)
	ag := agent.NewAgent(agent.Params{
		Cfg:       cfg,
		Tools:     shared,
		Catalog:   skill.NewSkillCatalog(filepath.Join(dir, "skills")),
		Memory:    memSys,
		Workspace: workspace.Static(workDir),
		DataDir:   dir,
		Todos:     plan.NewStore(),
		Sessions:  session.NewStore(filepath.Join(dir, "sessions")),
	})

	attachMainOnlyTools(ag, memSys, nil)
	ag.Start()

	// 共享表本身保持干净：不包含主 Agent 专属或按实例绑定的工具。
	for _, name := range []string{"spawn_subagent", "memory_write", "memory_read", "ask_user", "bash", "read_file"} {
		if shared.Get(name) != nil {
			t.Errorf("%q 泄漏进共享工具表", name)
		}
	}
	// 主 Agent 实例具备工作区工具、子代理与记忆读写/提问能力。
	infos := make(map[string]bool)
	for _, info := range ag.ToolInfos() {
		infos[info.Name] = true
	}
	for _, name := range []string{
		"bash", "read_file", "write_file", "edit_file", "glob", "grep",
		"spawn_subagent", "memory_write", "memory_read", "ask_user",
	} {
		if !infos[name] {
			t.Errorf("主 Agent 工具表缺少 %q", name)
		}
	}
}

// cron 执行器构造的定时任务 Agent 可只读记忆（memory_read），
// 但不注册 memory_write：定时任务不能改写长期记忆。
func TestCronAgentGetsOnlyMemoryReadTools(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)
	if err := sys.cfg.SetModels([]config.ModelConfig{{Name: "m1", BaseURL: "https://example.com/v1", APIKey: "k"}}, "m1"); err != nil {
		t.Fatal(err)
	}

	e := newAgentCronExecutor(sys)
	ag, err := e.newAgent(cron.CronJob{ID: "job-mem", Prompt: "检查一下", Model: "m1", WorkspaceID: sys.Workspaces()[0].ID})
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	t.Cleanup(func() { ag.EndSession("test") })

	infos := make(map[string]bool)
	for _, info := range ag.ToolInfos() {
		infos[info.Name] = true
	}
	if !infos["memory_read"] {
		t.Error("cron Agent 缺少只读记忆工具 memory_read")
	}
	if infos["memory_write"] {
		t.Error("cron Agent 不应拿到 memory_write")
	}
}
