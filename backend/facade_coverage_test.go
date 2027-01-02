package backend

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/artifact"
	"desktop-agent/backend/config"
	"desktop-agent/backend/cron"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/mcp"
	"desktop-agent/backend/memory"
	"desktop-agent/backend/plan"
	"desktop-agent/backend/plugin"
	"desktop-agent/backend/session"
	"desktop-agent/backend/soul"
	"desktop-agent/backend/workspace"
)

// newFacadeTestSystem 按 Setup 的装配顺序构造一个完整 System（跳过全局 logger
// 初始化、调度循环与 MCP 自动重连，避免测试间全局副作用），用于门面行为测试。
func newFacadeTestSystem(t *testing.T, seed func(*session.Store, workspace.Workspace)) *System {
	t.Helper()
	base := t.TempDir()
	dataDir := filepath.Join(base, "data")
	workDir := filepath.Join(base, "work")
	for _, d := range []string{dataDir, workDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.LoadConfigFrom(config.ConfigPath(dataDir))
	registry := workspace.LoadRegistry(workDir, filepath.Join(dataDir, "workspaces.json"), dataDir)
	wsItem, ok := registry.First()
	if !ok {
		t.Fatal("测试系统缺少默认工作区")
	}
	catalog := setupSkills(dataDir, cfg)
	memSys := memory.NewMemorySystem(filepath.Join(dataDir, ".memory"))
	memSys.SetEnabled(cfg.MemoryEnabled())
	soulStore := soul.NewStore(dataDir)
	artifactSvc := artifact.NewService(filepath.Join(dataDir, "artifacts"))
	todoStore := plan.NewStore()
	toolReg := setupTools(todoStore, catalog, configToolPorts{cfg: cfg})
	cronScheduler := setupCron(dataDir, toolReg)
	mcpManager := mcp.NewMCPManager(cfg, context.Background())
	swSvc := setupSensitiveWord(dataDir, cfg)
	sessions := session.NewStore(filepath.Join(dataDir, ".sessions"))
	cronSessions := session.NewStore(filepath.Join(dataDir, ".cron-sessions"))
	if seed != nil {
		seed(sessions, wsItem)
	}
	ctx, cancel := context.WithCancel(context.Background())
	plugins := plugin.NewManager(dataDir)
	health := config.NewModelHealthTracker()
	userSubagents := &userSubagentCatalog{cfg: cfg}
	template := agent.NewAgent(agent.Params{
		Cfg:       cfg,
		Tools:     toolReg,
		Hooks:     buildHooks(cfg, swSvc, workspace.Static("")),
		Catalog:   catalog,
		Memory:    memSys,
		Soul:      soulStore,
		Workspace: workspace.Static(""),
		DataDir:   dataDir,
		Artifacts: artifactSvc,
		MCP:       mcpManager,
		Todos:     todoStore,
		Sessions:  sessions,
		Subagents: userSubagents,
		Health:    health,
	})
	attachMainOnlyTools(template, memSys, func(context.Context, string, []string) (string, bool, bool) {
		return "", false, false
	})
	sys := &System{
		cfg: cfg, ctx: ctx, cancel: cancel, registry: registry,
		worktreeRoot: filepath.Join(base, "worktrees"), dataDir: dataDir,
		tools: toolReg, cron: cronScheduler, mcp: mcpManager, plugins: plugins,
		skills: catalog, memory: memSys, artifacts: artifactSvc, soul: soulStore,
		sessions: sessions, cronSessions: cronSessions, userSubagents: userSubagents,
		sw: swSvc, modelHealth: health, template: template,
		runtimes:  make(map[string]*sessionRuntime),
		approvals: make(map[string]*hooks.ApprovalStore),
	}
	cronRunner := cron.NewRunner(
		newAgentCronExecutor(sys),
		ctx, filepath.Join(dataDir, "cron-runs"),
		cron.WithEventSink(cronEventSink{emit: sys.emitEvent}),
		cron.WithJobAlive(func(id string) bool {
			_, ok := cronScheduler.GetJob(id)
			return ok
		}),
	)
	sys.cronR = cronRunner
	cronScheduler.Start(cronRunner.Fire, cronRunner.RemoveJob)
	t.Cleanup(func() {
		cronScheduler.Stop()
		mcpManager.CloseAll()
		cancel()
		memSys.Close()
	})
	return sys
}

func TestFacadeSessionLifecycle(t *testing.T) {
	const seedID = "s-seed"
	sys := newFacadeTestSystem(t, func(store *session.Store, ws workspace.Workspace) {
		if err := store.Save(seedID, nil, []TurnSummary{{
			Items: []TurnItem{{Kind: TurnItemKindUser, Text: "你好"}}, Final: "你好！", Result: "done",
		}}); err != nil {
			t.Fatal(err)
		}
		if !store.Create(SessionMeta{ID: seedID, Title: "旧标题", UpdatedAt: time.Now().Unix(), WorkspaceID: ws.ID, WorkDir: ws.Path}) {
			t.Fatal("创建测试会话索引失败")
		}
	})
	if metas := sys.ListSessions(); len(metas) != 1 || metas[0].ID != seedID {
		t.Fatalf("会话列表 = %+v", metas)
	}
	if turns := sys.HistoryTurns(seedID); len(turns) != 1 || len(turns[0].UserTexts()) != 1 || turns[0].UserTexts()[0] != "你好" {
		t.Errorf("历史回合 = %+v", turns)
	}
	exportPath := filepath.Join(t.TempDir(), "session.md")
	if err := sys.ExportSession(seedID, exportPath); err != nil {
		t.Errorf("ExportSession: %v", err)
	}

	wsID := sys.Workspaces()[0].ID
	meta, err := sys.NewSession(wsID, false)
	if err != nil || meta.ID == "" || meta.ID == seedID {
		t.Fatalf("NewSession = (%+v, %v)", meta, err)
	}
	if again, err := sys.NewSession(wsID, false); err != nil || again.ID == meta.ID {
		t.Fatalf("应可创建第二个并行会话: (%+v, %v)", again, err)
	}
	if err := sys.DeleteSession(meta.ID, false); err != nil {
		t.Fatalf("删除空闲会话应成功: %v", err)
	}
	if err := sys.DeleteSession(meta.ID, false); err == nil {
		t.Error("重复删除应返回错误")
	}
	if err := sys.DeleteSession(seedID, false); err != nil {
		t.Fatalf("删除 seed 会话应成功: %v", err)
	}
	for _, m := range sys.ListSessions() {
		if m.ID == seedID || m.ID == meta.ID {
			t.Errorf("删除后索引仍包含已删会话: %+v", m)
		}
	}
}

func TestFacadeConfigAndPermissions(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)
	cfg := sys.Config()
	if cfg.Version != Version || cfg.ConfigPath == "" {
		t.Errorf("Config 快照缺少基础字段: %+v", cfg)
	}

	models := []ModelEntry{{Name: "m1", BaseURL: "https://api.example.test/v1", APIKey: "sk-test"}}
	if err := sys.SaveModelsAndSubagentModel(models, "m1", ""); err != nil {
		t.Fatalf("SaveModelsAndSubagentModel: %v", err)
	}
	if err := sys.SaveModelsAndSubagentModel(models, "missing", ""); err == nil {
		t.Error("保存不存在的当前模型应报错")
	}
	if err := sys.SetSMTP(SMTPConfig{Host: "smtp.example.test", Port: 587}); err != nil {
		t.Errorf("SetSMTP: %v", err)
	}
	if err := sys.SetWebSearch(WebSearchConfig{Provider: config.WebSearchProviderTavily, TavilyAPIKey: "tv", MaxResults: 7}); err != nil {
		t.Errorf("SetWebSearch: %v", err)
	}
	if err := sys.SetToolEnabled("bash", false); err != nil {
		t.Errorf("SetToolEnabled: %v", err)
	}
	var bashEnabled *bool
	for _, info := range sys.ListTools() {
		if info.Name == "bash" {
			v := info.Enabled
			bashEnabled = &v
		}
	}
	if bashEnabled == nil || *bashEnabled {
		t.Errorf("bash 应显示为已禁用: %v", bashEnabled)
	}
	if err := sys.SetPermissionMode(PermissionTargetDefault, config.PermissionAsk); err != nil {
		t.Errorf("SetPermissionMode: %v", err)
	}
	if perm := sys.Permissions(); perm.Default != config.PermissionAsk || len(perm.ToolNames) == 0 {
		t.Errorf("Permissions = %+v", perm)
	}
	if err := sys.SetSkillEnabled("demo", false); err != nil {
		t.Errorf("SetSkillEnabled 应允许记录禁用项: %v", err)
	}
	if err := sys.SetSensitiveWordEnabled(true); err != nil {
		t.Errorf("SetSensitiveWordEnabled: %v", err)
	}
	if err := sys.TestSMTP(SMTPConfig{}, "to@example.com"); err == nil || !strings.Contains(err.Error(), "SMTP 未配置完整") {
		t.Errorf("不完整 SMTP 测试发信应报明确错误: %v", err)
	}
	if err := sys.SetScriptHooks([]ScriptHookConfig{{Event: hooks.ScriptEventPreToolUse, Command: "echo", Matcher: "bash"}}); err != nil {
		t.Errorf("SetScriptHooks: %v", err)
	}
	if got := sys.ScriptHooks(); len(got) != 1 || got[0].Command != "echo" {
		t.Errorf("ScriptHooks = %+v", got)
	}
	if err := sys.SetScriptHooks([]ScriptHookConfig{{Event: "bogus", Command: "echo"}}); err == nil {
		t.Error("非法事件应校验失败")
	}
	if got := sys.ContextUsage(sys.Workspaces()[0].ID); got.Tokens < 0 || got.Percent < 0 {
		t.Errorf("ContextUsage 异常: %+v", got)
	}
	sys.SetOnEvent(func(AgentEvent) {})
	sys.SetOnEvent(nil)
	sys.Cancel("")
}

