package backend

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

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
	"desktop-agent/backend/usage"
	"desktop-agent/backend/workspace"
)

// newFacadeTestSystem 按 Setup 的装配顺序构造一个完整 System（跳过全局 logger
// 初始化、调度循环与 MCP 自动重连，避免测试间全局副作用），用于门面行为测试。
func newFacadeTestSystem(t *testing.T, seed func(*session.Store)) *System {
	t.Helper()
	dataDir := t.TempDir()
	cfg := config.LoadConfigFrom(config.ConfigPath(dataDir))
	ws := workspace.NewRoot(t.TempDir(), workspace.Options{
		StatePath: filepath.Join(dataDir, "workspace.json"),
		DataDir:   dataDir,
	})
	catalog := setupSkills(dataDir, cfg)
	memSys := memory.NewMemorySystem(filepath.Join(dataDir, ".memory"))
	soulStore := soul.NewStore(dataDir)
	artifactSvc := artifact.NewService(filepath.Join(dataDir, "artifacts"))
	todoStore := plan.NewStore()
	toolReg := setupTools(ws, todoStore, catalog, configToolPorts{cfg: cfg})
	cronScheduler := setupCron(dataDir, toolReg)
	mcpManager := mcp.NewMCPManager(cfg, context.Background())
	swSvc := setupSensitiveWord(dataDir, cfg)
	hookSys := setupHooks(cfg, swSvc, ws)
	sessions := session.NewStore(filepath.Join(dataDir, ".sessions"))
	cronSessions := session.NewStore(filepath.Join(dataDir, ".cron-sessions"))
	if seed != nil {
		seed(sessions)
	}
	ctx, cancel := context.WithCancel(context.Background())
	mainAgent := agent.NewAgent(agent.Params{
		Cfg:       cfg,
		Tools:     toolReg,
		Hooks:     hookSys,
		Catalog:   catalog,
		Memory:    memSys,
		Soul:      soulStore,
		Workspace: ws,
		DataDir:   dataDir,
		Artifacts: artifactSvc,
		MCP:       mcpManager,
		Todos:     todoStore,
		Sessions:  sessions,
	})
	askUser := func(ctx context.Context, question string, options []string) (string, bool, bool) {
		ans, ok := hookSys.AskUser(ctx, hooks.UserQuestion{
			Question: question,
			Options:  append([]string(nil), options...),
		})
		return ans.Choice, ans.Cancelled, ok
	}
	registerMainOnlyTools(toolReg, mainAgent, memSys, askUser)
	mainAgent.Start()
	hookSys.SetSession(mainAgent.SessionID())
	cronRunner := cron.NewRunner(
		newAgentCronExecutor(agent.Params{
			Cfg: cfg, Tools: toolReg, Catalog: catalog, Memory: memSys, Soul: soulStore,
			Workspace: ws, DataDir: dataDir, Artifacts: artifactSvc, MCP: mcpManager, Sessions: cronSessions,
		}, swSvc),
		ctx, filepath.Join(dataDir, "cron-runs"),
		cron.WithEventSink(cronEventSink{reporter: mainAgent}),
		cron.WithJobAlive(func(id string) bool {
			_, ok := cronScheduler.GetJob(id)
			return ok
		}),
	)
	cronScheduler.Start(cronRunner.Fire, cronRunner.RemoveJob)
	usageStore := usage.NewStore(filepath.Join(dataDir, "usage.json"))
	sys := &System{
		cfg: cfg, ctx: ctx, cancel: cancel, ws: ws, dataDir: dataDir,
		tools: toolReg, agent: mainAgent, hooks: hookSys, cron: cronScheduler,
		mcp: mcpManager, todos: todoStore, skills: catalog, memory: memSys, artifacts: artifactSvc, soul: soulStore,
		cronR: cronRunner, sw: swSvc, usage: usageStore, plugins: plugin.NewManager(dataDir),
	}
	sys.engine = NewTurnEngine(TurnDeps{Ctx: ctx, Agent: mainAgent, Todos: todoStore})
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
	sys := newFacadeTestSystem(t, func(store *session.Store) {
		if err := store.Save(seedID, nil, []TurnSummary{{
			Items: []TurnItem{{Kind: TurnItemKindUser, Text: "你好"}}, Final: "你好！", Result: "done",
		}}); err != nil {
			t.Fatal(err)
		}
		store.UpdateIndex(seedID, "旧标题")
	})
	if sys.SessionID() != seedID {
		t.Fatalf("应恢复最近会话 %q, got %q", seedID, sys.SessionID())
	}
	if turns := sys.HistoryTurns(); len(turns) != 1 || len(turns[0].UserTexts()) != 1 || turns[0].UserTexts()[0] != "你好" {
		t.Errorf("历史回合 = %+v", turns)
	}
	exportPath := filepath.Join(t.TempDir(), "session.md")
	if err := sys.ExportSession(seedID, exportPath); err != nil {
		t.Errorf("ExportSession: %v", err)
	}

	if !sys.RenameSession(seedID, "  新标题  ") {
		t.Fatal("重命名已存在会话应成功")
	}
	if metas := sys.ListSessions(); len(metas) != 1 || metas[0].Title != "新标题" {
		t.Errorf("重命名后索引 = %+v", metas)
	}
	if sys.RenameSession(seedID, "   ") || sys.RenameSession("missing", "x") {
		t.Error("空标题或不存在的会话应重命名失败")
	}

	newID := sys.NewSession()
	if newID == "" || newID == seedID || sys.SessionID() != newID {
		t.Fatalf("NewSession = %q, SessionID = %q", newID, sys.SessionID())
	}
	if !sys.SwitchSession(seedID) || sys.SessionID() != seedID {
		t.Error("切换回已存在会话应成功")
	}
	if sys.SwitchSession("missing") {
		t.Error("切换到不存在会话应失败")
	}
	if !sys.DeleteSession(seedID) {
		t.Fatal("删除当前会话应成功")
	}
	if sys.DeleteSession(seedID) {
		t.Error("重复删除应返回 false")
	}
	if len(sys.ListSessions()) != 0 {
		t.Errorf("删除后索引应为空: %+v", sys.ListSessions())
	}
	if sys.SessionID() == "" || sys.SessionID() == seedID {
		t.Errorf("删除当前会话后应切到新会话: %q", sys.SessionID())
	}
}

