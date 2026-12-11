package backend

import (
	"path/filepath"
	"testing"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/config"
	"desktop-agent/backend/memory"
	"desktop-agent/backend/plan"
	"desktop-agent/backend/session"
	"desktop-agent/backend/skill"
	"desktop-agent/backend/tools"
)

// 锁住显式记忆写入通道的隔离契约：memory_write 绝不能进共享工具表。
// cron 子 Agent 与 spawn 出来的子代理都从共享表克隆/独立构造，一旦它
// 进了共享表，无人值守的任务也会开始改写用户长期记忆。
func TestRegisterMainOnlyToolsKeepsMemoryWritePrivate(t *testing.T) {
	dir := t.TempDir()
	cfg := config.LoadConfigFrom(filepath.Join(dir, "config.json"))
	toolReg := tools.NewToolRegistry()
	memSys := memory.NewMemorySystem(
		filepath.Join(dir, ".memory"),
		filepath.Join(dir, ".memory", "MEMORY.md"),
		agent.NewLLMClient("", ""), "",
	)
	ag := agent.NewAgent(agent.Params{
		Cfg:      cfg,
		Tools:    toolReg,
		Catalog:  skill.NewSkillCatalog(filepath.Join(dir, "skills")),
		Memory:   memSys,
		WorkDir:  dir,
		DataDir:  dir,
		Todos:    plan.NewStore(),
		Sessions: session.NewStore(filepath.Join(dir, "sessions")),
	})

	registerMainOnlyTools(toolReg, ag, memSys, nil)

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
}

// ask_user 必须能挂到主 Agent 且拿不到通道时自动降级，绝不阻塞。
func TestRegisterMainOnlyToolsAttachesAskUser(t *testing.T) {
	dir := t.TempDir()
	cfg := config.LoadConfigFrom(filepath.Join(dir, "config.json"))
	toolReg := tools.NewToolRegistry()
	memSys := memory.NewMemorySystem(
		filepath.Join(dir, ".memory"),
		filepath.Join(dir, ".memory", "MEMORY.md"),
		agent.NewLLMClient("", ""), "",
	)
	ag := agent.NewAgent(agent.Params{
		Cfg:      cfg,
		Tools:    toolReg,
		Catalog:  skill.NewSkillCatalog(filepath.Join(dir, "skills")),
		Memory:   memSys,
		WorkDir:  dir,
		DataDir:  dir,
		Todos:    plan.NewStore(),
		Sessions: session.NewStore(filepath.Join(dir, "sessions")),
	})

	registerMainOnlyTools(toolReg, ag, memSys, nil)

	if !ag.HasTool("ask_user") {
		t.Fatal("ask_user 未挂到主 Agent，模型无法向用户征询")
	}
}
