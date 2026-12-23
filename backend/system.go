package backend

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/changes"
	"desktop-agent/backend/config"
	"desktop-agent/backend/cron"
	"desktop-agent/backend/fileutil"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/keychain"
	logkit "desktop-agent/backend/logger"
	"desktop-agent/backend/mailer"
	"desktop-agent/backend/mcp"
	"desktop-agent/backend/memory"
	"desktop-agent/backend/plan"
	"desktop-agent/backend/plugin"
	"desktop-agent/backend/safego"
	"desktop-agent/backend/sensitiveword"
	"desktop-agent/backend/session"
	"desktop-agent/backend/skill"
	"desktop-agent/backend/tools"
	"desktop-agent/backend/usage"
	"desktop-agent/backend/usercommand"
	"desktop-agent/backend/workspace"
)

// System 是后端的组装结果。
type System struct {
	log     *slog.Logger // 未注入时回退进程默认日志器
	cfg     *config.Config
	ctx     context.Context
	cancel  context.CancelFunc // ctx 的取消函数（Shutdown 时中止运行中的回合）
	ws      *workspace.Root    // 当前工作区（可切换；持久化当前目录与最近目录）
	dataDir string             // 用户级数据根（日志导出等应用数据写入）

	tools    *tools.ToolRegistry
	agent    *agent.Agent
	hooks    *hooks.HookSystem
	cron     *cron.CronScheduler
	mcp      *mcp.MCPManager
	plugins  *plugin.Manager
	todos    *plan.Store
	skills   *skill.SkillCatalog
	memory   *memory.MemorySystem
	engine   *TurnEngine
	cronR    *cron.Runner           // cron 执行器（面板运行史/手动触发经此访问）
	sw       *sensitiveword.Service // 敏感词检测服务（始终非 nil；开关在 Service 内）
	usage    *usage.Store           // token 用量统计
	changes  *changes.Tracker       // 工作区文件变更审阅与回滚
	jobs     *tools.JobManager      // 后台 shell 任务
	secrets  keychain.Store         // 模型 API Key 钥匙串
	commands *usercommand.Catalog   // 用户自定义斜杠命令

	// mcpOpSeq 为每个 MCP 服务器记录最近一次连接/断开操作序号，避免快速切换时
	// 旧的异步 Connect goroutine 覆盖新状态（零值可用，首次操作时懒初始化）。
	mcpOpMu  sync.Mutex
	mcpOpSeq map[string]uint64

	// shutdownOnce 保证清理只执行一次：信号路径与窗口关闭路径可并发/重复
	// 调用 Shutdown，后到者在首个清理完成后立即返回。
	shutdownOnce sync.Once
}

// beginMCPOp 为指定服务器推进一代操作序号并返回新序号。
func (s *System) beginMCPOp(serverID string) uint64 {
	s.mcpOpMu.Lock()
	defer s.mcpOpMu.Unlock()
	if s.mcpOpSeq == nil {
		s.mcpOpSeq = make(map[string]uint64)
	}
	s.mcpOpSeq[serverID]++
	return s.mcpOpSeq[serverID]
}

// mcpOpCurrent 判断给定操作序号是否仍为该服务器的最新操作。
func (s *System) mcpOpCurrent(serverID string, seq uint64) bool {
	s.mcpOpMu.Lock()
	defer s.mcpOpMu.Unlock()
	return s.mcpOpSeq[serverID] == seq
}

// connectMCPAsync 在后台连接 MCP 服务器；若期间发生更新的连接/断开操作则跳过。
func (s *System) connectMCPAsync(task, serverID string, seq uint64, logMsg string) {
	safego.Go(task, func() {
		if !s.mcpOpCurrent(serverID, seq) {
			return
		}
		if msg := s.mcp.Connect(serverID); msg != "" && s.mcpOpCurrent(serverID, seq) {
			s.logger().Warn(logMsg, "server", serverID, "msg", msg)
		}
	})
}

// logger 返回注入的日志器（未注入时回退进程默认日志器）。
func (s *System) logger() *slog.Logger { return logkit.Or(s.log) }

