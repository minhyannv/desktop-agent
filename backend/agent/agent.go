package agent

import (
	"context"
	"desktop-agent/backend/config"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/instructions"
	"desktop-agent/backend/mcp"
	"desktop-agent/backend/memory"
	"desktop-agent/backend/plan"
	"desktop-agent/backend/recovery"
	"desktop-agent/backend/session"
	"desktop-agent/backend/skill"
	"desktop-agent/backend/tools"
	"desktop-agent/backend/workspace"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
)

// Params 是创建 Agent 的全部依赖（组装根 backend.Setup 构造）。
// 显式列出依赖而不是无限增长的参数列表，接线关系一目了然。
type Params struct {
	Cfg       *config.Config       // 配置中心（模型热切换、工具/技能开关来源）
	Tools     *tools.ToolRegistry  // 主代理工具注册表
	Hooks     *hooks.HookSystem    // Hook 系统（权限、日志等）
	Catalog   *skill.SkillCatalog  // 技能目录
	Memory    *memory.MemorySystem // 记忆系统
	Workspace workspace.Provider   // 当前工作区（文件工具根、bash cwd、系统提示与 hooks 边界来源）
	DataDir   string               // 用户级数据根（transcripts/sessions 等）
	MCP       *mcp.MCPManager      // MCP 管理器
	Todos     *plan.Store          // 本 Agent 的计划存储（主代理与 cron 子代理各持一份，避免串会话）
	Sessions  *session.Store       // 会话存储（跨 Agent 共享：index.json 互斥）

	// 固定会话绑定（cron 等场景）：非空时代理启动即切换/创建该 ID 的会话，
	// 而不是恢复最近会话；SessionTitle 为会话索引中的标题（空则用 ID）。
	SessionID    string
	SessionTitle string

	// Unattended 标记无人值守 Agent（定时任务及其派生的子代理）：
	// 所有工具调用都不经 UI 审批通道，需要确认即安全拒绝，绝不弹窗阻塞。
	Unattended bool
}

