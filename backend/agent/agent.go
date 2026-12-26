package agent

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"

	"desktop-agent/backend/changes"
	"desktop-agent/backend/config"
	"desktop-agent/backend/hooks"
	logkit "desktop-agent/backend/logger"
	"desktop-agent/backend/mcp"
	"desktop-agent/backend/memory"
	"desktop-agent/backend/plan"
	"desktop-agent/backend/recovery"
	"desktop-agent/backend/session"
	"desktop-agent/backend/skill"
	"desktop-agent/backend/tools"
	"desktop-agent/backend/usage"
	"desktop-agent/backend/workspace"

	"github.com/openai/openai-go/v3"
)

// Params 是创建 Agent 的全部依赖（组装根 backend.Setup 构造）。
// 显式列出依赖而不是无限增长的参数列表，接线关系一目了然。
type Params struct {
	Cfg       *config.Config       // 配置中心（模型热切换、工具/技能开关来源）
	Tools     *tools.ToolRegistry  // 主代理工具注册表
	Hooks     *hooks.HookSystem    // Hook 系统（权限、日志等）
	Catalog   *skill.SkillCatalog  // 技能目录
	Memory    *memory.MemorySystem // 记忆系统
	Soul      SoulReader           // 人格设定（SOUL.md）只读面；可选
	Workspace workspace.Provider   // 当前工作区（文件工具根、bash cwd、系统提示与 hooks 边界来源）
	DataDir   string               // 用户级数据根（transcripts/sessions 等）
	MCP       *mcp.MCPManager      // MCP 管理器
	Todos     *plan.Store          // 本 Agent 的计划存储（主代理与 cron 子代理各持一份，避免串会话）
	Sessions  *session.Store       // 会话存储（跨 Agent 共享：index.json 互斥）

	// 固定会话绑定（cron 等场景）：非空时代理启动即切换/创建该 ID 的会话，
	// 而不是恢复最近会话；SessionTitle 为会话索引中的标题（空则用 ID）。
	SessionID    string
	SessionTitle string

	// Subagents 具名子代理定义与子代理访问策略来源（插件/用户配置；可选；nil 时仅默认子代理）。
	Subagents SubagentCatalog

	// Usage 可选：token 用量统计存储。
	Usage *usage.Store
	// Changes 可选：文件变更跟踪器（子代理文件工具记录变更）。
	Changes *changes.Tracker
	// ModelOverride 可选：固定使用指定模型（定时任务指定模型）。
	ModelOverride string
	// Health 可选：跨主代理与 cron 共享的模型运行时冷却健康状态；nil 时新建独立实例。
	Health *config.ModelHealthTracker

	// Unattended 标记无人值守 Agent（定时任务及其派生的子代理）：
	// 所有工具调用都不经 UI 审批通道，需要确认即安全拒绝，绝不弹窗阻塞。
	Unattended bool

	// Log 可选日志器；nil 时回退 slog.Default()。
	Log *slog.Logger
}

