package backend

// System 持有 desktop-agent 后端的全部已初始化组件。
// 由 Setup() 一次性组装，供原生 UI 前端（frontend 包）使用 —— UI 是唯一运行模式。

import (
	"context"
	"desktop-agent/backend/agent"
	"desktop-agent/backend/config"
	"desktop-agent/backend/cron"
	"desktop-agent/backend/fileutil"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/mcp"
	"desktop-agent/backend/memory"
	"desktop-agent/backend/sensitiveword"
	"desktop-agent/backend/session"
	"desktop-agent/backend/skill"
	"desktop-agent/backend/tools"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// System 是后端的组装结果。
type System struct {
	Cfg     *config.Config
	Ctx     context.Context
	cancel  context.CancelFunc // Ctx 的取消函数（Shutdown 时中止运行中的回合）
	WorkDir string

	Tools  *tools.ToolRegistry
	Agent  *agent.Agent
	Hooks  *hooks.HookSystem
	Cron   *cron.CronScheduler
	MCP    *mcp.MCPManager
	Todos  *tools.TodoStore
	Skills *skill.SkillCatalog
	Memory *memory.MemorySystem
	Engine *TurnEngine
	CronR  *cron.Runner           // cron 执行器（面板运行史/手动触发经此访问）
	SW     *sensitiveword.Service // 敏感词检测服务（nil = 初始化失败，检测禁用）

	// shutdownOnce 保证清理只执行一次：信号路径与窗口关闭路径可并发/重复
	// 调用 Shutdown，后到者在首个清理完成后立即返回
	shutdownOnce sync.Once
}

// Shutdown 是优雅退出的统一清理入口（窗口关闭 / SIGINT / SIGTERM 时调用）。
// 幂等：信号 goroutine 与主线程两条路径并发/重复调用时清理只跑一次。
// 顺序：先取消运行中回合（Ctx 取消传播到 TurnEngine 与 cron runner 的派生
// ctx），等运行中回合收尾（带 10s 超时兜底，防顽固回合挂死退出），
// 再停调度循环，然后关闭全部 MCP 客户端（收掉 stdio 子进程防孤儿），
// 最后调用日志关闭钩子（CloseLogging，空操作）。前端 poller goroutine 绑定
// 进程生命周期，随进程退出自然终止，无需显式停止。
func (s *System) Shutdown() {
	s.shutdownOnce.Do(func() {
		slog.Info("shutdown started")
		// 先关门再取消/等待：否则新回合可能在 Wait 归零与 inflight.Add 之间复活
		s.Engine.BeginShutdown()
		s.cancel()
		// 等运行中回合结束：Agent.Run 返回即完成落盘与事件收尾，
		// 硬杀会让正在写文件/发请求的工具中途截断
		s.Engine.Wait(10 * time.Second)
		s.Cron.Stop()
		s.MCP.CloseAll()
		CloseLogging()
	})
}

// alwaysAllowStore 把配置中心适配为 hooks 的「永久允许」持久化存储。
// 决策记录写入 config.json 的 alwaysAllow 段，重启后仍生效。
type alwaysAllowStore struct{ cfg *config.Config }

func (s alwaysAllowStore) IsAllowed(scope string) bool { return s.cfg.IsAlwaysAllowed(scope) }
func (s alwaysAllowStore) Allow(scope string) error    { return s.cfg.AllowAlways(scope) }

// Setup 初始化全部后端组件并返回组装好的 System。
// rootCtx 是进程生命周期根 ctx（main 经 signal.NotifyContext 提供）：
// 取消即通知运行中的回合/调度器退出。
func Setup(rootCtx context.Context) *System {
	logPath := InitLogging()

	cfg := config.LoadConfig()
	workDir := tools.GetCwd() // 当前工作区（文件工具根）
	dataDir := userDataDir()  // 用户级数据根（~/.desktop-agent）
	// 数据目录与文件整体收紧到 0700/0600
	fileutil.TightenTree(dataDir)
	// 根 ctx 再包一层可取消 ctx：Shutdown 时由 System 主动取消，
	// 传播到 TurnEngine 回合 / cron runner 派生 ctx，中止运行中工作
	ctx, cancel := context.WithCancel(rootCtx)
	slog.Info("startup", "version", Version, "workDir", workDir, "dataDir", dataDir, "logFile", logPath)

	catalog := setupSkills(dataDir, cfg)
	memSys := setupMemory(dataDir, cfg)
	todoStore := tools.NewTodoStore() // todo_write 的外部可读存储（计划面板轮询）
	toolReg := setupTools(workDir, todoStore, catalog)
	cronScheduler := setupCron(dataDir, toolReg)
	mcpManager := setupMCP(cfg)
	swSvc := setupSensitiveWord(dataDir, cfg)
	hookSys := setupHooks(cfg, swSvc)
	// 会话存储跨 Agent 共享一个实例：index.json 的读-改-写互斥在 Store 内
	sessions := session.NewStore(filepath.Join(dataDir, ".sessions"))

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

	// task 工具需要 agent 引用，在 agent 创建后注册
	toolReg.Register(tools.NewTaskTool(mainAgent))

	// cron 执行域：执行器端口由 agent 适配器实现（per-job 专属 Agent 在
	// 专属会话执行），事件/邮件端口经 Options 注入；调度器与执行器在
	// 组装根会合，两个领域包互不依赖。
	cronRunner := cron.NewRunner(cronScheduler,
		newAgentCronExecutor(agent.Params{
			Cfg:      cfg,
			Tools:    toolReg,
			Catalog:  catalog,
			Memory:   memSys,
			WorkDir:  workDir,
			DataDir:  dataDir,
			MCP:      mcpManager,
			Sessions: sessions,
		}, swSvc),
		ctx, filepath.Join(dataDir, "cron-runs"),
		cron.WithEventSink(cronEventSink{reporter: mainAgent}),
		cron.WithNotifier(smtpNotifier{cfg: cfg}),
	)
	cronScheduler.SetOnFire(cronRunner.Execute)
	// 任务删除通知执行器：终止运行中的执行，并退役执行槽唤醒所有排队触发。
	// 仅靠 CancelRun 碰不到还在等锁的 goroutine，已删任务可能「复活」。
	cronScheduler.SetOnCancel(cronRunner.RemoveJob)

	// 启动 cron 调度器
	cronScheduler.Start()

	// MCP 启动自动重连：启用状态持久化在配置里，重启后按配置恢复连接
	// （stdio 子进程随进程退出关闭；逐个串行连接，失败记录在状态快照 LastError）
	go func() {
		for _, st := range mcpManager.ServerStatuses() {
			if st.Enabled && !st.Connected {
				if msg := mcpManager.Connect(st.Name); msg != "" {
					slog.Warn("mcp: auto-reconnect failed", "server", st.Name, "msg", msg)
				}
			}
		}
	}()

	sys := &System{
		Cfg:     cfg,
		Ctx:     ctx,
		cancel:  cancel,
		WorkDir: workDir,
		Tools:   toolReg,
		Agent:   mainAgent,
		Hooks:   hookSys,
		Cron:    cronScheduler,
		MCP:     mcpManager,
		Todos:   todoStore,
		Skills:  catalog,
		Memory:  memSys,
		CronR:   cronRunner,
		SW:      swSvc,
	}
	sys.Engine = NewTurnEngine(sys)
	return sys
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
func setupMemory(dataDir string, cfg *config.Config) *memory.MemorySystem {
	memoryDir := filepath.Join(dataDir, ".memory")
	memIndexPath := filepath.Join(memoryDir, "MEMORY.md")
	llm := cfg.LLMInfo()
	memClient := agent.NewLLMClient(llm.BaseURL, llm.APIKey)
	return memory.NewMemorySystem(memoryDir, memIndexPath, memClient, llm.Model)
}

// setupTools 初始化内置工具注册表（bash/文件类/glob/todo/load_skill/compact）。
func setupTools(workDir string, todoStore *tools.TodoStore, catalog *skill.SkillCatalog) *tools.ToolRegistry {
	toolReg := tools.NewToolRegistry()
	toolReg.Register(tools.NewBashTool())
	toolReg.Register(tools.NewReadFileTool(workDir))
	toolReg.Register(tools.NewWriteFileTool(workDir))
	toolReg.Register(tools.NewEditFileTool(workDir))
	toolReg.Register(tools.NewGlobTool(workDir))
	toolReg.Register(tools.NewTodoWriteToolWithStore(todoStore))
	toolReg.Register(tools.NewLoadSkillTool(catalog))
	toolReg.Register(tools.NewListSkillsTool(catalog))
	toolReg.Register(tools.NewLoadSkillResourceTool(catalog))
	toolReg.Register(tools.NewCompactTool())
	return toolReg
}

// setupCron 初始化 cron 调度器，并注册 cron 工具。
func setupCron(dataDir string, toolReg *tools.ToolRegistry) *cron.CronScheduler {
	cronScheduler := cron.NewCronScheduler(dataDir)
	toolReg.Register(tools.NewScheduleCronTool(cronScheduler))
	toolReg.Register(tools.NewListCronsTool(cronScheduler))
	toolReg.Register(tools.NewCancelCronTool(cronScheduler))
	return cronScheduler
}

// setupMCP 初始化 MCP 管理器（服务器配置来自配置中心，可持久化）。
func setupMCP(cfg *config.Config) *mcp.MCPManager {
	return mcp.NewMCPManager(cfg)
}

// setupHooks 创建 Hook 系统并注册全部 hook
// （类型化事件 + UI 权限询问通道）。
// sw 非 nil 时注册敏感词拦截 hook（开关在 Service 内，即时生效）。
func setupHooks(cfg *config.Config, sw *sensitiveword.Service) *hooks.HookSystem {
	hookSys := hooks.NewHookSystem()
	hookSys.SetAlwaysStore(alwaysAllowStore{cfg: cfg})
	hookSys.RegisterUserPromptSubmit(hooks.NewContextInjectHook())
	hookSys.RegisterPreToolUse(hooks.NewPermissionHook(hookSys))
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

// userDataDir 返回用户级数据根目录 ~/.desktop-agent。
// 获取家目录失败时退回当前工作目录（保持可用性优先）。
func userDataDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return tools.GetCwd()
	}
	return filepath.Join(home, ".desktop-agent")
}