// Shutdown 是优雅退出的统一清理入口（窗口关闭 / SIGINT / SIGTERM 时调用）。
// 幂等：信号 goroutine 与主线程并发或重复调用时清理只跑一次。
// 依次关门（拒绝新回合）、取消运行中工作、三路并行收尾（停调度循环、等主回合、
// 等 cron 在飞任务，各带超时兜底）、关闭 MCP 子进程与记忆库、释放日志句柄。
// 前端 poller goroutine 随进程退出自然终止，关闭记忆库后读到空列表不报错。
func (s *System) Shutdown() {
	s.shutdownOnce.Do(func() {
		s.logger().Info("shutdown started")
		// 先关门再取消/等待：否则新回合可能在 Wait 归零与 inflight.Add 之间复活。
		s.engine.BeginShutdown()
		s.cancel()
		// 三路并行收尾，总耗时取最慢一路：cron.Stop 停调度循环并阻止新触发，
		// 已在执行的任务由上层 ctx 取消，迟到触发拿到已取消的 ctx 立即返回。
		// 主回合与 cron 在飞任务等 Agent.Run / Runner.Execute 返回再收尾，
		// 硬杀会截断正在写文件或发请求的工具。
		var wg sync.WaitGroup
		wg.Add(3)
		safego.Go("shutdown.cron", func() {
			defer wg.Done()
			s.cron.Stop()
		})
		safego.Go("shutdown.turn", func() {
			defer wg.Done()
			s.engine.Wait(10 * time.Second)
		})
		safego.Go("shutdown.cronRun", func() {
			defer wg.Done()
			if s.cronR != nil {
				s.cronR.Wait(10 * time.Second)
			}
		})
		wg.Wait()

		// 在飞回合已结束、日志尚未关闭时触发 SessionEnd，脚本可记录/清理会话。
		if s.agent != nil {
			s.agent.EndSession("prompt_input_exit")
		}
		if s.jobs != nil {
			s.jobs.KillAll()
		}
		s.mcp.CloseAll()
		// 在飞回合已结束（或超时放弃等待），此时关闭记忆库；
		// 迟到的读写落到「记忆库不可用」的降级路径，不会访问已关闭的句柄。
		s.memory.Close()
		// 最后关日志：之后的 slog 输出丢弃（进程即将退出），提前关会丢收尾日志。
		logkit.Close()
	})
}

