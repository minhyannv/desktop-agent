package backend

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/config"
	"desktop-agent/backend/cron"
	"desktop-agent/backend/fileutil"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/logger"
	"desktop-agent/backend/mailer"
	"desktop-agent/backend/mcp"
	"desktop-agent/backend/memory"
	"desktop-agent/backend/plan"
	"desktop-agent/backend/safego"
	"desktop-agent/backend/sensitiveword"
	"desktop-agent/backend/session"
	"desktop-agent/backend/skill"
	"desktop-agent/backend/tools"
	"desktop-agent/backend/workspace"
)

// System 是后端的组装结果。
type System struct {
	cfg     *config.Config
	ctx     context.Context
	cancel  context.CancelFunc // ctx 的取消函数（Shutdown 时中止运行中的回合）
	ws      *workspace.Root    // 当前工作区（可切换；持久化当前目录与最近目录）
	dataDir string             // 用户级数据根（日志导出等应用数据写入）

	tools  *tools.ToolRegistry
	agent  *agent.Agent
	hooks  *hooks.HookSystem
	cron   *cron.CronScheduler
	mcp    *mcp.MCPManager
	todos  *plan.Store
	skills *skill.SkillCatalog
	memory *memory.MemorySystem
	engine *TurnEngine
	cronR  *cron.Runner           // cron 执行器（面板运行史/手动触发经此访问）
	sw     *sensitiveword.Service // 敏感词检测服务（nil = 初始化失败，检测禁用）

	// shutdownOnce 保证清理只执行一次：信号路径与窗口关闭路径可并发/重复
	// 调用 Shutdown，后到者在首个清理完成后立即返回。
	shutdownOnce sync.Once
}

// Shutdown 是优雅退出的统一清理入口（窗口关闭 / SIGINT / SIGTERM 时调用）。
// 幂等：信号 goroutine 与主线程并发或重复调用时清理只跑一次。
// 依次关门（拒绝新回合）、取消运行中工作、三路并行收尾（停调度循环、等主回合、
// 等 cron 在飞任务，各带超时兜底）、关闭 MCP 子进程与记忆库、释放日志句柄。
// 前端 poller goroutine 随进程退出自然终止，关闭记忆库后读到空列表不报错。
func (s *System) Shutdown() {
	s.shutdownOnce.Do(func() {
		slog.Info("shutdown started")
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
		s.mcp.CloseAll()
		// 在飞回合已结束（或超时放弃等待），此时关闭记忆库；
		// 迟到的读写落到「记忆库不可用」的降级路径，不会访问已关闭的句柄。
		s.memory.Close()
		// 最后关日志：之后的 slog 输出丢弃（进程即将退出），提前关会丢收尾日志。
		logger.Close()
	})
}

// Setup 初始化全部后端组件并返回组装好的 System。
// rootCtx 是进程生命周期根 ctx（main 经 signal.NotifyContext 提供）：
// 取消即通知运行中的回合/调度器退出。
func Setup(rootCtx context.Context) *System {
	startupDir := workspace.Cwd()      // 启动时工作目录（持久化无效时的回退）
	dataDir := userDataDir(startupDir) // 用户级数据根（~/.desktop-agent，且不在工作区内）
	ws := workspace.LoadRoot(startupDir, workspace.Options{
		StatePath: filepath.Join(dataDir, "workspace.json"),
		DataDir:   dataDir,
	})
	workDir := ws.Current()
	// 配置必须挂在隔离后的 dataDir 下：数据根被移出工作区时，
	// 留在 home 里的 config.json 仍能被文件工具按相对路径读到 API Key。
	cfg := config.LoadConfigFrom(config.ConfigPath(dataDir))
	logPath := logger.Init(dataDir)
	// 清扫崩溃/退出残留的临时写入文件（数据文件权限由 fileutil 在创建时固定）。
	fileutil.CleanTempFiles(dataDir)
	// 根 ctx 再包一层可取消 ctx：Shutdown 时由 System 主动取消，
	// 传播到 TurnEngine 回合 / cron runner 派生 ctx，中止运行中工作。
	ctx, cancel := context.WithCancel(rootCtx)
	slog.Info("startup", "version", Version, "workDir", workDir, "dataDir", dataDir, "logFile", logPath)

	catalog := setupSkills(dataDir, cfg)
	memSys := memory.NewMemorySystem(filepath.Join(dataDir, ".memory"))
	todoStore := plan.NewStore() // todo_write 的外部可读存储（计划面板轮询）
	toolReg := setupTools(ws, todoStore, catalog, cfg)
	cronScheduler := setupCron(dataDir, toolReg)
	mcpManager := mcp.NewMCPManager(cfg, rootCtx)
	swSvc := setupSensitiveWord(dataDir, cfg)
	hookSys := setupHooks(cfg, swSvc, ws)
	// 主会话与 cron 会话分库：cron 触发不应改写主会话索引，
	// 否则重启时「最近会话」会变成定时任务，历史列表也会被 cron 会话塞满。
	sessions := session.NewStore(filepath.Join(dataDir, ".sessions"))
	cronSessions := session.NewStore(filepath.Join(dataDir, ".cron-sessions"))

	// 创建 Agent（sysCtx 在 NewAgent 中初始化；依赖经 Params 显式注入）。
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
	})

	// ask_user 只挂主 Agent：cron / 子代理没有 UI 通道，问了也只会降级。
	registerMainOnlyTools(toolReg, mainAgent, memSys, askUserAdapter(hookSys))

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
		}, swSvc),
		ctx, filepath.Join(dataDir, "cron-runs"),
		cron.WithEventSink(cronEventSink{reporter: mainAgent}),
		cron.WithJobAlive(func(id string) bool {
			_, ok := cronScheduler.GetJob(id)
			return ok
		}),
	)
	cronScheduler.SetOnFire(cronRunner.Fire)
	// 任务删除通知执行器：取消正在运行的执行（RemoveJob，运行态一并摘除）。
	// 尚未开始的迟到触发由 fire 拿锁后复查任务存在性自行丢弃；
	// 两层合起来保证已删任务不再执行、不产生幽灵结果事件。
	cronScheduler.SetOnCancel(cronRunner.RemoveJob)

	cronScheduler.Start()

	startMCPReconnect(mcpManager)

	sys := &System{
		cfg:     cfg,
		ctx:     ctx,
		cancel:  cancel,
		ws:      ws,
		dataDir: dataDir,
		tools:   toolReg,
		agent:   mainAgent,
		hooks:   hookSys,
		cron:    cronScheduler,
		mcp:     mcpManager,
		todos:   todoStore,
		skills:  catalog,
		memory:  memSys,
		cronR:   cronRunner,
		sw:      swSvc,
	}
	sys.engine = NewTurnEngine(sys)
	return sys
}

