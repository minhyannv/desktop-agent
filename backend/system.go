package backend

// System 持有 desktop-agent 后端的全部已初始化组件。
// 由 Setup() 一次性组装，供原生 UI 前端（frontend 包）使用 —— UI 是唯一运行模式。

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
	workDir string
	dataDir string // 用户级数据根（日志导出等应用数据写入）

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
	// 调用 Shutdown，后到者在首个清理完成后立即返回
	shutdownOnce sync.Once
}

// Shutdown 是优雅退出的统一清理入口（窗口关闭 / SIGINT / SIGTERM 时调用）。
// 幂等：信号 goroutine 与主线程两条路径并发/重复调用时清理只跑一次。
// 顺序：关门（拒绝新回合）→ 取消运行中工作 → 并行收尾三路（停调度循环、
// 等主回合、等 cron 在飞任务，各自带兜底，最坏 ≈ 12s 由 gocron 的内部
// 停机超时决定）→ 关闭 MCP 子进程 → 关闭记忆库 → 释放日志句柄。
// 前端 poller goroutine 绑定进程生命周期，随进程退出自然终止，无需显式停止；
// 它在关闭记忆库后仍会轮询，读到的是空列表，不报错。
func (s *System) Shutdown() {
	s.shutdownOnce.Do(func() {
		slog.Info("shutdown started")
		// 先关门再取消/等待：否则新回合可能在 Wait 归零与 inflight.Add 之间复活
		s.engine.BeginShutdown()
		s.cancel()
		// 三路并行收尾，总耗时取最慢一路而非叠加：
		// - cron.Stop 停调度循环（阻止新的到点触发；gocron 内部有 12s 超时兜底）。
		//   已在执行的任务由上面的 ctx 取消终止，Stop 与 Wait 并行是安全的：
		//   迟到触发的任务拿到已取消的 ctx 立即返回（见 Runner 的 admission 门）。
		// - 主回合 / cron 在飞任务：Agent.Run / Runner.Execute 返回即完成落盘
		//   与事件收尾，硬杀会让正在写文件/发请求的工具中途截断。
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

		s.mcp.CloseAll()
		// 在飞回合已结束（或超时放弃等待），此时关闭记忆库；
		// 迟到的读写落到「记忆库不可用」的降级路径，不会访问已关闭的句柄。
		s.memory.Close()
		// 最后关日志：之后的 slog 输出丢弃（进程即将退出），提前关会丢收尾日志
		logger.Close()
	})
}