// Setup 初始化全部后端组件并返回组装好的 System。
// rootCtx 是进程生命周期根 ctx（main 经 signal.NotifyContext 提供）：
// 取消即通知运行中的回合/调度器退出。
func Setup(rootCtx context.Context) *System {
	startupDir := workspace.Cwd()      // 启动时工作目录（持久化无效时的回退）
	dataDir := userDataDir(startupDir) // 用户级数据根（~/.desktop-agent，且不在工作区内）
	// 日志最先初始化：后续装配的组件都以它为注入日志器，启动期告警也能落盘。
	logPath := logkit.Init(dataDir)
	log := slog.Default()
	ws := workspace.LoadRoot(startupDir, workspace.Options{
		StatePath: filepath.Join(dataDir, "workspace.json"),
		DataDir:   dataDir,
		Logger:    log,
	})
	workDir := ws.Current()
	// 配置必须挂在隔离后的 dataDir 下：数据根被移出工作区时，
	// 留在 home 里的 config.json 仍能被文件工具按相对路径读到 API Key。
	cfg := config.LoadConfigFrom(config.ConfigPath(dataDir), log)
	secrets := keychain.New("desktop-agent", filepath.Join(dataDir, "secrets.json"), log)
	cfg.HydrateModelKeys(func(account string) (string, error) { return secrets.Get(account) })
	// 清扫崩溃/退出残留的临时写入文件（数据文件权限由 fileutil 在创建时固定）。
	fileutil.CleanTempFiles(dataDir)
	// 根 ctx 再包一层可取消 ctx：Shutdown 时由 System 主动取消，
	// 传播到 TurnEngine 回合 / cron runner 派生 ctx，中止运行中工作。
	ctx, cancel := context.WithCancel(rootCtx)
	log.Info("startup", "version", Version, "workDir", workDir, "dataDir", dataDir, "logFile", logPath)

	catalog := setupSkills(dataDir, cfg, log)
	// 插件管理器先于依赖它的子系统装配：启动时重扫已安装插件并挂载已启用插件的外部技能。
	pluginMgr := plugin.NewManager(dataDir, cfg, log)
	pluginMgr.CleanTempDirs()
	pluginSubagents := &pluginSubagentCatalog{m: pluginMgr, cfg: cfg}
	if err := syncPluginSkills(catalog, pluginMgr); err != nil {
		log.Warn("plugin: sync skills on startup failed", "error", err)
	}
	memSys := memory.NewMemorySystem(filepath.Join(dataDir, ".memory"), log)
	memSys.SetEnabled(cfg.MemoryEnabled())
	todoStore := plan.NewStore() // todo_write 的外部可读存储（计划面板轮询）
	usageStore := usage.NewStore(filepath.Join(dataDir, "usage.json"), log)
	changeTracker := changes.NewTracker(dataDir, log)
	jobManager := tools.NewJobManager()
	userCommands := usercommand.NewCatalog(filepath.Join(dataDir, "commands"), log)
	toolReg := setupToolsWithJobs(ws, todoStore, catalog, configToolPorts{cfg: cfg}, jobManager, changeTracker, log)
	cronScheduler := setupCron(dataDir, toolReg, log)
	// MCP 服务器视图 = 用户配置 + 已启用插件声明的服务器（插件服务器带命名空间）。
	mcpCatalog := &pluginMCPCatalog{cfg: cfg, plugins: pluginMgr}
	mcpManager := mcp.NewMCPManager(mcpCatalog, rootCtx, log)
	swSvc := setupSensitiveWord(dataDir, cfg, log)
	hookSys := setupHooksWithPlugins(cfg, swSvc, ws, pluginHooksProvider(pluginMgr), log)
	// 主会话与 cron 会话分库：cron 触发不应改写主会话索引，
	// 否则重启时「最近会话」会变成定时任务，历史列表也会被 cron 会话塞满。
	sessions := session.NewStore(filepath.Join(dataDir, ".sessions"), log)
	cronSessions := session.NewStore(filepath.Join(dataDir, ".cron-sessions"), log)

	// 创建 Agent（依赖经 Params 显式注入；会话恢复与 SessionStart 在 Start 中完成）。
	mainAgent := agent.NewAgent(agent.Params{
		Cfg:       cfg,
		Tools:     toolReg,
		Hooks:     hookSys,
		Catalog:   catalog,
		Memory:    memSys,
		Workspace: ws,
		DataDir:   dataDir,
		MCP:       mcpManager,
		Todos:     todoStore,
		Sessions:  sessions,
		Subagents: pluginSubagents,
		Usage:     usageStore,
		Jobs:      jobManager,
		Changes:   changeTracker,
		Log:       log,
	})

	// ask_user 只挂主 Agent：cron / 子代理没有 UI 通道，问了也只会降级。
	registerMainOnlyTools(toolReg, mainAgent, memSys, askUserAdapter(hookSys))

	// 装配完成后再走启动生命周期：恢复/新建会话、初始化系统提示上下文并触发
	// SessionStart(startup)；此时候选的专属工具已挂好。
	mainAgent.Start()

	// 会话级审批记忆归属当前会话：启动时对齐主代理恢复的会话，此后由门面的
	// 会话新建/切换/删除入口同步（见 facade.go）。
	hookSys.SetSession(mainAgent.SessionID())

	// cron 执行域：执行器端口由 agent 适配器实现（per-job 专属会话执行），
	// 事件端口经 Options 注入；调度器与执行器在组装根会合，两个领域包
	// 互不依赖。任务存在性经函数端口注入，Runner 不反向依赖调度器类型。
	cronRunner := cron.NewRunner(
		newAgentCronExecutor(agent.Params{
			Cfg:       cfg,
			Tools:     toolReg,
			Catalog:   catalog,
			Memory:    memSys,
			Workspace: ws,
			DataDir:   dataDir,
			MCP:       mcpManager,
			Sessions:  cronSessions,
			Subagents: pluginSubagents,
			Usage:     usageStore,
			Jobs:      jobManager,
			Changes:   changeTracker,
			Log:       log,
		}, swSvc, pluginHooksProvider(pluginMgr)),
		ctx, filepath.Join(dataDir, "cron-runs"),
		cron.WithLogger(log),
		cron.WithEventSink(cronEventSink{reporter: mainAgent}),
		cron.WithJobAlive(func(id string) bool {
			_, ok := cronScheduler.GetJob(id)
			return ok
		}),
	)
	// 任务删除通知执行器：取消正在运行的执行（RemoveJob，运行态一并摘除）。
	// 尚未开始的迟到触发由 fire 拿锁后复查任务存在性自行丢弃；
	// 两层合起来保证已删任务不再执行、不产生幽灵结果事件。
	cronScheduler.Start(cronRunner.Fire, cronRunner.RemoveJob)

	startMCPReconnect(mcpManager, log)

	sys := &System{
		log:      log,
		cfg:      cfg,
		ctx:      ctx,
		cancel:   cancel,
		ws:       ws,
		dataDir:  dataDir,
		tools:    toolReg,
		agent:    mainAgent,
		hooks:    hookSys,
		cron:     cronScheduler,
		mcp:      mcpManager,
		plugins:  pluginMgr,
		todos:    todoStore,
		skills:   catalog,
		memory:   memSys,
		cronR:    cronRunner,
		sw:       swSvc,
		usage:    usageStore,
		changes:  changeTracker,
		jobs:     jobManager,
		secrets:  secrets,
		commands: userCommands,
	}
	sys.engine = NewTurnEngine(TurnDeps{Ctx: ctx, Agent: mainAgent, Todos: todoStore})
	return sys
}

