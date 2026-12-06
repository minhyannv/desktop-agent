// Package agent 实现桌面端 AI 编程代理的核心循环。
//
// 包内文件（读代码顺序）：
//   - turn.go           回合生命周期：准备 → LLM/工具循环 → 收尾落盘（读代码先读这里）
//   - turn_state.go     回合内可变状态、工具卡配对与取消上报
//   - turn_recovery.go  LLM 错误恢复、上下文压缩与请求消息构造
//   - agent.go          Agent 结构、依赖装配、消息历史并发访问与状态常量
//   - agent_context.go  配置热切换、系统提示上下文、回合 ctx 与记忆提取门控
//   - events.go         前后端事件协议与派发
//   - todo.go           回合末未完成 todo 的收尾提醒
//   - agent_tools.go    工具分派、工具池组装与 todo_write 绑定
//   - agent_llm.go      LLM 调用与流式输出（重试、流式降级、事件定稿）
//   - system_prompt.go  系统提示组装（技能/工具/MCP/工作区上下文）
//   - context_usage.go  上下文占用快照（token 估算，设置页展示）
//   - subagent.go       子代理 spawn：RunID 隔离、事件桥接（task 工具的后端）
//   - session.go        会话持久化：.sessions/<id>/session.json 唯一权威快照
//
// 相邻领域（各自独立包，语言统一）：
//   - backend/compact   压缩流水线 L1-L4（纯函数）
//   - backend/recovery  LLM 错误恢复：请求重试与降级链
//   - backend/cron      定时任务领域：调度域 + 执行域（Runner 端口注入）
//
// Agent 核心循环
// 工具在回合内同步执行，一切围绕单回合完成任务目标。
//
// 并发模型：
//   - mu 保护 messages/sessionTurns：回合 goroutine 写、UI 线程读（LastAssistantText 等）
//   - cfgMu 保护模型/客户端/sysCtx 等配置态（ApplyConfig 热切换 vs 回合内读取）
//   - recoveryState 自带互斥锁，跨 goroutine 读写安全
//   - turnActive 标记回合进行中：会话切换在回合进行中拒绝，避免历史串会话
package agent

import (
	"context"
	"desktop-agent/backend/config"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/mcp"
	"desktop-agent/backend/memory"
	"desktop-agent/backend/plan"
	"desktop-agent/backend/recovery"
	"desktop-agent/backend/session"
	"desktop-agent/backend/skill"
	"desktop-agent/backend/tools"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
)

// Params 是创建 Agent 的全部依赖（组装根 backend.Setup 构造）。
// 显式列出依赖而不是无限增长的参数列表，接线关系一目了然。
type Params struct {
	Cfg      *config.Config       // 配置中心（模型热切换、工具/技能开关来源）
	Tools    *tools.ToolRegistry  // 主代理工具注册表
	Hooks    *hooks.HookSystem    // Hook 系统（权限、日志等）
	Catalog  *skill.SkillCatalog  // 技能目录
	Memory   *memory.MemorySystem // 记忆系统
	WorkDir  string               // 当前工作区（文件工具根）
	DataDir  string               // 用户级数据根（transcripts/sessions 等）
	MCP      *mcp.MCPManager      // MCP 管理器
	Todos    *plan.Store          // 本 Agent 的计划存储（主代理与 cron 子代理各持一份，避免串会话）
	Sessions *session.Store       // 会话存储（跨 Agent 共享：index.json 互斥）

	// 固定会话绑定（cron 等场景）：非空时代理启动即切换/创建该 ID 的会话，
	// 而不是恢复最近会话；SessionTitle 为会话索引中的标题（空则用 ID）。
	SessionID    string
	SessionTitle string

	// DisableMemoryExtraction 关闭回合末记忆提取（cron 等重复 prompt 场景置 true）。
	// 用 Disable 语义让零值保持「启用」，避免现有调用方忘设字段而静默关掉记忆。
	DisableMemoryExtraction bool
}