// registerMainOnlyTools 注册只有主 Agent 可用的工具。
// spawn_subagent 须在 mainAgent 创建之后、cron Agent 从共享表克隆之前注册，
// 否则 cron 拿不到它。memory_write / memory_read 只挂主 Agent，不进共享 toolReg：
// 记忆写入收口在 memory_write 单一显式通道，cron 与子代理都不写记忆；
// memory_read 只服务主 Agent 的按需补读。ask_user 同理只挂主 Agent，只有它有 UI 通道。
func registerMainOnlyTools(toolReg *tools.ToolRegistry, mainAgent *agent.Agent, memSys *memory.MemorySystem, askUser tools.AskUserFunc) {
	subagentTool := tools.NewSpawnSubagentTool(mainAgent)
	toolReg.Register(subagentTool)
	mainAgent.RegisterTool(subagentTool)
	mainAgent.RegisterTool(tools.NewMemoryWriteTool(memSys))
	mainAgent.RegisterTool(tools.NewMemoryReadTool(memSys))
	mainAgent.RegisterTool(tools.NewAskUserTool(askUser))
}

// startMCPReconnect 按持久化的启用状态恢复 MCP 连接：stdio 子进程随进程退出
// 关闭，重启后逐个串行重连；失败只记 warn，不阻断启动。
func startMCPReconnect(m *mcp.MCPManager) {
	safego.Go("mcp.reconnect", func() {
		for _, st := range m.ServerStatuses() {
			if st.Enabled && !st.Connected {
				if msg := m.Connect(st.Name); msg != "" {
					slog.Warn("mcp: auto-reconnect failed", "server", st.Name, "msg", msg)
				}
			}
		}
	})
}

// setupSkills 初始化技能目录与注册表
// （用户级：与配置同在 ~/.desktop-agent，跨项目共享；禁用判定接入配置中心）。
func setupSkills(dataDir string, cfg *config.Config) *skill.SkillCatalog {
	skillsDir := filepath.Join(dataDir, "skills")
	catalog := skill.NewSkillCatalog(skillsDir)
	catalog.SetEnabledFn(cfg.IsSkillEnabled)
	return catalog
}