// registerMainOnlyTools 注册只有主 Agent 可用的工具。
// spawn_subagent 须在 mainAgent 创建之后、cron Agent 从共享表克隆之前注册，
// 否则 cron 拿不到它。memory_write / memory_read / memory_search 只挂主 Agent，不进共享 toolReg：
// 记忆写入收口在 memory_write 单一显式通道，cron 与子代理都不写记忆；
// 记忆只读面（memory_read / memory_search）由 cron 在构造专属 Agent 时自行补挂，子代理不读记忆。
// ask_user 同理只挂主 Agent，只有它有 UI 通道。
func registerMainOnlyTools(toolReg *tools.ToolRegistry, mainAgent *agent.Agent, memSys *memory.MemorySystem, askUser tools.AskUserFunc) {
	subagentTool := tools.NewSpawnSubagentTool(mainAgent)
	toolReg.Register(subagentTool)
	mainAgent.RegisterTool(subagentTool)
	mainAgent.RegisterTool(tools.NewMemoryWriteTool(memSys))
	mainAgent.RegisterTool(tools.NewMemoryReadTool(memSys))
	mainAgent.RegisterTool(tools.NewMemorySearchTool(memSys))
	mainAgent.RegisterTool(tools.NewAskUserTool(askUser))
}

// startMCPReconnect 按持久化的启用状态恢复 MCP 连接：stdio 子进程随进程退出
// 关闭，重启后逐个串行重连；失败只记 warn，不阻断启动。
func startMCPReconnect(m *mcp.MCPManager, log *slog.Logger) {
	safego.Go("mcp.reconnect", func() {
		for _, st := range m.ServerStatuses() {
			if st.Enabled && !st.Connected {
				if msg := m.Connect(st.Name); msg != "" {
					log.Warn("mcp: auto-reconnect failed", "server", st.Name, "msg", msg)
				}
			}
		}
	})
}

// setupSkills 初始化技能目录与注册表
// （用户级：与配置同在 ~/.desktop-agent，跨项目共享；禁用判定接入配置中心）。
func setupSkills(dataDir string, cfg *config.Config, loggers ...*slog.Logger) *skill.SkillCatalog {
	skillsDir := filepath.Join(dataDir, "skills")
	catalog := skill.NewSkillCatalog(skillsDir, loggers...)
	catalog.SetEnabledFn(cfg.IsSkillEnabled)
	return catalog
}

// toolConfigPorts 是内置工具所需的动态配置端口集合：
// 时区、联网搜索、发信均每次调用读取最新配置，设置保存后免重启生效。
type toolConfigPorts interface {
	tools.TimezoneProvider
	tools.WebSearchOptionsProvider
	tools.EmailSender
}

// configToolPorts 把配置中心适配为内置工具依赖的三个小接口。
type configToolPorts struct{ cfg *config.Config }

func (p configToolPorts) TimezoneInfo() string { return p.cfg.TimezoneInfo() }

func (p configToolPorts) WebSearchOptions() tools.WebSearchOptions {
	webSearch := p.cfg.WebSearchInfo()
	return tools.WebSearchOptions{
		Provider:     webSearch.Provider,
		BraveAPIKey:  webSearch.BraveAPIKey,
		TavilyAPIKey: webSearch.TavilyAPIKey,
		MaxResults:   webSearch.MaxResults,
	}
}

func (p configToolPorts) Send(to, subject, body string) error {
	return mailer.New(p.cfg.SMTPInfo()).Send(to, subject, body)
}

// setupTools 初始化内置工具注册表（工作区/文件类/todo/技能/compact/time/web/邮件）。
func setupTools(workDir workspace.Provider, todoStore *plan.Store, catalog *skill.SkillCatalog, ports toolConfigPorts, loggers ...*slog.Logger) *tools.ToolRegistry {
	return setupToolsWithJobs(workDir, todoStore, catalog, ports, tools.NewJobManager(), nil, loggers...)
}