func TestFacadeConfigAndPermissions(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)
	cfg := sys.Config()
	if cfg.Version != Version || cfg.ConfigPath == "" || cfg.WorkDir == "" {
		t.Errorf("Config 快照缺少基础字段: %+v", cfg)
	}

	models := []ModelEntry{{Name: "m1", BaseURL: "https://api.example.test/v1", APIKey: "sk-test"}}
	if err := sys.SaveModels(models, "m1"); err != nil {
		t.Fatalf("SaveModels: %v", err)
	}
	if err := sys.SetActiveModel("m1"); err != nil {
		t.Errorf("SetActiveModel: %v", err)
	}
	if err := sys.SetActiveModel("missing"); err == nil {
		t.Error("切换到不存在的模型应报错")
	}
	if err := sys.SetSMTP(SMTPConfig{Host: "smtp.example.test", Port: 587}); err != nil {
		t.Errorf("SetSMTP: %v", err)
	}
	if err := sys.SetWebSearch(WebSearchConfig{Provider: config.WebSearchProviderTavily, TavilyAPIKey: "tv", MaxResults: 7}); err != nil {
		t.Errorf("SetWebSearch: %v", err)
	}
	if err := sys.SetTimezone("Asia/Shanghai"); err != nil {
		t.Errorf("SetTimezone: %v", err)
	}
	if err := sys.SetTimezone("Bad/Zone"); err == nil {
		t.Error("非法时区应报错")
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
	if got := sys.ContextUsage(); got.Tokens < 0 || got.Percent < 0 {
		t.Errorf("ContextUsage 异常: %+v", got)
	}
	sys.SetOnEvent(func(AgentEvent) {})
	sys.SetOnEvent(nil)
	sys.Cancel()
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
	job, err := sys.CreateCronJob(JobSpec{Kind: CronKindRecurring, Cron: "0 * * * *", Prompt: "每小时一次"})
	if err != nil {
		t.Fatalf("CreateCronJob: %v", err)
	}
	if job.ID == "" || job.Cron != "0 * * * *" {
		t.Errorf("创建结果 = %+v", job)
	}
	if _, err := sys.CreateCronJob(JobSpec{Kind: CronKindRecurring, Cron: "bad", Prompt: "x"}); err == nil {
		t.Error("非法 cron 表达式应报错")
	}
	if jobs := sys.ListCronJobs(); len(jobs) != 1 || jobs[0].ID != job.ID {
		t.Errorf("ListCronJobs = %+v", jobs)
	}
	if err := sys.UpdateCronJob(job.ID, JobSpec{Kind: CronKindRecurring, Cron: "*/5 * * * *", Prompt: "改过"}); err != nil {
		t.Errorf("UpdateCronJob: %v", err)
	}
	if err := sys.UpdateCronJob("missing", JobSpec{Kind: CronKindRecurring, Cron: "*/5 * * * *", Prompt: "x"}); err == nil {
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