// setupTools 初始化内置工具注册表（工作区/文件类/todo/技能/compact/time/web/邮件）。
func setupTools(workDir workspace.Provider, todoStore *plan.Store, catalog *skill.SkillCatalog, cfg *config.Config) *tools.ToolRegistry {
	toolReg := tools.NewToolRegistry()
	tools.RegisterWorkspaceTools(toolReg, workDir)
	toolReg.Register(tools.NewTodoWriteToolWithStore(todoStore))
	toolReg.Register(tools.NewLoadSkillTool(catalog))
	toolReg.Register(tools.NewListSkillsTool(catalog))
	toolReg.Register(tools.NewLoadSkillResourceTool(catalog))
	toolReg.Register(tools.NewCompactTool())
	toolReg.Register(tools.NewWebFetchTool())
	// 每次取最新配置快照：保存时区设置后下一次查询立即生效，无需重启。
	toolReg.Register(tools.NewGetCurrentTimeToolWithProvider(cfg.TimezoneInfo))
	// 每次取最新配置快照：保存联网搜索设置后无需重启，下一次搜索立即生效。
	toolReg.Register(tools.NewWebSearchToolWithProvider(func() tools.WebSearchOptions {
		webSearch := cfg.WebSearchInfo()
		return tools.WebSearchOptions{
			Provider:     webSearch.Provider,
			BraveAPIKey:  webSearch.BraveAPIKey,
			TavilyAPIKey: webSearch.TavilyAPIKey,
			MaxResults:   webSearch.MaxResults,
		}
	}))
	// 邮件发送工具每次执行读取最新 SMTP 配置：保存设置后下一次调用立即生效。
	toolReg.Register(tools.NewSendEmailTool(func(to, subject, body string) error {
		return mailer.New(cfg.SMTPInfo()).Send(to, subject, body)
	}))
	return toolReg
}

// setupCron 初始化 cron 调度器，并注册 cron 工具。
func setupCron(dataDir string, toolReg *tools.ToolRegistry) *cron.CronScheduler {
	cronScheduler := cron.NewCronScheduler(dataDir)
	toolReg.Register(tools.NewCreateScheduleTaskTool(cronScheduler))
	toolReg.Register(tools.NewListScheduleTasksTool(cronScheduler))
	toolReg.Register(tools.NewDeleteScheduleTaskTool(cronScheduler))
	return cronScheduler
}

// setupHooks 创建 Hook 系统并注册全部 hook
// （类型化事件 + UI 权限询问通道 + 用户脚本 hook）。
// sw 非 nil 时注册敏感词拦截 hook（开关在 Service 内，即时生效）。
func setupHooks(cfg *config.Config, sw *sensitiveword.Service, ws workspace.Provider) *hooks.HookSystem {
	hookSys := hooks.NewHookSystem()
	registerBaseHooks(hookSys, cfg, sw)
	hookSys.RegisterUserPromptSubmit(hooks.NewContextInjectHook(ws))
	hooks.RegisterScriptHooks(hookSys, scriptHookProvider(cfg), ws,
		hooks.NewPermissionHook(hookSys, permissionPolicy{cfg: cfg}))
	return hookSys
}

// newBaseHooks 创建 cron 子代理使用的基础 hook 链：
// 内置安全 hook 固定在先，用户脚本 hook 追加在后且不可绕过内置检查。
func newBaseHooks(cfg *config.Config, sw *sensitiveword.Service, ws ...workspace.Provider) *hooks.HookSystem {
	var provider workspace.Provider
	if len(ws) > 0 {
		provider = ws[0]
	}
	hookSys := hooks.NewHookSystem()
	registerBaseHooks(hookSys, cfg, sw)
	hooks.RegisterScriptHooks(hookSys, scriptHookProvider(cfg), provider,
		hooks.NewPermissionHook(hookSys, permissionPolicy{cfg: cfg}))
	return hookSys
}

// registerBaseHooks 注册内置安全/观察 hook：工具审批、调用日志、大输出观察、敏感词拦截。
func registerBaseHooks(hookSys *hooks.HookSystem, cfg *config.Config, sw *sensitiveword.Service) {
	hookSys.RegisterPreToolUse(hooks.NewPermissionHook(hookSys, permissionPolicy{cfg: cfg}))
	hookSys.RegisterPreToolUse(hooks.NewLogHook())
	hookSys.RegisterPostToolUse(hooks.NewLargeOutputHook())
	if sw != nil {
		hookSys.RegisterUserPromptSubmit(hooks.NewSensitiveWordPromptHook(sw))
	}
}

// scriptHookProvider 返回实时读取配置的脚本 hook 提供者；cfg 为 nil 时保持空列表。
func scriptHookProvider(cfg *config.Config) hooks.ScriptHookProvider {
	return func() []hooks.ScriptHookConfig {
		if cfg == nil {
			return nil
		}
		return cfg.ScriptHooksInfo()
	}
}

// setupSensitiveWord 初始化敏感词检测服务：内置词库 + 自定义词库热加载。
// 初始化失败返回 nil：hook 注册处跳过，敏感词功能整体禁用但不影响启动。
func setupSensitiveWord(dataDir string, cfg *config.Config) *sensitiveword.Service {
	svc := sensitiveword.New(filepath.Join(dataDir, "sensitive-words.txt"))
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
// 工作区是 home 的子目录时数据根本就在外面，原样返回，不搬迁用户数据。
func dataDirOutsideWorkspace(dataDir, workDir string) string {
	if _, inside := workspace.WorkspaceRel(workDir, dataDir); !inside {
		return dataDir
	}
	fallback := filepath.Join(os.TempDir(), "desktop-agent")
	if _, stillInside := workspace.WorkspaceRel(workDir, fallback); stillInside {
		// workDir 是磁盘根时整盘都是白名单，没有可隔离的位置；保持回退目录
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