// Agent 封装 LLM 调用、工具注册表、Hook 触发与回合循环，并协调各协作方：
// 连接/提示词状态由 ModelSelector 持有，会话级数据由 SessionState 持有，
// 各子系统只按窄接口注入。
type Agent struct {
	log              *slog.Logger               // 注入的日志器（nil 回退 slog.Default）
	llm              ModelSelector              // 当前 LLM 连接/模型、系统提示上下文与流式标记
	session          SessionState               // 会话级状态：历史、回合摘要、会话 ID 与上下文槽
	tools            *tools.ToolRegistry        // 主代理工具注册表
	subTools         *tools.ToolRegistry        // 子代理工具注册表
	hooks            HookRunner                 // Hook 系统
	catalog          SkillCatalog               // 技能目录
	subagents        SubagentCatalog            // 具名子代理与子代理访问策略（插件/用户配置）
	memory           MemoryReader               // 记忆系统（只读面）
	soul             SoulReader                 // 人格设定（SOUL.md）只读面
	sessions         SessionStore               // 会话存储（快照/索引 IO + 跨 Agent 互斥）
	mcp              MCPToolbox                 // MCP 管理器工具面
	cfg              ConfigSource               // 配置中心（模型与工具开关来源）
	todos            TodoStore                  // 本 Agent 的 todo 计划（会话切换时由历史摘要恢复）
	workspace        workspace.Provider         // 工作区来源（文件工具/系统提示/hooks 的统一来源）
	dataDir          string                     // 用户级数据根（transcripts 等）
	transcriptDir    string                     // transcript 保存目录
	toolResultsDir   string                     // 大工具结果持久化目录
	unattended       bool                       // 无人值守：工具审批一律拒绝，不弹 UI 弹窗
	recoveryState    *recovery.State            // 错误恢复状态（自带互斥锁）
	usage            *usage.Store               // token 用量统计（可选）
	limiter          *modelLimiter              // 每模型并发上限
	health           *config.ModelHealthTracker // 模型冷却健康状态（独立锁，不属配置中心）
	modelOverride    string                     // 固定模型覆盖（定时任务指定模型）
	roundsSinceTodo  atomic.Int32               // 距上次 todo 更新的轮数（nag 计数器）
	onEvent          func(AgentEvent)           // 事件回调（UI 实时展示用；nil 不通知）
	onEventMu        sync.Mutex                 // onEvent 读写锁（跨 goroutine Emit）
	turnActive       atomic.Bool                // 回合进行中标记（所有写入在 sessionOpMu 内完成，读者可用原子读）
	sessionOpMu      sync.Mutex                 // 极短临界区锁：只保护 turnActive 与 sessionSwitching 标志读写（不跨 IO/hook 持有）
	sessionSwitching bool                       // 会话切换/截断/分支进行中（与 tryBeginTurn 互斥，见 tryBeginSessionSwitch）
	compacting       atomic.Bool                // 上下文压缩进行中标志（ContextUsage 快照读取）
	turnCtxMu        sync.RWMutex               // turnCtx 读写锁：读者须与写侧（Run）不同 goroutine 时仍安全
	turnCtx          context.Context            // 当前回合 ctx：子代理/压缩等辅助 LLM 调用经它响应 Stop
	steerMu          sync.Mutex                 // 保护 steerOpen / steerQueue（UI 线程 Steer 与回合循环并发）
	steerOpen        bool                       // 当前回合是否接受引导消息（回合内有效）
	steerQueue       []steerMessage             // 已接受、待注入当前回合的引导消息
	lastTurnMu       sync.RWMutex               // 本回合结局快照：回合 goroutine 写，cron 执行器读
	lastTurn         lastTurnOutcome            // 与是否落档无关（blocked 不落档也要能被读到）
	streamSeq        atomic.Uint64              // 每次 LLM 输出尝试的全局序列（流式事件分组用）
	subRunSeq        atomic.Uint64              // 每次子代理运行的全局序列（子事件分组用）

	// 固定会话绑定（cron 等场景）：Start 时据此切换/创建会话，而非恢复最近会话。
	fixedSessionID    string
	fixedSessionTitle string
}

