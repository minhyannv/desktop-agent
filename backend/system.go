package backend

import (
	"context"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/artifact"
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
	"desktop-agent/backend/soul"
	"desktop-agent/backend/tools"
	"desktop-agent/backend/usercommand"
	"desktop-agent/backend/workspace"
	"desktop-agent/resources"
)

// System 是后端的组装结果。
type System struct {
	log          *slog.Logger // 未注入时回退进程默认日志器
	cfg          *config.Config
	ctx          context.Context
	cancel       context.CancelFunc  // ctx 的取消函数（Shutdown 时中止运行中的回合）
	registry     *workspace.Registry // 多个注册工作区
	worktreeRoot string              // 任务级 worktree 存放根目录
	dataDir      string              // 用户级数据根（日志导出等应用数据写入）

	tools         *tools.ToolRegistry
	cron          *cron.CronScheduler
	mcp           *mcp.MCPManager
	plugins       *plugin.Manager
	skills        *skill.SkillCatalog
	memory        *memory.MemorySystem
	artifacts     *artifact.Service // 版本化产物存储（按会话隔离，随会话删除清理）
	soul          *soul.Store       // 用户级人格设定（SOUL.md）
	sessions      *session.Store
	cronSessions  *session.Store
	userSubagents *userSubagentCatalog
	cronR         *cron.Runner               // cron 执行器（面板运行史/手动触发经此访问）
	sw            *sensitiveword.Service     // 敏感词检测服务（始终非 nil；开关在 Service 内）
	secrets       keychain.Store             // 模型 API Key 钥匙串
	modelHealth   *config.ModelHealthTracker // 模型运行时冷却健康状态（主代理、cron 与门面共享）

	runtimesMu   sync.Mutex
	runtimes     map[string]*sessionRuntime
	runtimeInits map[string]*runtimeInit
	deleting     map[string]bool

	approvalsMu sync.Mutex
	approvals   map[string]*hooks.ApprovalStore

	askerMu         sync.RWMutex
	permissionAsker PermissionAsker
	userAsker       UserAsker

	eventMu   sync.RWMutex
	eventSink func(AgentEvent)

	pendingMu        sync.Mutex
	pendingAttention map[string]int
	template         *agent.Agent

	// stateVersion 是后端可观察状态的单调递增版本号：写操作门面返回前与每条
	// 发往 UI 的事件发射时自增。前端以它比较快照新旧与乐观态基准，不再猜本地请求序号。
	stateVersion atomic.Uint64
	commands     *usercommand.Catalog // 用户自定义斜杠命令
	updates      appUpdateState       // 最近一次检查到的 MyGo 更新（等待安装）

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
// 连接结束且仍是最新操作时发出状态变化事件，前端据此按需刷新 MCP 状态。
func (s *System) connectMCPAsync(task, serverID string, seq uint64, logMsg string) {
	safego.Go(task, func() {
		if !s.mcpOpCurrent(serverID, seq) {
			return
		}
		msg := s.mcp.Connect(serverID)
		if msg != "" && s.mcpOpCurrent(serverID, seq) {
			s.logger().Warn(logMsg, "server", serverID, "msg", msg)
		}
		if s.mcpOpCurrent(serverID, seq) {
			s.emitEvent(agent.AgentEvent{Kind: agent.EventMCPChanged, Tool: serverID})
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
		s.forEachRuntime(func(rt *sessionRuntime) { rt.engine.BeginShutdown() })
		s.cancel()
		// 三路并行收尾，总耗时取最慢一路：cron.Stop 停调度循环并阻止新触发，
		// 已在执行的任务由上层 ctx 取消，迟到触发拿到已取消的 ctx 立即返回。
		// 各会话运行时的回合并行等待，硬杀会截断正在写文件或发请求的工具。
		var wg sync.WaitGroup
		wg.Add(3)
		safego.Go("shutdown.cron", func() {
			defer wg.Done()
			s.cron.Stop()
		})
		safego.Go("shutdown.turn", func() {
			defer wg.Done()
			var turnWG sync.WaitGroup
			s.forEachRuntime(func(rt *sessionRuntime) {
				turnWG.Add(1)
				safego.Go("shutdown.session", func() {
					defer turnWG.Done()
					rt.engine.Wait(10 * time.Second)
				})
			})
			turnWG.Wait()
		})
		safego.Go("shutdown.cronRun", func() {
			defer wg.Done()
			if s.cronR != nil {
				s.cronR.Wait(10 * time.Second)
			}
		})
		wg.Wait()

		// 在飞回合已结束、日志尚未关闭时触发 SessionEnd，脚本可记录/清理会话。
		s.forEachRuntime(func(rt *sessionRuntime) {
			if rt.agent != nil {
				rt.agent.EndSession("prompt_input_exit")
			}
		})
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
// bumpStateVersion 推进一次状态版本并返回新版本（写操作完成或事件发出时调用）。
func (s *System) bumpStateVersion() uint64 {
	if s == nil {
		return 0
	}
	return s.stateVersion.Add(1)
}

// StateVersion 返回当前后端状态版本（纯内存原子读、无 IO，供前端快照采集前后做一致性核对）。
func (s *System) StateVersion() uint64 {
	if s == nil {
		return 0
	}
	return s.stateVersion.Load()
}

func Setup(rootCtx context.Context) *System {
	startupDir := workspace.Cwd() // 启动时工作目录：无工作区记录时作为首个默认工作区
	// 用户级数据根固定为 ~/.desktop-agent（home 不可用时才回退系统临时目录），
	// 不随启动 cwd 漂移：否则从 home 启动会切到全新临时配置，旧配置和明文回退密钥还会留在工作区内。
	dataDir := userDataDir()
	// 日志最先初始化：后续装配的组件都以它为注入日志器，启动期告警也能落盘。
	logPath := logkit.Init(dataDir)
	log := slog.Default()
	registry := workspace.LoadRegistry(startupDir, filepath.Join(dataDir, "workspaces.json"), dataDir, log)
	wtRoot := defaultWorktreeRoot(dataDir)
	// 配置必须挂在隔离后的 dataDir 下：数据根被移出工作区时，
	// 留在 home 里的 config.json 仍能被文件工具按相对路径读到 API Key。
	cfg := config.LoadConfigFrom(config.ConfigPath(dataDir), log)
	secrets := keychain.New("desktop-agent", filepath.Join(dataDir, "secrets.json"), log)
	cfg.SetSecretStore(secrets)
	// 清扫崩溃/退出残留的临时写入文件（数据文件权限由 fileutil 在创建时固定）。
	fileutil.CleanTempFiles(dataDir)
	// 根 ctx 再包一层可取消 ctx：Shutdown 时由 System 主动取消，
	// 传播到各会话回合 / cron runner 派生 ctx，中止运行中工作。
	ctx, cancel := context.WithCancel(rootCtx)
	log.Info("startup", "version", Version, "workspaces", len(registry.List()), "dataDir", dataDir, "logFile", logPath)

	catalog := setupSkills(dataDir, cfg, log)
	// 插件管理器先于依赖它的子系统装配：启动时加载已安装技能插件并挂载其技能。
	pluginMgr := plugin.NewManager(dataDir, log)
	userSubagents := &userSubagentCatalog{cfg: cfg}
	if err := catalog.SetExternalSkills(pluginMgr.ExternalSkills()); err != nil {
		log.Warn("plugin: sync skills on startup failed", "error", err)
	}
	memSys := memory.NewMemorySystem(filepath.Join(dataDir, ".memory"), log)
	memSys.SetEnabled(cfg.MemoryEnabled())
	soulStore := soul.NewStore(dataDir, log)
	// 产物文件只存放在配置目录（config.json 所在的 dataDir）下的 artifacts/。
	artifactStore := artifact.NewService(filepath.Join(dataDir, "artifacts"), log)
	todoStore := plan.NewStore() // 共享基础表中的 todo_write 占位（每个运行时 Agent 会覆盖为自己的存储）
	userCommands := usercommand.NewCatalog(filepath.Join(dataDir, "commands"), log)
	toolReg := setupTools(todoStore, catalog, configToolPorts{cfg: cfg}, log)
	cronScheduler := setupCron(dataDir, toolReg, log)
	mcpManager := mcp.NewMCPManager(cfg, rootCtx, log)
	mcpManager.SetSecretStore(secrets) // OAuth 令牌与模型 API Key 共用本机密钥存储
	swSvc := setupSensitiveWord(dataDir, cfg, log)
	// 主会话与 cron 会话分库：cron 触发不应改写主会话索引，
	// 否则重启时「最近会话」会变成定时任务，历史列表也会被 cron 会话塞满。
	sessions := session.NewStore(filepath.Join(dataDir, ".sessions"), log)
	cronSessions := session.NewStore(filepath.Join(dataDir, ".cron-sessions"), log)

	modelHealth := config.NewModelHealthTracker()
	sys := &System{
		log:           log,
		cfg:           cfg,
		ctx:           ctx,
		cancel:        cancel,
		registry:      registry,
		worktreeRoot:  wtRoot,
		dataDir:       dataDir,
		tools:         toolReg,
		cron:          cronScheduler,
		mcp:           mcpManager,
		plugins:       pluginMgr,
		skills:        catalog,
		memory:        memSys,
		artifacts:     artifactStore,
		soul:          soulStore,
		sessions:      sessions,
		cronSessions:  cronSessions,
		userSubagents: userSubagents,
		sw:            swSvc,
		secrets:       secrets,
		modelHealth:   modelHealth,
		commands:      userCommands,
		runtimes:      make(map[string]*sessionRuntime),
		runtimeInits:  make(map[string]*runtimeInit),
		deleting:      make(map[string]bool),
		approvals:     make(map[string]*hooks.ApprovalStore),
	}

	// 模板 Agent 不启动任何会话，仅用于提供全部主会话工具定义快照（设置页工具/子代理权限列表）。
	templateHooks := buildHooks(cfg, swSvc, workspace.Static(""), log)
	templateAgent := agent.NewAgent(agent.Params{
		Cfg:       cfg,
		Tools:     toolReg,
		Hooks:     templateHooks,
		Catalog:   catalog,
		Memory:    memSys,
		Soul:      soulStore,
		Workspace: workspace.Static(""),
		DataDir:   dataDir,
		Artifacts: artifactStore,
		MCP:       mcpManager,
		Todos:     todoStore,
		Sessions:  sessions,
		Subagents: userSubagents,
		Health:    modelHealth,
		Log:       log,
	})
	attachMainOnlyTools(templateAgent, memSys, func(context.Context, string, []string) (string, bool, bool) {
		return "", false, false
	})
	sys.template = templateAgent

	// cron 执行域：执行器由 System 适配，每次触发按任务绑定的工作区构造独立 Agent；
	// 事件经 System 统一事件出口播报（SessionID 为空，前端作为全局 cron 事件处理）。
	cronRunner := cron.NewRunner(
		newAgentCronExecutor(sys),
		ctx, filepath.Join(dataDir, "cron-runs"),
		cron.WithLogger(log),
		cron.WithEventSink(cronEventSink{emit: sys.emitEvent}),
		cron.WithJobAlive(func(id string) bool {
			_, ok := cronScheduler.GetJob(id)
			return ok
		}),
	)
	sys.cronR = cronRunner
	// 任务删除通知执行器：取消正在运行的执行（RemoveJob，运行态一并摘除）。
	// 尚未开始的迟到触发由 fire 拿锁后复查任务存在性自行丢弃；
	// 两层合起来保证已删任务不再执行、不产生幽灵结果事件。
	cronScheduler.Start(cronRunner.Fire, cronRunner.RemoveJob)

	startMCPReconnect(mcpManager, log, func(serverID string) {
		sys.emitEvent(agent.AgentEvent{Kind: agent.EventMCPChanged, Tool: serverID})
	})
	return sys
}

// defaultWorktreeRoot 返回任务级 worktree 的存放根目录：优先系统用户缓存目录，
// 且保证不与数据目录重叠（重叠时回退临时目录）。
func defaultWorktreeRoot(dataDir string) string {
	cache, err := os.UserCacheDir()
	if err != nil || cache == "" {
		cache = os.TempDir()
	}
	root := filepath.Join(cache, "desktop-agent", "worktrees")
	dataCanon := workspace.CanonicalOrClean(dataDir)
	rootCanon := workspace.CanonicalOrClean(root)
	if _, inside := workspace.WorkspaceRel(dataCanon, rootCanon); inside {
		root = filepath.Join(os.TempDir(), "desktop-agent-worktrees")
	} else if _, contains := workspace.WorkspaceRel(rootCanon, dataCanon); contains {
		root = filepath.Join(os.TempDir(), "desktop-agent-worktrees")
	}
	return root
}

// startMCPReconnect 按持久化的启用状态恢复 MCP 连接：stdio 子进程随进程退出
// 关闭，重启后逐个串行重连；失败只记 warn，不阻断启动；每个服务器重连完成后回调通知 UI。
func startMCPReconnect(m *mcp.MCPManager, log *slog.Logger, onChanged func(string)) {
	safego.Go("mcp.reconnect", func() {
		for _, st := range m.ServerStatuses() {
			if st.Enabled && !st.Connected {
				if msg := m.Connect(st.Name); msg != "" {
					log.Warn("mcp: auto-reconnect failed", "server", st.Name, "msg", msg)
				}
				if onChanged != nil {
					onChanged(st.Name)
				}
			}
		}
	})
}

// setupSkills 初始化技能目录与注册表
// （用户级：与配置同在 ~/.desktop-agent，跨项目共享；禁用判定接入配置中心）。
// 嵌入的内置技能落盘到数据目录的 builtin-skills/ 后以只读来源挂载；
// 落盘或加载失败只记 warn，不影响用户技能与启动。
func setupSkills(dataDir string, cfg *config.Config, loggers ...*slog.Logger) *skill.SkillCatalog {
	skillsDir := filepath.Join(dataDir, "skills")
	catalog := skill.NewSkillCatalog(skillsDir, loggers...)
	catalog.SetEnabledFn(cfg.IsSkillEnabled)

	builtinDir := filepath.Join(dataDir, "builtin-skills")
	if err := installBuiltinSkills(builtinDir); err != nil {
		logkit.Or(loggers...).Warn("skill: install builtin skills failed", "error", err)
	} else if err := catalog.SetBuiltinDir(builtinDir); err != nil {
		logkit.Or(loggers...).Warn("skill: load builtin skills failed", "error", err)
	}
	return catalog
}

// installBuiltinSkills 把嵌入的内置技能落盘到 builtinDir（应用独占管理目录）。
func installBuiltinSkills(builtinDir string) error {
	sub, err := fs.Sub(resources.Skills, "skills")
	if err != nil {
		return err
	}
	return skill.MaterializeBuiltin(sub, builtinDir)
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

// setupTools 初始化共享基础工具注册表（非工作区依赖类：todo/技能/compact/time/web/邮件/cron）。
// 工作区文件/bash 工具由每个会话的 Agent 按自己的执行目录注册，保证多会话并行互不串目录。
func setupTools(todoStore *plan.Store, catalog *skill.SkillCatalog, ports toolConfigPorts, loggers ...*slog.Logger) *tools.ToolRegistry {
	toolReg := tools.NewToolRegistry()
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

// buildHooks 装配 cron 子代理使用的 hook 链（独立审批存储、无 UI asker）。
func buildHooks(cfg *config.Config, sw *sensitiveword.Service, ws workspace.Provider, loggers ...*slog.Logger) *hooks.HookSystem {
	return buildHooksWith(cfg, sw, ws, nil, nil, loggers...)
}

// buildHooksWith 装配会话运行时使用的 hook 链：
// 可选的 worktree 主仓库保护 hook 最先执行，其后是工具审批（同一实例兼作
// 脚本 hook 的 validator）、调用日志、大输出观察、敏感词拦截与用户脚本 hooks。
func buildHooksWith(cfg *config.Config, sw *sensitiveword.Service, ws workspace.Provider, approvals *hooks.ApprovalStore, guard hooks.PreToolUseHook, loggers ...*slog.Logger) *hooks.HookSystem {
	log := logkit.Or(loggers...)
	hookSys := hooks.NewHookSystemWithApprovals(approvals, log)
	if guard != nil {
		hookSys.RegisterPreToolUse(guard)
	}
	permissionHook := hooks.NewPermissionHook(hookSys.Approvals(), permissionPolicy{cfg: cfg}, log)
	hookSys.RegisterPreToolUse(permissionHook)
	hookSys.RegisterPreToolUse(hooks.NewLogHook(log))
	hookSys.RegisterPostToolUse(hooks.NewLargeOutputHook(log))
	if sw != nil {
		hookSys.RegisterUserPromptSubmit(hooks.NewSensitiveWordPromptHook(sw, log))
	}
	hooks.RegisterScriptHooks(hookSys, scriptHookProvider(cfg), ws, permissionHook)
	return hookSys
}

// scriptHookProvider 返回实时读取用户自定义 hooks 的脚本 hook 提供者。
func scriptHookProvider(cfg *config.Config) hooks.ScriptHookProvider {
	return func() []hooks.ScriptHookConfig {
		if cfg == nil {
			return nil
		}
		return cfg.ScriptHooksInfo()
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

// userDataDir 返回固定用户级数据根目录 ~/.desktop-agent。
// 主目录不可用时回退到系统临时目录，绝不回退到当前工作区。
func userDataDir() string {
	home, err := os.UserHomeDir()
	return resolveUserDataDir(home, err)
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