func TestFacadeMemorySkillsAndMCP(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)

	if err := sys.WriteMemory("- 偏好：正文内容"); err != nil {
		t.Fatalf("WriteMemory: %v", err)
	}
	if got := sys.GetMemory(); got != "- 偏好：正文内容" {
		t.Errorf("GetMemory = %q", got)
	}
	if err := sys.WriteMemory(""); err != nil {
		t.Errorf("清空记忆: %v", err)
	}
	if got := sys.GetMemory(); got != "" {
		t.Errorf("清空后 GetMemory = %q", got)
	}

	content := "---\nname: demo\ndescription: 演示技能\n---\n\n做演示。\n"
	if err := sys.WriteSkill("", content); err != nil {
		t.Fatalf("WriteSkill: %v", err)
	}
	if sk, ok := sys.GetSkill("demo"); !ok || sk.Name != "demo" {
		t.Errorf("GetSkill = %+v, %v", sk, ok)
	}
	var demoFound bool
	for _, e := range sys.ListSkills() {
		if e.Name == "demo" {
			demoFound = true
			if e.Source != "" || e.ReadOnly {
				t.Errorf("用户技能条目不应只读: %+v", e)
			}
		}
	}
	if !demoFound {
		t.Errorf("ListSkills 缺少 demo: %+v", sys.ListSkills())
	}
	if err := sys.DeleteSkill("demo"); err != nil {
		t.Errorf("DeleteSkill: %v", err)
	}
	if err := sys.DeleteSkill("demo"); err == nil {
		t.Error("删除不存在的技能应报错")
	}

	if err := sys.AddMCPServer("demo", config.TransportStdio, "", "echo", []string{"hi"}, nil, nil, ""); err != nil {
		t.Fatalf("AddMCPServer: %v", err)
	}
	mc, ok := sys.GetMCPServerConfig("demo")
	if !ok || mc.Command != "echo" || len(mc.Args) != 1 {
		t.Errorf("GetMCPServerConfig = %+v, %v", mc, ok)
	}
	if _, ok := sys.GetMCPServerConfig("missing"); ok {
		t.Error("不存在的 MCP 服务器应返回 false")
	}
	if err := sys.SetMCPToolEnabled("demo", "t1", false); err != nil {
		t.Errorf("SetMCPToolEnabled: %v", err)
	}
	// 禁用连接路径（不触发异步重连），再验证断开与删除。
	if err := sys.SetMCPServerEnabled("demo", false); err != nil {
		t.Errorf("SetMCPServerEnabled: %v", err)
	}
	if err := sys.SetMCPServerEnabled("missing", true); err == nil {
		t.Error("不存在的 MCP 服务器应报错")
	}
	sys.DisconnectMCPServer("demo")
	if servers := sys.ListMCPServers(); len(servers) != 1 || servers[0].Enabled {
		t.Errorf("ListMCPServers = %+v", servers)
	}
	if err := sys.RemoveMCPServer("demo"); err != nil {
		t.Errorf("RemoveMCPServer: %v", err)
	}
	if err := sys.RemoveMCPServer("demo"); err == nil {
		t.Error("删除不存在的 MCP 服务器应报错")
	}
}