// auxCtx 返回辅助 LLM 调用使用的 ctx：回合内用回合 ctx 以响应 Stop，回合外回退 Background。
// 加锁使读者移出回合 goroutine 后仍免于竞争。
func (a *Agent) auxCtx() context.Context {
	a.turnCtxMu.RLock()
	ctx := a.turnCtx
	a.turnCtxMu.RUnlock()
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

// 工具步骤 / 事件状态口径：ToolEnd 事件与前端工具卡共用这一组字符串。
// tools.ToolStatusSuccess 的字面值是 "success"，落到事件里叫 "completed"，
// 两者不是同一个概念，别合并成一套常量。
const (
	toolEndCompleted = "completed"
	toolEndError     = "error"
	toolEndDenied    = "denied"
	toolEndCancelled = "cancelled"
)

// 回合结束状态口径：写入 sessionTurns.Result，cron 按字符串分类归档。
// 这些常量与 cron 的同名常量字面值须保持一致。
const (
	turnDone      = "done"
	turnError     = "error"
	turnCancelled = "cancelled"
	turnMaxTokens = "max_tokens"
	turnBlocked   = "blocked"
)

// currentWorkDir 返回当前工作区目录（未注入 Provider 时为空串）。
func (a *Agent) currentWorkDir() string {
	if a.workspace == nil {
		return ""
	}
	return a.workspace.Current()
}

// NewAgent 按依赖参数装配 Agent：只建立协作方与工具表，不做会话 IO，
// 也不触发 hook。启动生命周期（绑定会话、初始化系统提示上下文、SessionStart）
// 由调用方在装配完成后调用 Start 完成。
func NewAgent(p Params) *Agent {
	llm := p.Cfg.LLMInfo()
	if p.Workspace == nil {
		p.Workspace = workspace.NewRoot("", workspace.Options{})
	}

	a := &Agent{
		log:               logkit.Or(p.Log),
		llm:               newModelSelector(llm),
		subTools:          tools.NewToolRegistry(),
		dataDir:           p.DataDir,
		transcriptDir:     fmt.Sprintf("%s/.transcripts", p.DataDir),
		toolResultsDir:    fmt.Sprintf("%s/.tool-results", p.DataDir),
		recoveryState:     &recovery.State{},
		workspace:         p.Workspace,
		usage:             p.Usage,
		limiter:           newModelLimiter(),
		modelOverride:     p.ModelOverride,
		unattended:        p.Unattended,
		fixedSessionID:    p.SessionID,
		fixedSessionTitle: p.SessionTitle,
	}
	// 必选依赖：Cfg 由组装根注入（NewAgent 入口即读取 LLMInfo）。
	a.cfg = p.Cfg
	if p.Health != nil {
		a.health = p.Health
	} else {
		a.health = config.NewModelHealthTracker()
	}
	// 可选依赖：具体指针为 nil 时不赋给接口，保持 Agent 侧 nil 语义。
	if p.Hooks != nil {
		a.hooks = p.Hooks
	}
	if p.Catalog != nil {
		a.catalog = p.Catalog
	}
	if p.Memory != nil {
		a.memory = p.Memory
	}
	if p.Soul != nil {
		a.soul = p.Soul
	}
	if p.Sessions != nil {
		a.sessions = p.Sessions
	}
	if p.MCP != nil {
		a.mcp = p.MCP
	}
	if p.Subagents != nil {
		a.subagents = p.Subagents
	}
	// Tools / Todos 是装配必需的能力：未注入时用空表与空存储兜底，
	// 保证工具表、落盘快照（todos.Snapshot）与 todo 提醒等路径口径一致，
	// 不出现「注册了 todo_write 却无存储」「落盘时对 nil 调用」的半接状态。
	if p.Tools == nil {
		p.Tools = tools.NewToolRegistry()
	}
	if p.Todos == nil {
		p.Todos = plan.NewStore()
	}
	a.todos = p.Todos

	// 每个 Agent 克隆共享工具集并注册绑定本 Agent 存储的 todo_write。
	// 分发层统一按工具名分派。
	a.tools = bindAgentTools(p.Tools, p.Todos, func() {
		a.roundsSinceTodo.Store(0)
	})
	// spawn_subagent 在共享表里注册是为了让 cron Agent 也能派发子代理，
	// 但共享实例绑定了创建它的那个 Agent。这里一律覆盖为「绑定本 Agent」的
	// 实例：否则定时任务的子代理会跑在主 Agent 的 hooks / 事件通道 / ctx 上，
	// 弹主界面审批框且取消不掉。
	a.tools.Register(tools.NewSpawnSubagentTool(a))

	// 子代理工具注册表：工作区文件工具 + 时间工具 + 共享的 send_email 工具，
	// 不含 task/todo_write（禁止递归）。技能工具在每次派生子代理时按访问策略构建受限视图。
	tools.RegisterWorkspaceTools(a.subTools, p.Workspace)
	a.bindChangeTracking(p.Changes)
	// 子代理同样需要准确的当前日期/时间：与主 Agent 共用配置中心，
	// 设置页保存时区后下一次查询立即生效。
	a.subTools.Register(tools.NewGetCurrentTimeToolWithProvider(p.Cfg))
	// send_email 与主 Agent / cron 共用同一实例（同一发信端口），
	// 是否可发仍由设置页工具开关与权限审批控制。
	if mailTool := p.Tools.Get("send_email"); mailTool != nil {
		a.subTools.Register(mailTool)
	}

	return a
}

// bindChangeTracking 为本 Agent 的文件写入/编辑工具绑定变更跟踪器与当前会话读取函数。
// 每个 Agent 使用自己的工具实例：主代理与 cron 共享同一个 Tracker，但记录必须
// 归属各自当前会话；子代理复用父 Agent 的当前会话，变更显示在父会话下。
func (a *Agent) bindChangeTracking(tracker *changes.Tracker) {
	if tracker == nil {
		return
	}
	bind := func(toolsReg *tools.ToolRegistry) {
		if wt, ok := toolsReg.Get("write_file").(*tools.WriteFileTool); ok {
			wt.SetTracker(tracker)
			wt.SetSessionProvider(a.currentSessionID)
		}
		if et, ok := toolsReg.Get("edit_file").(*tools.EditFileTool); ok {
			et.SetTracker(tracker)
			et.SetSessionProvider(a.currentSessionID)
		}
	}
	// 主代理从共享表克隆的是共享工具实例；这里替换为本 Agent 专属实例，
	// 避免不同 Agent 的会话 ID 互相覆盖。
	wt := tools.NewWriteFileTool(a.workspace)
	wt.SetTracker(tracker)
	wt.SetSessionProvider(a.currentSessionID)
	a.tools.Register(wt)
	et := tools.NewEditFileTool(a.workspace)
	et.SetTracker(tracker)
	et.SetSessionProvider(a.currentSessionID)
	a.tools.Register(et)
	bind(a.subTools)
}

// logger 返回注入的日志器；零值 Agent（测试字面量）回退默认日志器。
func (a *Agent) logger() *slog.Logger { return logkit.Or(a.log) }

func (a *Agent) msgsAppend(msgs ...openai.ChatCompletionMessageParamUnion) {
	a.session.AppendMessages(msgs...)
}

func (a *Agent) msgsReplace(msgs []openai.ChatCompletionMessageParamUnion) {
	a.session.ReplaceMessages(msgs)
}

func (a *Agent) msgsSnapshot() []openai.ChatCompletionMessageParamUnion {
	return a.session.Messages()
}

func (a *Agent) turnsAppend(t session.TurnSummary) {
	a.session.AppendTurn(t)
}

func (a *Agent) turnsSnapshot() []session.TurnSummary {
	return a.session.Turns()
}
