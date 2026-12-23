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
// cron 子 Agent 与 spawn 出来的子代理都从共享表克隆/独立构造，一旦它
// 进了共享表，无人值守的任务也会开始改写用户长期记忆。
func TestRegisterMainOnlyToolsKeepsMemoryWritePrivate(t *testing.T) {
	dir := t.TempDir()
	cfg := config.LoadConfigFrom(filepath.Join(dir, "config.json"))
	toolReg := tools.NewToolRegistry()
	memSys := memory.NewMemorySystem(filepath.Join(dir, ".memory"))
	t.Cleanup(memSys.Close)
	ag := agent.NewAgent(agent.Params{
		Cfg:       cfg,
		Tools:     toolReg,
		Catalog:   skill.NewSkillCatalog(filepath.Join(dir, "skills")),
		Memory:    memSys,
		Workspace: workspace.NewRoot(dir, workspace.Options{}),
		DataDir:   dir,
		Todos:     plan.NewStore(),
		Sessions:  session.NewStore(filepath.Join(dir, "sessions")),
	})

	registerMainOnlyTools(toolReg, ag, memSys, nil)
	ag.Start()

	// spawn_subagent 必须进共享表：cron Agent 从它克隆，定时任务才能派发子代理。
	if toolReg.Get("spawn_subagent") == nil {
		t.Error("spawn_subagent 未注册进共享工具表，cron 子 Agent 将拿不到它")
	}
	// memory_write / ask_user 只挂主 Agent 的克隆表，共享表里必须不存在。
	if toolReg.Get("memory_write") != nil {
		t.Error("memory_write 泄漏进共享工具表，cron/子代理也会写长期记忆")
	}
	if toolReg.Get("ask_user") != nil {
		t.Error("ask_user 泄漏进共享工具表，无人值守任务也会尝试弹窗")
	}
	// 主 Agent 能按关键词搜索记忆；记忆工具全部在克隆表里。
	infos := make(map[string]bool)
	for _, info := range ag.ToolInfos() {
		infos[info.Name] = true
	}
	for _, name := range []string{"memory_write", "memory_read", "memory_search", "ask_user"} {
		if !infos[name] {
			t.Errorf("主 Agent 工具表缺少 %q", name)
		}
	}
}

// cron 执行器构造的定时任务 Agent 可只读记忆（memory_read / memory_search），
// 但不注册 memory_write：定时任务不能改写长期记忆。
func TestCronAgentGetsOnlyMemoryReadTools(t *testing.T) {
	dir := t.TempDir()
	cfg := config.LoadConfigFrom(filepath.Join(dir, "config.json"))
	memSys := memory.NewMemorySystem(filepath.Join(dir, ".memory"))
	t.Cleanup(memSys.Close)

	e := newAgentCronExecutor(agent.Params{
		Cfg:       cfg,
		Tools:     tools.NewToolRegistry(),
		Memory:    memSys,
		Workspace: workspace.NewRoot(dir, workspace.Options{}),
		DataDir:   dir,
		Sessions:  session.NewStore(filepath.Join(dir, "cron-sessions")),
	}, nil)
	ag := e.newAgent(cron.CronJob{ID: "job-mem", Prompt: "检查一下"})
	t.Cleanup(func() { ag.EndSession("test") })

	infos := make(map[string]bool)
	for _, info := range ag.ToolInfos() {
		infos[info.Name] = true
	}
	for _, name := range []string{"memory_read", "memory_search"} {
		if !infos[name] {
			t.Errorf("cron Agent 缺少只读记忆工具 %q", name)
		}
	}
	if infos["memory_write"] {
		t.Error("cron Agent 不应拿到 memory_write")
	}
}