// setupToolsWithJobs 同 setupTools，并注入共享后台任务管理器与文件变更跟踪器。
func setupToolsWithJobs(workDir workspace.Provider, todoStore *plan.Store, catalog *skill.SkillCatalog, ports toolConfigPorts, jobs *tools.JobManager, tracker *changes.Tracker, loggers ...*slog.Logger) *tools.ToolRegistry {
	toolReg := tools.NewToolRegistry()
	tools.RegisterWorkspaceToolsWithJobs(toolReg, workDir, jobs)
	if tracker != nil {
		if wt, ok := toolReg.Get("write_file").(*tools.WriteFileTool); ok {
			wt.SetTracker(tracker)
		}
		if et, ok := toolReg.Get("edit_file").(*tools.EditFileTool); ok {
			et.SetTracker(tracker)
		}
	}
	toolReg.Register(tools.NewTodoWriteToolWithStore(todoStore, loggers...))
	toolReg.Register(tools.NewLoadSkillTool(catalog))
	toolReg.Register(tools.NewListSkillsTool(catalog))
	toolReg.Register(tools.NewLoadSkillResourceTool(catalog))
	toolReg.Register(tools.NewCompactTool())
	toolReg.Register(tools.NewWebFetchTool())
	toolReg.Register(tools.NewGetCurrentTimeToolWithProvider(ports))
	toolReg.Register(tools.NewWebSearchToolWithProvider(ports))
	toolReg.Register(tools.NewSendEmailTool(ports))
	return toolReg
}

// setupCron 初始化 cron 调度器，并注册 cron 工具。
func setupCron(dataDir string, toolReg *tools.ToolRegistry, loggers ...*slog.Logger) *cron.CronScheduler {
	cronScheduler := cron.NewCronScheduler(dataDir, loggers...)
	toolReg.Register(tools.NewCreateScheduleTaskTool(cronScheduler))
	toolReg.Register(tools.NewListScheduleTasksTool(cronScheduler))
	toolReg.Register(tools.NewDeleteScheduleTaskTool(cronScheduler))
	return cronScheduler
}

// setupHooks 创建主 Hook 系统并注册全部 hook：
// 内置安全 hook + 敏感词拦截 + 上下文注入 + 用户脚本 hook（不含插件 hooks，兼容测试用入口）。
// sw 非 nil 时注册敏感词拦截 hook（开关在 Service 内，即时生效）。
func setupHooks(cfg *config.Config, sw *sensitiveword.Service, ws workspace.Provider, loggers ...*slog.Logger) *hooks.HookSystem {
	return setupHooksWithPlugins(cfg, sw, ws, nil, loggers...)
}

// setupHooksWithPlugins 同 setupHooks，并把已启用插件的 hooks 追加到脚本 hook 提供者。
func setupHooksWithPlugins(cfg *config.Config, sw *sensitiveword.Service, ws workspace.Provider, pluginHooks func() []hooks.ScriptHookConfig, loggers ...*slog.Logger) *hooks.HookSystem {
	hookSys := buildHooks(cfg, sw, ws, pluginHooks, loggers...)
	hookSys.RegisterUserPromptSubmit(hooks.NewContextInjectHook(ws, logkit.Or(loggers...)))
	return hookSys
}

// newBaseHooks 创建 cron 子代理使用的基础 hook 链（不含主代理专属的上下文注入）：
// 内置安全 hook 固定在先，用户脚本 hook 追加在后且不可绕过内置检查。
func newBaseHooks(cfg *config.Config, sw *sensitiveword.Service, ws workspace.Provider, loggers ...*slog.Logger) *hooks.HookSystem {
	return buildHooks(cfg, sw, ws, nil, loggers...)
}

// newBaseHooksWithPlugins 同 newBaseHooks，并追加已启用插件的 hooks。
func newBaseHooksWithPlugins(cfg *config.Config, sw *sensitiveword.Service, ws workspace.Provider, pluginHooks func() []hooks.ScriptHookConfig, loggers ...*slog.Logger) *hooks.HookSystem {
	return buildHooks(cfg, sw, ws, pluginHooks, loggers...)
}