// Agent 封装 LLM 客户端、工具注册表、Hook 系统、对话历史与各协作子系统，
// 提供工具调用循环的核心逻辑。
type Agent struct {
	client                openai.Client                            // LLM 客户端（当前选中模型的生效连接参数）
	model                 string                                   // 当前选中模型名
	turnModel             string                                   // 本回合绑定的模型名（仅回合 goroutine 读写）
	turnClient            openai.Client                            // 本回合绑定的客户端，与 turnModel 成对解析
	tools                 *tools.ToolRegistry                      // 主代理工具注册表
	subTools              *tools.ToolRegistry                      // 子代理工具注册表
	hooks                 *hooks.HookSystem                        // Hook 系统
	catalog               *skill.SkillCatalog                      // 技能目录
	memory                *memory.MemorySystem                     // 记忆系统
	messages              []openai.ChatCompletionMessageParamUnion // 对话历史（不含 system 消息；mu 保护）
	sessionTurns          []session.TurnSummary                    // 已持久化的回合摘要（时间正序；mu 保护）
	sessions              *session.Store                           // 会话存储（快照/索引 IO + 跨 Agent 互斥）
	roundsSinceTodo       atomic.Int32                             // 距上次 todo 更新的轮数（nag 计数器；并发防御用原子操作）
	transcriptDir         string                                   // transcript 保存目录
	toolResultsDir        string                                   // 大工具结果持久化目录
	sessionID             string                                   // 当前会话 ID（仅回合/会话切换路径写）
	turnSteps             []session.TurnStep                       // 当前回合的工具步骤（仅回合 goroutine 读写；saveSession 落档）
	sysCtx                map[string]any                           // 系统提示上下文（cfgMu 保护）
	recoveryState         *recovery.State                          // 错误恢复状态（自带互斥锁）
	mcpManager            *mcp.MCPManager                          // MCP 管理器
	cfg                   *config.Config                           // 配置中心
	workDir               string                                   // 工作区根（文件工具/系统提示/hooks 的统一来源）
	onEvent               func(AgentEvent)                         // 事件回调（UI 实时展示用；nil 不通知）
	onEventMu             sync.Mutex                               // onEvent 读写锁（跨 goroutine Emit）
	cfgMu                 sync.Mutex                               // 配置热更新锁（client/model/sysCtx 等）
	mu                    sync.RWMutex                             // messages/sessionTurns 读写锁
	turnActive            atomic.Bool                              // 回合进行中标记（会话切换守卫）
	compacting            atomic.Bool                              // 上下文压缩进行中标志（ContextUsage 快照读取）
	streamDisabled        atomic.Bool                              // 端点不支持流式：首次失败后置位，后续直接走非流式
	memExtractTurns       int                                      // 记忆提取倒计时（每 N 回合提取一次，控制 LLM 成本）
	memExtractionDisabled bool                                     // 构造期决定，之后只读；零值保持启用（测试 helper 直接构造 Agent）
	turnCtxMu             sync.RWMutex                             // turnCtx 读写锁：读者须与写侧（Run）不同 goroutine 时仍安全
	turnCtx               context.Context                          // 当前回合 ctx：子代理/压缩等辅助 LLM 调用经它响应 Stop（Run 开始时设置、结束时复位 nil）
	todos                 *plan.Store                              // 本 Agent 的 todo 计划（会话切换时由历史摘要恢复）
	turnNotices           []string                                 // 当前回合产生的系统提示行（仅回合 goroutine 读写）
	lastTurnMu            sync.RWMutex                             // 本回合结局快照：回合 goroutine 写，cron 执行器读
	lastTurn              lastTurnOutcome                          // 与是否落档无关（blocked 不落档也要能被读到）
}

// auxCtx 返回辅助 LLM 调用（子代理/压缩摘要）应使用的 ctx：
// 回合内为回合 ctx（响应 Stop），回合外回退 Background。
// 当前读者（compact/subagent）均在回合 goroutine 内同步执行，与写侧天然
// 串行；加锁是防御性设计——读者一旦移出回合 goroutine 也免于竞争。
func (a *Agent) auxCtx() context.Context {
	a.turnCtxMu.RLock()
	ctx := a.turnCtx
	a.turnCtxMu.RUnlock()
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

// memExtractIntervalTurns 是记忆提取的最小回合间隔。
// 记忆提取每回合同步调用一次 LLM，成本与延迟不可忽视，按间隔门控。
const memExtractIntervalTurns = 3

// 工具步骤 / 事件状态口径：ToolEnd 事件与前端工具卡共用这一组字符串。
// tools.ToolStatusSuccess 的字面值是 "success"，落到事件里叫 "completed"，
// 两者不是同一个概念，别合并成一套常量。
const (
	toolEndCompleted = "completed"
	toolEndError     = "error"
	toolEndDenied    = "denied"
	toolEndCancelled = "cancelled"
)

// 回合结束状态口径：写入 sessionTurns.Result，cron 包按字符串分类归档。
// blocked 是提交被拦截的第五态，RunResult 的旧注释里曾漏掉它。
// agent 与 cron 互不 import，故各自定义同名常量，字面值必须保持一致。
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

// NewAgent 根据依赖参数创建 Agent。
// workDir 是当前工作区（子代理文件工具的根）；dataDir 是用户级数据根。
func NewAgent(p Params) *Agent {
	llm := p.Cfg.LLMInfo()

	a := &Agent{
		client:                NewLLMClient(llm.BaseURL, llm.APIKey),
		model:                 llm.Model,
		hooks:                 p.Hooks,
		catalog:               p.Catalog,
		memory:                p.Memory,
		todos:                 p.Todos,
		sessions:              p.Sessions,
		transcriptDir:         fmt.Sprintf("%s/.transcripts", p.DataDir),
		toolResultsDir:        fmt.Sprintf("%s/.tool-results", p.DataDir),
		recoveryState:         &recovery.State{},
		mcpManager:            p.MCP,
		cfg:                   p.Cfg,
		workDir:               p.WorkDir,
		memExtractTurns:       1, // 首个回合结束即提取一次记忆
		memExtractionDisabled: p.DisableMemoryExtraction,
	}
	// 每个 Agent 克隆共享工具集，并覆盖 todo_write 为本 Agent 的存储：
	// 分发层不再需要按工具名特判。
	a.tools = bindAgentTools(p.Tools, a.todos, func() {
		a.roundsSinceTodo.Store(0)
	})

	// 子代理工具注册表：与主对话共用同一份基线清单，
	// 不含 task/todo_write（禁止递归）。
	a.subTools = tools.NewToolRegistry()
	tools.RegisterWorkspaceTools(a.subTools, p.WorkDir)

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

	a.cfgMu.Lock()
	a.sysCtx = a.updateContext()
	a.cfgMu.Unlock()

	return a
}

// ── 消息历史并发安全访问 ────────────────────────────────────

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

func (a *Agent) Messages() []openai.ChatCompletionMessageParamUnion {
	return a.msgsSnapshot()
}