// Setup 初始化全部后端组件并返回组装好的 System。
// rootCtx 是进程生命周期根 ctx（main 经 signal.NotifyContext 提供）：
// 取消即通知运行中的回合/调度器退出。
func Setup(rootCtx context.Context) *System {
	workDir := workspace.Cwd()      // 当前工作区（文件工具根）
	dataDir := userDataDir(workDir) // 用户级数据根（~/.desktop-agent，且不在工作区内）
	// 配置必须挂在隔离后的 dataDir 下：数据根被移出工作区时，
	// 留在 home 里的 config.json 仍能被文件工具按相对路径读到 API Key。
	cfg := config.LoadConfigFrom(config.ConfigPath(dataDir))
	logPath := logger.Init(dataDir)
	// 清扫崩溃/退出残留的临时写入文件（数据文件权限由 fileutil 在创建时固定）
	fileutil.CleanTempFiles(dataDir)
	// 根 ctx 再包一层可取消 ctx：Shutdown 时由 System 主动取消，
	// 传播到 TurnEngine 回合 / cron runner 派生 ctx，中止运行中工作
	ctx, cancel := context.WithCancel(rootCtx)
	slog.Info("startup", "version", Version, "workDir", workDir, "dataDir", dataDir, "logFile", logPath)

	catalog := setupSkills(dataDir, cfg)
	memSys := setupMemory(dataDir)
	todoStore := plan.NewStore() // todo_write 的外部可读存储（计划面板轮询）
	toolReg := setupTools(workDir, todoStore, catalog, cfg)
	cronScheduler := setupCron(dataDir, toolReg)
	mcpManager := setupMCP(cfg, rootCtx)
	swSvc := setupSensitiveWord(dataDir, cfg)
	hookSys := setupHooks(cfg, swSvc)
	// 主会话与 cron 会话分库：cron 触发不应改写主会话索引，
	// 否则重启时「最近会话」会变成定时任务，历史列表也会被 cron 会话塞满。
	sessions := session.NewStore(filepath.Join(dataDir, ".sessions"))
	cronSessions := session.NewStore(filepath.Join(dataDir, ".cron-sessions"))

	// 创建 Agent（sysCtx 在 NewAgent 中初始化；依赖经 Params 显式注入）
	mainAgent := agent.NewAgent(agent.Params{
		Cfg:      cfg,
		Tools:    toolReg,
		Hooks:    hookSys,
		Catalog:  catalog,
		Memory:   memSys,
		WorkDir:  workDir,
		DataDir:  dataDir,
		MCP:      mcpManager,
		Todos:    todoStore,
		Sessions: sessions,
	})

	// ask_user 只挂主 Agent：cron / 子代理没有 UI 通道，问了也只会降级。
	// 工具包不反向依赖 hooks，这里把通道适配成纯函数端口后注入。
	askUser := func(ctx context.Context, question string, options []string) (string, bool, bool) {
		ans, ok := hookSys.AskUser(ctx, hooks.UserQuestion{
			Question: question,
			Options:  append([]string(nil), options...),
		})
		return ans.Choice, ans.Cancelled, ok
	}
	registerMainOnlyTools(toolReg, mainAgent, memSys, askUser)

	// 会话级审批记忆归属当前会话：启动时对齐主代理恢复的会话，此后由门面的
	// 会话新建/切换/删除入口同步（见 facade.go）
	hookSys.SetSession(mainAgent.SessionID())

	// cron 执行域：执行器端口由 agent 适配器实现（per-job 专属会话执行），
	// 事件/邮件端口经 Options 注入；调度器与执行器在组装根会合，两个领域包
	// 互不依赖。任务存在性经函数端口注入，Runner 不反向依赖调度器类型。
	cronRunner := cron.NewRunner(
		newAgentCronExecutor(agent.Params{
			Cfg:      cfg,
			Tools:    toolReg,
			Catalog:  catalog,
			Memory:   memSys,
			WorkDir:  workDir,
			DataDir:  dataDir,
			MCP:      mcpManager,
			Sessions: cronSessions,
		}, swSvc),
		ctx, filepath.Join(dataDir, "cron-runs"),
		cron.WithEventSink(cronEventSink{reporter: mainAgent}),
		cron.WithNotifier(smtpNotifier{cfg: cfg}),
		cron.WithJobAlive(func(id string) bool {
			_, ok := cronScheduler.GetJob(id)
			return ok
		}),
	)
	cronScheduler.SetOnFire(cronRunner.Fire)
	// 任务删除通知执行器：取消正在运行的执行（RemoveJob，运行态一并摘除）。
	// 尚未开始的迟到触发由 fire 拿锁后复查任务存在性自行丢弃；
	// 两层合起来保证已删任务不再执行、不发结果邮件。
	cronScheduler.SetOnCancel(cronRunner.RemoveJob)

	cronScheduler.Start()

	startMCPReconnect(mcpManager)

	sys := &System{
		cfg:     cfg,
		ctx:     ctx,
		cancel:  cancel,
		workDir: workDir,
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

// registerMainOnlyTools 注册「只有主 Agent 能用」的工具。
//
// 顺序契约（改动前先读）：spawn_subagent 必须在 mainAgent 创建之后、cron Agent 从共享表
// 克隆之前注册，否则 cron 拿不到它；memory_write / memory_read 只挂主 Agent 的克隆表，
// 绝不进共享 toolReg —— 记忆写入收口在 memory_write 单一显式通道，
// cron 与子代理都不该写记忆；memory_read 只服务于主 Agent 的按需补读。
// ask_user 同理只挂主 Agent：只有它有 UI 通道。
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

// setupMemory 初始化记忆系统（用户级：跨项目共享）。
// 存储为 dataDir/.memory/memory.db（纯 Go SQLite + 自建倒排索引，BM25 检索）。
func setupMemory(dataDir string) *memory.MemorySystem {
	return memory.NewMemorySystem(filepath.Join(dataDir, ".memory"))
}

// setupTools 初始化内置工具注册表（bash/文件类/glob/todo/load_skill/compact/web）。
func setupTools(workDir string, todoStore *plan.Store, catalog *skill.SkillCatalog, cfg *config.Config) *tools.ToolRegistry {
	toolReg := tools.NewToolRegistry()
	tools.RegisterWorkspaceTools(toolReg, workDir)
	toolReg.Register(tools.NewTodoWriteToolWithStore(todoStore))
	toolReg.Register(tools.NewLoadSkillTool(catalog))
	toolReg.Register(tools.NewListSkillsTool(catalog))
	toolReg.Register(tools.NewLoadSkillResourceTool(catalog))
	toolReg.Register(tools.NewCompactTool())
	toolReg.Register(tools.NewWebFetchTool())
	webSearch := cfg.WebSearchInfo()
	toolReg.Register(tools.NewWebSearchTool(tools.WebSearchOptions{
		Provider:     webSearch.Provider,
		BraveAPIKey:  webSearch.BraveAPIKey,
		TavilyAPIKey: webSearch.TavilyAPIKey,
		MaxResults:   webSearch.MaxResults,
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

// setupMCP 初始化 MCP 管理器（服务器配置来自配置中心，可持久化）。
// rootCtx 是进程生命周期根 ctx：在飞连接的握手与 stdio 子进程挂在它上面，
// Shutdown 取消即中止并回收，CloseAll 等其收尾。
func setupMCP(cfg *config.Config, rootCtx context.Context) *mcp.MCPManager {
	return mcp.NewMCPManager(cfg, rootCtx)
}

// setupHooks 创建 Hook 系统并注册全部 hook
// （类型化事件 + UI 权限询问通道）。
// sw 非 nil 时注册敏感词拦截 hook（开关在 Service 内，即时生效）。
func setupHooks(cfg *config.Config, sw *sensitiveword.Service) *hooks.HookSystem {
	hookSys := newBaseHooks(cfg, sw)
	hookSys.RegisterUserPromptSubmit(hooks.NewContextInjectHook())
	return hookSys
}

// newBaseHooks 创建主对话与 cron 共用的基础 hook 链：
// 工具审批（按配置中心的审批策略）、调用日志、大输出观察、敏感词拦截。
func newBaseHooks(cfg *config.Config, sw *sensitiveword.Service) *hooks.HookSystem {
	hookSys := hooks.NewHookSystem()
	hookSys.RegisterPreToolUse(hooks.NewPermissionHook(hookSys, permissionPolicy{cfg: cfg}))
	hookSys.RegisterPreToolUse(hooks.NewLogHook())
	hookSys.RegisterPostToolUse(hooks.NewLargeOutputHook())
	if sw != nil {
		hookSys.RegisterUserPromptSubmit(hooks.NewSensitiveWordPromptHook(sw))
	}
	return hookSys
}

// setupSensitiveWord 初始化敏感词检测服务：内置词库 + 自定义词库热加载。
// 初始化失败返回 nil：hook 注册处跳过，敏感词功能整体禁用但不影响启动。
func setupSensitiveWord(dataDir string, cfg *config.Config) *sensitiveword.Service {
	svc, err := sensitiveword.New(filepath.Join(dataDir, "sensitive-words.txt"))
	if err != nil {
		slog.Warn("sensitiveword: init failed, detection disabled", "err", err)
		return nil
	}
	svc.SetEnabled(cfg.SensitiveWordEnabled())
	return svc
}

// userDataDir 返回用户级数据根目录 ~/.desktop-agent，并保证它不在工作区内。
func userDataDir(workDir string) string {
	home, err := os.UserHomeDir()
	return dataDirOutsideWorkspace(resolveUserDataDir(home, err), workDir)
}

// dataDirOutsideWorkspace 把落在工作区内的数据根移到工作区外。
// why: 文件工具对工作区内的相对路径默认放行，若 ~/.desktop-agent 恰好是
// 工作区子目录（例如在 home 目录启动 exe），read_file(".desktop-agent/config.json")
// 就能读出密钥、write_file 能改写配置。移到工作区外后，访问这些路径会被
// PermissionHook 判为越界并触发确认。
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