// buildHooks 装配主代理与 cron 子代理共用的 hook 链：
// 工具审批（同一实例兼作脚本 hook 的 validator）、调用日志、大输出观察、
// 敏感词拦截与脚本 hooks（用户 hooks + 插件 hooks 追加）。
func buildHooks(cfg *config.Config, sw *sensitiveword.Service, ws workspace.Provider, pluginHooks func() []hooks.ScriptHookConfig, loggers ...*slog.Logger) *hooks.HookSystem {
	log := logkit.Or(loggers...)
	hookSys := hooks.NewHookSystem(log)
	permissionHook := hooks.NewPermissionHook(hookSys.Approvals(), permissionPolicy{cfg: cfg}, log)
	hookSys.RegisterPreToolUse(permissionHook)
	hookSys.RegisterPreToolUse(hooks.NewLogHook(log))
	hookSys.RegisterPostToolUse(hooks.NewLargeOutputHook(log))
	if sw != nil {
		hookSys.RegisterUserPromptSubmit(hooks.NewSensitiveWordPromptHook(sw, log))
	}
	hooks.RegisterScriptHooks(hookSys, scriptHookProvider(cfg, pluginHooks), ws, permissionHook)
	return hookSys
}

// scriptHookProvider 返回实时读取用户配置与插件 hooks 的脚本 hook 提供者；
// 任一为 nil 时保持空列表。
func scriptHookProvider(cfg *config.Config, pluginHooks func() []hooks.ScriptHookConfig) hooks.ScriptHookProvider {
	return func() []hooks.ScriptHookConfig {
		var out []hooks.ScriptHookConfig
		if cfg != nil {
			out = append(out, cfg.ScriptHooksInfo()...)
		}
		if pluginHooks != nil {
			out = append(out, pluginHooks()...)
		}
		return out
	}
}

// sensitiveWordsPath 返回自定义敏感词库在数据根下的路径（装配与配置快照共用）。
func sensitiveWordsPath(dataDir string) string {
	return filepath.Join(dataDir, "sensitive-words.txt")
}

// setupSensitiveWord 初始化敏感词检测服务：内置词库 + 自定义词库热加载。
// 自定义词库损坏时回退内置词库（fail-closed），不会返回 nil。
func setupSensitiveWord(dataDir string, cfg *config.Config, loggers ...*slog.Logger) *sensitiveword.Service {
	svc := sensitiveword.New(sensitiveWordsPath(dataDir), loggers...)
	svc.SetEnabled(cfg.SensitiveWordEnabled())
	return svc
}

// userDataDir 返回用户级数据根目录 ~/.desktop-agent，并保证它不在工作区内。
func userDataDir(workDir string) string {
	home, err := os.UserHomeDir()
	return dataDirOutsideWorkspace(resolveUserDataDir(home, err), workDir)
}

// dataDirOutsideWorkspace 把落在工作区内的数据根移到工作区外。
// 文件工具对工作区内相对路径默认放行，若 ~/.desktop-agent 是工作区子目录，
// read_file(".desktop-agent/config.json") 可读取密钥、write_file 可改写配置。
// 移到工作区外后，访问这些路径会被 PermissionHook 判为越界并触发确认。
// 两侧先解析符号链接/junction 再比较，且双向检查（数据根落在工作区内，
// 或工作区落在数据根内都视为重叠）；工作区是 home 的子目录时数据根
// 本就在外面，原样返回，不搬迁用户数据。
func dataDirOutsideWorkspace(dataDir, workDir string) string {
	dataDir = workspace.CanonicalOrClean(dataDir)
	workDir = workspace.CanonicalOrClean(workDir)
	overlap := func(dir string) bool {
		if _, inside := workspace.WorkspaceRel(workDir, dir); inside {
			return true
		}
		_, contained := workspace.WorkspaceRel(dir, workDir)
		return contained
	}
	if !overlap(dataDir) {
		return dataDir
	}
	fallback := workspace.CanonicalOrClean(filepath.Join(os.TempDir(), "desktop-agent"))
	if overlap(fallback) {
		// workDir 是磁盘根或包含回退目录时没有可隔离的位置；保持回退目录
		// 并告警，让运维至少知道数据根已偏离 home。
		slog.Warn("startup: data dir cannot be isolated from workspace",
			"workDir", workDir, "dataDir", fallback)
	}
	return fallback
}

// resolveUserDataDir 解析数据根目录。主目录不可用时回退到系统临时目录，
// 绝不能回退到当前工作区：工作区是文件工具的读写范围，数据根落在里面
// 会让 API Key、会话与记忆被文件工具直接读到。
func resolveUserDataDir(home string, homeErr error) string {
	if homeErr == nil && home != "" {
		return filepath.Join(home, ".desktop-agent")
	}
	return filepath.Join(os.TempDir(), "desktop-agent")
}