// Agent 封装 LLM 客户端、工具注册表、Hook 系统、对话历史与各协作子系统，
// 提供工具调用循环的核心逻辑。
type Agent struct {
	client          openai.Client                            // LLM 客户端（当前选中模型的生效连接参数）
	model           string                                   // 当前选中模型名
	turnModel       string                                   // 本回合绑定的模型名（仅回合 goroutine 读写）
	turnModelConfig config.ModelConfig                       // 本回合绑定的模型参数（采样/思考选项；仅回合 goroutine 读写）
	turnClient      openai.Client                            // 本回合绑定的客户端，与 turnModel 成对解析
	tools           *tools.ToolRegistry                      // 主代理工具注册表
	subTools        *tools.ToolRegistry                      // 子代理工具注册表
	hooks           *hooks.HookSystem                        // Hook 系统
	catalog         *skill.SkillCatalog                      // 技能目录
	memory          *memory.MemorySystem                     // 记忆系统
	messages        []openai.ChatCompletionMessageParamUnion // 对话历史（不含 system 消息；mu 保护）
	sessionTurns    []session.TurnSummary                    // 已持久化的回合摘要（时间正序；mu 保护）
	sessions        *session.Store                           // 会话存储（快照/索引 IO + 跨 Agent 互斥）
	roundsSinceTodo atomic.Int32                             // 距上次 todo 更新的轮数（nag 计数器；并发防御用原子操作）
	dataDir         string                                   // 用户级数据根（全局指令等用户级数据来源）
	transcriptDir   string                                   // transcript 保存目录
	toolResultsDir  string                                   // 大工具结果持久化目录
	sessionID       string                                   // 当前会话 ID（仅回合/会话切换路径写）
	turnSteps       []session.TurnStep                       // 当前回合的工具步骤（仅回合 goroutine 读写；saveSession 落档）
	sysCtx          map[string]any                           // 系统提示上下文（cfgMu 保护）
	recoveryState   *recovery.State                          // 错误恢复状态（自带互斥锁）
	mcpManager      *mcp.MCPManager                          // MCP 管理器
	cfg             *config.Config                           // 配置中心
	workspace       workspace.Provider                       // 工作区来源（文件工具/系统提示/hooks 的统一来源）
	unattended      bool                                     // 无人值守：工具审批一律拒绝，不弹 UI 弹窗
	onEvent         func(AgentEvent)                         // 事件回调（UI 实时展示用；nil 不通知）
	onEventMu       sync.Mutex                               // onEvent 读写锁（跨 goroutine Emit）
	cfgMu           sync.Mutex                               // 配置热更新锁（client/model/sysCtx 等）
	instrMu         sync.Mutex                               // 两级自定义指令快照锁
	projectCache    instructions.ProjectCache                // 项目 AGENTS.md 缓存（按目录 + mtime + size）
	userInstr       string                                   // 全局用户指令内容（已 trim；空 = 未配置）
	projectInstr    string                                   // 项目指令内容（已 trim；空 = 未配置/读取失败）
	projectInfo     instructions.Info                        // 项目指令读取状态（设置页展示）
	projectErr      string                                   // 上次记录的项目指令错误（避免重复刷日志）
	mu              sync.RWMutex                             // messages/sessionTurns 读写锁
	turnActive      atomic.Bool                              // 回合进行中标记（会话切换守卫）
	compacting      atomic.Bool                              // 上下文压缩进行中标志（ContextUsage 快照读取）
	streamDisabled  atomic.Bool                              // 端点不支持流式：首次失败后置位，后续直接走非流式
	turnCtxMu       sync.RWMutex                             // turnCtx 读写锁：读者须与写侧（Run）不同 goroutine 时仍安全
	turnCtx         context.Context                          // 当前回合 ctx：子代理/压缩等辅助 LLM 调用经它响应 Stop（Run 开始时设置、结束时复位 nil）
	todos           *plan.Store                              // 本 Agent 的 todo 计划（会话切换时由历史摘要恢复）
	turnNotices     []string                                 // 当前回合产生的系统提示行（仅回合 goroutine 读写）
	turnThinking    []string                                 // 当前回合各轮 LLM 的思考内容（仅回合 goroutine 读写；落档回合摘要）
	turnSteers      []string                                 // 当前回合插入的引导消息（仅回合 goroutine 读写；落档回合摘要）
	steerMu         sync.Mutex                               // 保护 steerOpen / steerQueue（UI 线程 Steer 与回合循环并发）
	steerOpen       bool                                     // 当前回合是否接受引导消息（回合内有效）
	steerQueue      []string                                 // 已接受、待注入当前回合的引导消息
	lastTurnMu      sync.RWMutex                             // 本回合结局快照：回合 goroutine 写，cron 执行器读
	lastTurn        lastTurnOutcome                          // 与是否落档无关（blocked 不落档也要能被读到）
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

// NewLLMClient 按地址/密钥构建 OpenAI 兼容客户端（每模型独立必填，
// 不存在全局默认连接参数），供主代理、记忆系统与配置热切换共用，
// 保证解析结果只有一处构建逻辑。
func NewLLMClient(baseURL, apiKey string) openai.Client {
	opts := []option.RequestOption{option.WithAPIKey(apiKey)}
	if baseURL != "" {
		opts = append(opts, option.WithBaseURL(baseURL))
	}
	return openai.NewClient(opts...)
}

// currentWorkDir 返回当前工作区目录（未注入 Provider 时为空串）。
func (a *Agent) currentWorkDir() string {
	if a.workspace == nil {
		return ""
	}
	return a.workspace.Current()
}

// NewAgent 根据依赖参数创建 Agent。
// workspace 是当前工作区来源（子代理文件工具的根）；dataDir 是用户级数据根。
func NewAgent(p Params) *Agent {
	llm := p.Cfg.LLMInfo()
	if p.Workspace == nil {
		p.Workspace = workspace.NewRoot("", workspace.Options{})
	}

	a := &Agent{
		client:         NewLLMClient(llm.BaseURL, llm.APIKey),
		model:          llm.Model,
		hooks:          p.Hooks,
		catalog:        p.Catalog,
		memory:         p.Memory,
		todos:          p.Todos,
		sessions:       p.Sessions,
		dataDir:        p.DataDir,
		transcriptDir:  fmt.Sprintf("%s/.transcripts", p.DataDir),
		toolResultsDir: fmt.Sprintf("%s/.tool-results", p.DataDir),
		recoveryState:  &recovery.State{},
		mcpManager:     p.MCP,
		cfg:            p.Cfg,
		workspace:      p.Workspace,
		unattended:     p.Unattended,
	}
	// 每个 Agent 克隆共享工具集并覆盖 todo_write 为本 Agent 的存储。
	// 分发层统一按工具名分派。
	a.tools = bindAgentTools(p.Tools, a.todos, func() {
		a.roundsSinceTodo.Store(0)
	})
	// spawn_subagent 在共享表里注册是为了让 cron Agent 也能派发子代理，
	// 但共享实例绑定了创建它的那个 Agent。这里一律覆盖为「绑定本 Agent」的
	// 实例：否则定时任务的子代理会跑在主 Agent 的 hooks / 事件通道 / ctx 上，
	// 弹主界面审批框且取消不掉。
	a.tools.Register(tools.NewSpawnSubagentTool(a))

	// 子代理工具注册表：工作区文件工具 + 时间工具 + 共享的 send_email 工具，
	// 不含 task/todo_write（禁止递归）。
	a.subTools = tools.NewToolRegistry()
	tools.RegisterWorkspaceTools(a.subTools, p.Workspace)
	// 子代理同样需要准确的当前日期/时间：与主 Agent 共用配置中心，
	// 设置页保存时区后下一次查询立即生效。
	a.subTools.Register(tools.NewGetCurrentTimeToolWithProvider(p.Cfg.TimezoneInfo))
	// send_email 与主 Agent / cron 共用同一实例（同一发信端口），
	// 是否可发仍由设置页工具开关与权限审批控制。
	if p.Tools != nil {
		if mailTool := p.Tools.Get("send_email"); mailTool != nil {
			a.subTools.Register(mailTool)
		}
	}

	// 固定会话绑定：cron 等场景不恢复最近会话，而是切换/创建指定会话。
	// 不先 initSessions 可避免无意义地载入另一个会话，也避免 cron 专用
	// 存储里的会话被主会话过滤规则误伤。
	if p.SessionID != "" {
		title := p.SessionTitle
		if title == "" {
			title = p.SessionID
		}
		a.ensureSession(p.SessionID, title)
	} else {
		a.initSessions()
	}

	a.refreshInstructions()
	a.cfgMu.Lock()
	a.sysCtx = a.updateContext()
	a.cfgMu.Unlock()

	return a
}

func (a *Agent) msgsAppend(msgs ...openai.ChatCompletionMessageParamUnion) {
	a.mu.Lock()
	a.messages = append(a.messages, msgs...)
	a.mu.Unlock()
}

func (a *Agent) msgsReplace(msgs []openai.ChatCompletionMessageParamUnion) {
	a.mu.Lock()
	a.messages = msgs
	a.mu.Unlock()
}

// msgsSnapshot 返回对话历史的浅拷贝副本（mu 读锁内）。
// 元素为含指针的结构体，但所有压缩路径只做元素级替换、不修改指针指向的内容，
// 浅拷贝即可避免「读方遍历时写方 append 扩容」的数据竞争。
func (a *Agent) msgsSnapshot() []openai.ChatCompletionMessageParamUnion {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]openai.ChatCompletionMessageParamUnion, len(a.messages))
	copy(out, a.messages)
	return out
}

func (a *Agent) turnsAppend(t session.TurnSummary) {
	a.mu.Lock()
	a.sessionTurns = append(a.sessionTurns, t)
	a.mu.Unlock()
}

func (a *Agent) turnsSnapshot() []session.TurnSummary {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]session.TurnSummary, len(a.sessionTurns))
	copy(out, a.sessionTurns)
	return out
}