func TestFacadeCronCRUD(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)
	if err := sys.cfg.SetModels([]config.ModelConfig{{Name: "m1", BaseURL: "https://example.com/v1", APIKey: "k"}}, "m1"); err != nil {
		t.Fatal(err)
	}
	wsID := sys.Workspaces()[0].ID
	job, err := sys.CreateCronJob(JobSpec{Kind: CronKindRecurring, Cron: "0 * * * *", Prompt: "每小时一次", Model: "m1", WorkspaceID: wsID})
	if err != nil {
		t.Fatalf("CreateCronJob: %v", err)
	}
	if job.ID == "" || job.Cron != "0 * * * *" || job.Model != "m1" {
		t.Errorf("创建结果 = %+v", job)
	}
	if _, err := sys.CreateCronJob(JobSpec{Kind: CronKindRecurring, Cron: "bad", Prompt: "x", Model: "m1", WorkspaceID: wsID}); err == nil {
		t.Error("非法 cron 表达式应报错")
	}
	if _, err := sys.CreateCronJob(JobSpec{Kind: CronKindRecurring, Cron: "0 * * * *", Prompt: "x", Model: "m1"}); err == nil {
		t.Error("未绑定工作区的任务应拒绝创建")
	}
	if follow, err := sys.CreateCronJob(JobSpec{Kind: CronKindRecurring, Cron: "0 * * * *", Prompt: "跟随默认", WorkspaceID: wsID}); err != nil {
		t.Fatalf("未指定模型的任务应跟随默认模型创建: %v", err)
	} else if follow.Model != "" || !sys.DeleteCronJob(follow.ID) {
		t.Fatalf("未指定模型的任务应保留空模型并跟随默认: %+v", follow)
	}
	if _, err := sys.CreateCronJob(JobSpec{Kind: CronKindRecurring, Cron: "0 * * * *", Prompt: "x", Model: "missing", WorkspaceID: wsID}); err == nil {
		t.Error("模型不存在的任务应拒绝创建")
	}
	if jobs := sys.ListCronJobs(); len(jobs) != 1 || jobs[0].ID != job.ID {
		t.Errorf("ListCronJobs = %+v", jobs)
	}
	if err := sys.UpdateCronJob(job.ID, JobSpec{Kind: CronKindRecurring, Cron: "*/5 * * * *", Prompt: "改过", Model: "m1", WorkspaceID: wsID}); err != nil {
		t.Errorf("UpdateCronJob: %v", err)
	}
	if err := sys.UpdateCronJob(job.ID, JobSpec{Kind: CronKindRecurring, Cron: "*/5 * * * *", Prompt: "改过", Model: "missing", WorkspaceID: wsID}); err == nil {
		t.Error("更新到不存在模型应报错")
	}
	if err := sys.UpdateCronJob("missing", JobSpec{Kind: CronKindRecurring, Cron: "*/5 * * * *", Prompt: "x", Model: "m1", WorkspaceID: wsID}); err == nil {
		t.Error("更新不存在任务应报错")
	}
	if !sys.PauseCronJob(job.ID, true) {
		t.Error("暂停任务应成功")
	}
	if jobs := sys.ListCronJobs(); len(jobs) != 1 || jobs[0].State != CronStatePaused {
		t.Errorf("暂停后状态 = %+v", jobs)
	}
	if runs := sys.CronRuns(job.ID); len(runs) != 0 {
		t.Errorf("初始运行历史应为空: %+v", runs)
	}
	if sys.CronRunning()[job.ID] {
		t.Error("未运行的任务不应出现在运行集合")
	}
	if sys.CancelCronRun(job.ID) {
		t.Error("未运行的任务取消失败")
	}
	if sys.RunCronNow("missing") {
		t.Error("手动触发不存在的任务应返回 false")
	}
	if !sys.DeleteCronJob(job.ID) {
		t.Error("删除任务应成功")
	}
	if sys.DeleteCronJob(job.ID) {
		t.Error("重复删除应返回 false")
	}
}
