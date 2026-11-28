// Package agent 实现桌面端 AI 编程代理的核心循环。
//
// 包内文件（读代码顺序）：
//   - agent.go         本文件：Agent 结构与核心循环、工具分派、事件发射、
//     记忆提取门控（AgentEvent 单通道协议的发射侧）
//   - system_prompt.go 系统提示组装（技能/工具/MCP/工作区上下文）
//   - context_usage.go 上下文占用快照（token 估算，设置页展示）
//   - subagent.go      子代理 spawn：RunID 隔离、事件桥接（task 工具的后端）
//   - session.go       会话持久化：.sessions/<id>/session.json 唯一权威快照
//
// 相邻领域（各自独立包，语言统一）：
//   - backend/compact   压缩流水线 L1-L4（纯函数）
//   - backend/recovery  LLM 错误恢复：请求重试与降级链
//   - backend/cron      定时任务领域：调度域 + 执行域（Runner 端口注入）
//
// Agent 核心循环
// 字段：mcpManager（MCP）。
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
	"desktop-agent/backend/compact"
	"desktop-agent/backend/config"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/mcp"
	"desktop-agent/backend/memory"
	"desktop-agent/backend/recovery"
	"desktop-agent/backend/session"
	"desktop-agent/backend/skill"
	"desktop-agent/backend/textutil"
	"desktop-agent/backend/tools"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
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
	Todos    *tools.TodoStore     // 本 Agent 的计划存储（主代理与 cron 子代理各持一份，避免串会话）
	Sessions *session.Store       // 会话存储（跨 Agent 共享：index.json 互斥）

	// 固定会话绑定（cron 等场景）：非空时代理启动即切换/创建该 ID 的会话，
	// 而不是恢复最近会话；SessionTitle 为会话索引中的标题（空则用 ID）。
	SessionID    string
	SessionTitle string
}

// Agent 封装 LLM 客户端、工具注册表、Hook 系统、对话历史与各协作子系统，
// 提供工具调用循环的核心逻辑。
type Agent struct {
	client          openai.Client                            // LLM 客户端（当前选中模型的生效连接参数）
	model           string                                   // 当前选中模型名
	turnModel       string                                   // 本回合绑定的模型名（仅回合 goroutine 读写）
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
	transcriptDir   string                                   // transcript 保存目录
	toolResultsDir  string                                   // 大工具结果持久化目录
	sessionID       string                                   // 当前会话 ID（仅回合/会话切换路径写）
	turnSteps       []session.TurnStep                       // 当前回合的工具步骤（仅回合 goroutine 读写；saveSession 落档）
	sysCtx          map[string]any                           // 系统提示上下文（cfgMu 保护）
	recoveryState   *recovery.State                          // 错误恢复状态（自带互斥锁）
	mcpManager      *mcp.MCPManager                          // MCP 管理器
	cfg             *config.Config                           // 配置中心
	onEvent         func(AgentEvent)                         // 事件回调（UI 实时展示用；nil 不通知）
	onEventMu       sync.Mutex                               // onEvent 读写锁（跨 goroutine Emit）
	cfgMu           sync.Mutex                               // 配置热更新锁（client/model/sysCtx 等）
	mu              sync.RWMutex                             // messages/sessionTurns 读写锁
	turnActive      atomic.Bool                              // 回合进行中标记（会话切换守卫）
	compacting      atomic.Bool                              // 上下文压缩进行中标志（ContextUsage 快照读取）
	streamDisabled  atomic.Bool                              // 端点不支持流式：首次失败后置位，后续直接走非流式
	memExtractTurns int                                      // 记忆提取倒计时（每 N 回合提取一次，控制 LLM 成本）
	turnCtxMu       sync.RWMutex                             // turnCtx 读写锁：读者须与写侧（Run）不同 goroutine 时仍安全
	turnCtx         context.Context                          // 当前回合 ctx：子代理/压缩等辅助 LLM 调用经它响应 Stop（Run 开始时设置、结束时复位 nil）
	todos           *tools.TodoStore                         // 本 Agent 的 todo 计划（会话切换时由历史摘要恢复）
	turnNotices     []string                                 // 当前回合产生的系统提示行（仅回合 goroutine 读写）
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

// memExtractDisabled 关闭回合末记忆提取的门控值：
// maybeExtractMemories 每回合对 memExtractTurns 倒数，
// 设为不可达大数使倒数门控永不触底，即禁用记忆提取。
const memExtractDisabled = 1 << 30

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
		client:          NewLLMClient(llm.BaseURL, llm.APIKey),
		model:           llm.Model,
		hooks:           p.Hooks,
		catalog:         p.Catalog,
		memory:          p.Memory,
		todos:           p.Todos,
		sessions:        p.Sessions,
		transcriptDir:   fmt.Sprintf("%s/.transcripts", p.DataDir),
		toolResultsDir:  fmt.Sprintf("%s/.tool-results", p.DataDir),
		recoveryState:   &recovery.State{},
		mcpManager:      p.MCP,
		cfg:             p.Cfg,
		memExtractTurns: 1, // 首个回合结束即提取一次记忆
	}
	if a.todos == nil {
		a.todos = tools.NewTodoStore() // cron 子代理等未显式注入时独立持有
	}
	// 每个 Agent 克隆共享工具集，并覆盖 todo_write 为本 Agent 的存储：
	// 分发层不再需要按工具名特判。
	a.tools = bindAgentTools(p.Tools, a.todos, func() {
		a.roundsSinceTodo.Store(0)
	})
	if a.sessions == nil {
		a.sessions = session.NewStore(fmt.Sprintf("%s/.sessions", p.DataDir))
	}

	// 构建子代理工具注册表
	a.subTools = tools.NewToolRegistry()
	a.subTools.Register(tools.NewBashTool())
	a.subTools.Register(tools.NewReadFileTool(p.WorkDir))
	a.subTools.Register(tools.NewWriteFileTool(p.WorkDir))
	a.subTools.Register(tools.NewEditFileTool(p.WorkDir))
	a.subTools.Register(tools.NewGlobTool(p.WorkDir))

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
		// 恢复跨重启的会话历史（agent 上下文 + UI 回合摘要；多会话存储）
		a.initSessions()
	}

	// 初始化系统提示上下文
	a.cfgMu.Lock()
	a.sysCtx = a.updateContext()
	a.cfgMu.Unlock()

	return a
}

// ── 消息历史并发安全访问 ────────────────────────────────────

// msgsAppend 追加消息到对话历史（mu 写锁内）。
func (a *Agent) msgsAppend(msgs ...openai.ChatCompletionMessageParamUnion) {
	a.mu.Lock()
	a.messages = append(a.messages, msgs...)
	a.mu.Unlock()
}

// msgsReplace 整体替换对话历史（mu 写锁内）。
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

// turnsAppend 追加一条回合摘要（mu 写锁内）。
func (a *Agent) turnsAppend(t session.TurnSummary) {
	a.mu.Lock()
	a.sessionTurns = append(a.sessionTurns, t)
	a.mu.Unlock()
}

// turnsSnapshot 返回回合摘要副本（mu 读锁内）。
func (a *Agent) turnsSnapshot() []session.TurnSummary {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]session.TurnSummary, len(a.sessionTurns))
	copy(out, a.sessionTurns)
	return out
}

// Messages 返回当前对话历史的副本。
func (a *Agent) Messages() []openai.ChatCompletionMessageParamUnion {
	return a.msgsSnapshot()
}

// AgentEvent 是前后端交互的统一事件协议：回合的全部阶段、步骤和细节
// 都通过这一条通道流向 UI（对话流内就地展示：回合卡片 / 系统提示行）。
type AgentEvent struct {
	Kind   AgentEventKind // 事件类型
	Tool   string         // 相关工具/对象名（工具事件为工具名；cron 事件为任务 ID）
	Text   string         // 人类可读描述（输入内容/结果预览/错误信息等；cron_end 为最终回复或错误原因）
	Detail string         // 补充细节（参数预览/统计信息等，可为空；cron_end 为运行时长）
	Status string         // 状态标记：tool_end 的 completed | denied | error | cancelled；
	//                cron_end 的 completed | failed | timeout | cancelled | skipped；
	//                其余事件为空
	StreamID string // 流式输出标识：一次 LLM 输出尝试一个 ID（重试必换），前端据此丢弃失败轮的半截文本
	// RunID 是子代理运行标识：spawnSubagent 每次启动分配一个，sub_* 事件携带，
	// 前端据此把子步骤归到触发它的 task 工具卡下（同一回合可多次 task，互不串号）。
	RunID string
}

// streamSeq 为每次 LLM 输出尝试分配全局唯一 ID。
// 只用于事件分组，不参与业务逻辑；重试时换新 ID 是前端回滚预览的依据。
var streamSeq atomic.Uint64

// AgentEventKind 枚举事件类型。
type AgentEventKind string

const (
	EventTurnStart    AgentEventKind = "turn_start"     // 回合开始（用户输入）
	EventToolStart    AgentEventKind = "tool_start"     // 工具调用开始
	EventToolEnd      AgentEventKind = "tool_end"       // 工具调用结束
	EventError        AgentEventKind = "error"          // LLM/回合错误
	EventTurnEnd      AgentEventKind = "turn_end"       // 回合结束（含错误终止）
	EventCronFire     AgentEventKind = "cron_fire"      // 定时任务触发（独立会话执行开始；Tool=任务 ID，Text=prompt 预览）
	EventCronEnd      AgentEventKind = "cron_end"       // 定时任务运行结束（Tool=任务 ID，Status=结束状态，Text=最终回复或错误原因，Detail=运行时长）
	EventCompactStart AgentEventKind = "compact_start"  // 上下文压缩开始（自动压缩或 compact 工具）
	EventCompactEnd   AgentEventKind = "compact_end"    // 上下文压缩结束
	EventMemoryStart  AgentEventKind = "memory_start"   // 回合末记忆提取开始（LLM 调用）
	EventMemoryEnd    AgentEventKind = "memory_end"     // 记忆提取与合并结束
	EventTextDelta    AgentEventKind = "text_delta"     // 流式文本增量（StreamID 标识一次 LLM 输出尝试）
	EventTextCommit   AgentEventKind = "text_commit"    // 一次 LLM 输出的完整文本定稿（Text 为全文）
	EventTurnCancel   AgentEventKind = "turn_cancel"    // 用户主动中断回合（语义上不是失败）
	EventSubStart     AgentEventKind = "sub_start"      // 子代理开始（RunID；Text=任务描述）
	EventSubTurn      AgentEventKind = "sub_turn"       // 子代理一轮 LLM 结束（RunID；Text=本轮摘要；Detail=轮次）
	EventSubToolStart AgentEventKind = "sub_tool_start" // 子代理工具开始（RunID；Tool=工具名；Detail=参数预览）
	EventSubToolEnd   AgentEventKind = "sub_tool_end"   // 子代理工具结束（RunID；Tool=工具名；Status；Text=输出预览）
	EventSubEnd       AgentEventKind = "sub_end"        // 子代理结束（RunID；Status=completed|error|max_turns|cancelled；Text=结果摘要）
)

// subRunSeq 为每次子代理运行分配全局唯一 ID（仅用于事件分组，不参与业务逻辑）。
var subRunSeq atomic.Uint64

// SetOnEvent 注册事件回调（nil 清除）。回调在产生事件的 goroutine 中调用。
func (a *Agent) SetOnEvent(fn func(AgentEvent)) {
	a.onEventMu.Lock()
	a.onEvent = fn
	a.onEventMu.Unlock()
}

// Emit 派发一个事件；未注册回调时为空操作。可从任意 goroutine 安全调用。
func (a *Agent) Emit(ev AgentEvent) {
	a.onEventMu.Lock()
	fn := a.onEvent
	a.onEventMu.Unlock()
	if fn != nil {
		fn(ev)
	}
}

// maxTodoFinishNags 是「回合末仍有未完成 todo」时最多强制模型继续的轮数。
// todo 设计为回合内完成：模型给出最终文本但 todo 未收尾时注入提醒要求继续，
// 超过上限则放行，防止模型反复无视提醒导致回合无法结束。
const maxTodoFinishNags = 3

// turnState 是单回合内 Run 与其拆分方法共享的可变状态。
// 除 roundsSinceTodo（原子操作，并发防御）外，
// 全部字段仅回合 goroutine 读写，无需加锁。
type turnState struct {
	status          string // 回合结束状态（done/error/cancelled/max_tokens）
	errText         string // 错误文本（成功为空）
	reactiveRetries int    // prompt 超长应急压缩已重试次数（上限 maxReactiveRetries）
	cancelReported  bool   // EventTurnCancel 是否已上报（取消检查点多个，事件只发一次）
	pendingTool     string // 已发 ToolStart 但尚未发 ToolEnd 的工具名
	pendingDetail   string // 该工具的参数预览（落档回合步骤用）
	todoFinishNags  int    // 回合末因 todo 未完成而强制继续的次数（上限 maxTodoFinishNags）
}

// Run 执行 agent 循环。
// system 消息从 assembleSystemPrompt(sysCtx) 获取。
func (a *Agent) Run(ctx context.Context, userInput string) {
	// 回合进行中标记：会话切换/删除在此期间拒绝
	a.turnActive.Store(true)
	defer a.turnActive.Store(false)

	// 回合级展示状态（仅本 goroutine 读写）：工具步骤与系统提示行在
	// saveSession 时落入回合摘要，供重启/切换会话后原样恢复。
	a.turnSteps = nil
	a.turnNotices = nil
	st := &turnState{status: "done"}

	a.Emit(AgentEvent{Kind: EventTurnStart, Text: userInput})
	defer a.Emit(AgentEvent{Kind: EventTurnEnd})
	// 中断可能落在 assistant(tool_use) 与 tool results 之间，
	// 收尾时移除悬挂的 tool_use，避免下一回合被 API 拒绝；
	// 随后持久化会话（跨重启恢复）。
	defer func() {
		a.endTool(st, "cancelled", "回合中断，工具未执行完")
		if ctx.Err() != nil {
			st.status = "cancelled"
		}
		a.msgsReplace(trimDanglingToolUse(a.msgsSnapshot()))
		// 提交时被拦截的输入不入历史、不落盘：回合当作不存在
		if st.status != "blocked" {
			a.saveSession(userInput, st.status, st.errText)
		}
	}()
	if reason := a.hooks.TriggerUserPromptSubmit(userInput); reason != "" {
		// 敏感词等提交时拦截：输入不发给模型，拦截原因以错误事件展示
		slog.Warn("turn: prompt blocked", "reason", reason)
		st.status = "blocked"
		st.errText = reason
		a.Emit(AgentEvent{Kind: EventError, Text: reason})
		return
	}
	a.msgsAppend(openai.UserMessage(userInput))
	a.persistTurnInput()

	// 回合起点绑定本次使用的模型与客户端：整个回合固定不变。
	// 用户在回合进行中切换模型（可能同时换供应商地址/密钥）只影响下一回合，
	// 不会出现「新客户端 + 旧模型名」的错配请求。
	llm := a.cfg.LLMInfo()
	// 未配置模型：直接失败返回。空地址会让客户端静默打到
	// api.openai.com 默认端点，白等连接超时才报英文网络错误。
	if llm.Model == "" {
		slog.Warn("turn: no model configured")
		a.failTurn(st, "尚未配置模型，请在设置页添加")
		return
	}
	a.turnModel = llm.Model
	a.turnClient = NewLLMClient(llm.BaseURL, llm.APIKey)
	defer func() {
		var empty openai.Client
		a.turnModel, a.turnClient = "", empty
	}()
	// 复位回合级恢复标志：升级/续写/应急裁剪均为回合内手段，不跨回合泄漏。
	a.recoveryState.ResetTurnScopes()
	a.setTurnCtx(ctx)
	defer a.resetTurnCtx()

	// 记忆选取按本回合用户输入计算一次，注入位置每轮动态定位
	// （压缩流水线可能移动历史，固定索引会错位）。
	memoriesContent := a.memory.LoadMemories(ctx, a.msgsSnapshot())

	// 唯一 prompt 来源 = assembleSystemPrompt(sysCtx)
	system := a.systemPrompt()

	// 组装动态工具池（builtin + MCP）
	toolDefs, mcpHandlers := a.assembleToolPool()

	for {
		if a.cancelled(st, ctx) {
			return
		}

		// nag reminder
		if a.roundsSinceTodo.Load() >= 3 {
			a.msgsAppend(openai.UserMessage(
				"<reminder>Update your todos.</reminder>"))
			a.roundsSinceTodo.Store(0)
		}

		// 压缩前快照（记忆提取的输入，必须先于流水线复制）
		msgs := a.msgsSnapshot()
		preCompress := make([]openai.ChatCompletionMessageParamUnion, len(msgs))
		copy(preCompress, msgs)
		// 压缩流水线
		msgs = a.compressPipeline(msgs)

		resp, err := a.callLLM(ctx, system, buildRequestMessages(msgs, memoriesContent), toolDefs)
		if err != nil {
			if a.handleLLMError(ctx, st, err) {
				return
			}
			continue
		}
		st.reactiveRetries = 0

		// 空 choices 防御：部分 OpenAI 兼容端点会返回 200 + 空 choices，
		// 直接索引 [0] 会在回合 goroutine 里 panic 拖垮整个进程
		if len(resp.Choices) == 0 {
			errText := "LLM 返回空 choices（异常响应）"
			slog.Warn(errText)
			a.failTurn(st, errText)
			return
		}

		msg := resp.Choices[0].Message
		finishReason := resp.Choices[0].FinishReason

		// max_tokens 撞顶处理
		if finishReason == "length" {
			if a.handleLengthFinish(st, &msg) {
				return
			}
			continue
		}

		// 正常完成：append assistant 响应
		if msg.Content != "" || len(msg.ToolCalls) > 0 {
			a.msgsAppend(msg.ToParam())
		}

		if len(msg.ToolCalls) == 0 {
			// todo 按回合内完成约束：模型给出最终文本但仍有未完成项时，
			// 注入提醒要求继续收尾；上限到达则放行，避免无视提醒时死循环。
			if reminder := unfinishedTodoReminder(a, st); reminder != "" {
				st.todoFinishNags++
				a.msgsAppend(openai.UserMessage(reminder))
				a.turnNotices = append(a.turnNotices, "待办未完成，已提醒继续")
				continue
			}
			// 回合末 —— 从压缩前快照提取记忆（按间隔门控，控制 LLM 成本）
			a.maybeExtractMemories(ctx, preCompress)
			// 更新 sysCtx
			a.setSysCtx()
			// 回合正常结束的审计锚点（工具调用数）
			toolCount := 0
			for _, m := range a.msgsSnapshot() {
				if m.OfTool != nil {
					toolCount++
				}
			}
			slog.Info("turn: end", "toolCalls", toolCount)
			return
		}

		a.roundsSinceTodo.Add(1)

		results, interrupted := a.dispatchToolCalls(ctx, st, msg, mcpHandlers)
		if interrupted {
			return
		}

		a.msgsAppend(results...)
	}
}

// persistTurnInput 在回合开始把输入消息先行落盘（纯消息快照，不含回合
// 摘要）：入史并持久化后才算完成 ack——此后无论回合失败、取消还是进程
// 崩溃，用户输入都可恢复；崩溃窗口从「整个回合」收敛到 append 与本次
// 落盘之间的毫秒级。
func (a *Agent) persistTurnInput() {
	if err := a.sessions.Save(a.currentSessionID(), a.msgsSnapshot(), a.turnsSnapshot()); err != nil {
		slog.Warn("session: persist failed", "err", err)
	}
}

// setTurnCtx 暴露回合 ctx 给子代理/压缩/记忆等辅助 LLM 调用，
// Stop 即全线中止；resetTurnCtx 在回合结束复位 nil：回合外调用
// auxCtx 回退 Background，否则残留读者会继承已取消的 ctx
// （调用瞬间失败且难排查）。
func (a *Agent) setTurnCtx(ctx context.Context) {
	a.turnCtxMu.Lock()
	a.turnCtx = ctx
	a.turnCtxMu.Unlock()
}

func (a *Agent) resetTurnCtx() {
	a.turnCtxMu.Lock()
	a.turnCtx = nil
	a.turnCtxMu.Unlock()
}

// handleLLMError 处理一次 LLM 调用失败。
// 用户取消优先于错误上报：Stop 落在 LLM 流式调用期间时 withRetry
// 透传 ctx.Err()，走 cancelled() 让取消事件（EventTurnCancel）照常
// 发出——直接 return 会既不取消也不报错，前端把回合渲染成「完成」
// 并借用上一回合的文本。
// 其余错误按超长恢复阶梯重试或按错误终止回合。
// 返回 true 表示回合已终止（调用方立即返回），false 表示已安排重试。
func (a *Agent) handleLLMError(ctx context.Context, st *turnState, err error) bool {
	if a.cancelled(st, ctx) {
		return true
	}
	switch a.recoverFromPromptTooLong(err, st) {
	case outcomeRecovered:
		return false
	case outcomeExhausted:
		a.terminateTooLong(st, err)
		return true
	}
	slog.Warn("turn: LLM call failed", "err", err)
	a.failTurn(st, textutil.TruncateStr(err.Error(), 200))
	return true
}

// startTool 登记一个工具步骤的开始：发出 ToolStart 事件、
// 挂起 pending 状态（等 endTool 收敛）并记录参数日志。
func (a *Agent) startTool(st *turnState, name, args string) {
	a.Emit(AgentEvent{Kind: EventToolStart, Tool: name,
		Detail: textutil.TruncateStr(args, 160)})
	st.pendingTool, st.pendingDetail = name, textutil.TruncateStr(args, 160)
	printToolArgs(args)
}

// endTool 收敛当前工具步骤：发出配对的 ToolEnd 事件并把步骤落档回合摘要。
// pendingTool 记录「已发 ToolStart 但尚未发 ToolEnd」的工具，任何
// 分支（参数解析失败、权限拒绝、取消、回合提前结束）都必须配对收敛，
// 否则前端工具活动卡会永久停在「运行中」。
func (a *Agent) endTool(st *turnState, status, text string) {
	if st.pendingTool == "" {
		return
	}
	name, detail := st.pendingTool, st.pendingDetail
	st.pendingTool, st.pendingDetail = "", ""
	a.Emit(AgentEvent{Kind: EventToolEnd, Tool: name, Status: status, Text: text})
	a.turnSteps = append(a.turnSteps, session.TurnStep{
		Action: name, Detail: detail, Output: text, Status: status,
	})
}

// cancelled 检查用户主动中断并上报：中断是正常操作，UI 渲染为中性
// 「已停止」而非红色失败。多个检查点调用，取消事件只上报一次。
// 返回 true 表示回合已被中断，调用方应立即终止。
func (a *Agent) cancelled(st *turnState, ctx context.Context) bool {
	if ctx.Err() == nil {
		return false
	}
	if !st.cancelReported {
		st.cancelReported = true
		a.Emit(AgentEvent{Kind: EventTurnCancel, Text: "回合已被用户中断"})
	}
	return true
}

// compressPipeline 依次执行 L3→L1→L2 三层压缩，仍超限则触发 L4 完整摘要
// （经 emitCompactEvents 维护压缩事件对与回合摘要提示行）。
// 返回压缩后可直接用于本轮请求的历史快照。
func (a *Agent) compressPipeline(msgs []openai.ChatCompletionMessageParamUnion) []openai.ChatCompletionMessageParamUnion {
	msgs = compact.ToolResultBudget(a.toolResultsDir, msgs, compact.BudgetMaxBytes)
	msgs = compact.Snip(msgs, compact.MaxMessages)
	msgs = compact.Micro(msgs)
	if compact.EstimateSize(msgs) > compact.ContextLimit {
		slog.Info("compact: auto compact triggered")
		a.emitCompactEvents(func() []openai.ChatCompletionMessageParamUnion {
			client, model := a.llmSnapshot()
			return compact.CompactHistory(a.auxCtx(), client, model, a.transcriptDir, msgs, reasoningSuppressOpts()...)
		})
		return a.msgsSnapshot()
	}
	a.msgsReplace(msgs)
	return msgs
}

// buildRequestMessages 构造本轮请求消息：把记忆内容注入到最后一条
// user 消息。注入位置每轮动态定位（压缩流水线可能移动历史，
// 固定索引会错位）；无记忆时原样返回。
func buildRequestMessages(msgs []openai.ChatCompletionMessageParamUnion, memoriesContent string) []openai.ChatCompletionMessageParamUnion {
	if memoriesContent == "" {
		return msgs
	}
	requestMessages := make([]openai.ChatCompletionMessageParamUnion, len(msgs))
	copy(requestMessages, msgs)
	for i := len(requestMessages) - 1; i >= 0; i-- {
		m := requestMessages[i]
		if m.OfUser != nil && m.OfUser.Content.OfString.Valid() {
			orig := m.OfUser.Content.OfString.Value
			requestMessages[i] = openai.UserMessage(memoriesContent + "\n\n" + orig)
			break
		}
	}
	return requestMessages
}

// promptTooLongOutcome 是 prompt 超长错误的处理结果。
type promptTooLongOutcome int

const (
	outcomeNotTooLong promptTooLongOutcome = iota // 非超长错误：按普通错误终止
	outcomeRecovered                              // 已恢复：原请求重试
	outcomeExhausted                              // 恢复手段耗尽：按截断终止口径落档
)

// recoverFromPromptTooLong 处理 LLM 调用报 prompt 超长时的恢复阶梯：
// 第一级 reactiveCompact（LLM 摘要式应急压缩，限 compact.MaxReactiveRetries 次），
// 第二级 reactiveTailTrim（尾部裁剪，每回合至多一次），两级都经
// emitCompactEvents 维护压缩事件对与回合摘要提示行。
// 恢复成功后调用方以原请求重试。
func (a *Agent) recoverFromPromptTooLong(err error, st *turnState) promptTooLongOutcome {
	if !recovery.IsPromptTooLongErr(err) {
		return outcomeNotTooLong
	}
	if st.reactiveRetries < compact.MaxReactiveRetries {
		slog.Warn("compact: reactive compact triggered")
		a.emitCompactEvents(func() []openai.ChatCompletionMessageParamUnion {
			client, model := a.llmSnapshot()
			return compact.ReactiveCompact(a.auxCtx(), client, model, a.transcriptDir, a.msgsSnapshot(), reasoningSuppressOpts()...)
		})
		st.reactiveRetries++
		return outcomeRecovered
	}
	// reactiveTailTrim 作为最后手段
	if !a.recoveryState.HasAttemptedTailTrim() {
		a.msgsReplace(compact.ReactiveTailTrim(a.msgsSnapshot()))
		a.recoveryState.MarkTailTrimAttempted()
		return outcomeRecovered
	}
	return outcomeExhausted
}

// handleLengthFinish 处理 finish_reason=length 的输出截断：
// 首次撞顶升级 max_tokens 后原请求重试（不 append 截断输出）；
// 升级后仍截断则只保留可续写文本并注入续写提示继续（受 maxRecoveryRetries
// 限次）；续写额度耗尽按 max_tokens 口径终止。
// 返回 true 表示回合已终止（调用方立即返回），false 表示已安排重试。
func (a *Agent) handleLengthFinish(st *turnState, msg *openai.ChatCompletionMessage) bool {
	// 首次升级：不 append 截断输出，同请求重试
	if !a.recoveryState.HasEscalated() {
		a.recoveryState.SetEscalated()
		slog.Warn("max_tokens: escalating", "from", recovery.DefaultMaxTokens, "to", recovery.EscalatedMaxTokens)
		return false
	}
	// 64K 仍截断：截断输出含 tool_calls 时不能 append 原消息——
	// 紧随其后的 continuation prompt 是 user 消息，协议要求带 tool_calls
	// 的 assistant 后必须紧跟全部 tool result，孤儿 tool_use 会被 API
	// 拒绝且坏历史被持久化。只保留可续写的文本部分；tool_calls 参数
	// 已被截断损坏，直接丢弃。
	if msg.Content != "" {
		a.msgsAppend(openai.AssistantMessage(msg.Content))
	}
	if a.recoveryState.RecoveryCount() < recovery.MaxRecoveryRetries {
		a.msgsAppend(openai.UserMessage(recovery.ContinuationPrompt))
		a.recoveryState.IncrRecoveryCount()
		slog.Warn("max_tokens: continuation", "attempt", a.recoveryState.RecoveryCount(), "limit", recovery.MaxRecoveryRetries)
		return false
	}
	slog.Warn("max_tokens: recovery limit reached")
	// 恢复重试耗尽也是截断终止：置位结束状态，
	// 否则回合摘要以 done 收尾并携带半截文本
	st.status = "max_tokens"
	st.errText = "max_tokens: recovery limit reached"
	return true
}

// terminateTooLong 落档「压缩耗尽仍超长」的截断终止：
// 与 length 撞顶同为截断终止，按 max_tokens 口径落档并写入终止说明
// （压缩手段已全部尝试，对话无法继续）。
func (a *Agent) terminateTooLong(st *turnState, err error) {
	slog.Warn("turn: unrecoverable, still too long after compact")
	errText := textutil.TruncateStr(err.Error(), 200)
	a.Emit(AgentEvent{Kind: EventError, Text: errText})
	st.status = "max_tokens"
	st.errText = errText
	a.msgsAppend(openai.AssistantMessage(
		"[Error] Context too large, cannot continue."))
}

// failTurn 以错误终止回合：上报错误事件、置位错误结束状态，
// 并把错误文本以 assistant 消息写入历史（供下一回合上下文引用）。
func (a *Agent) failTurn(st *turnState, errText string) {
	a.Emit(AgentEvent{Kind: EventError, Text: errText})
	st.status = "error"
	st.errText = errText
	a.msgsAppend(openai.AssistantMessage("[Error] " + errText))
}

// dispatchToolCalls 执行一轮 assistant 响应中的全部工具调用，收集配对的
// tool result 消息。逐个分发：compact 特殊处理（只压缩在飞
// assistant(tool_calls) 之前的前缀并回接在飞消息，见 compactPrefix）、
// 参数解析失败回填、PreToolUse 钩子拒绝、工具同步执行（builtin / MCP，
// 见 runForegroundTool）。
// interrupted=true 表示用户在工具间隙中断：已收集的部分结果有意不入史，
// 调用方立即终止回合，悬挂 tool_use 由收尾 trimDanglingToolUse 清理。
func (a *Agent) dispatchToolCalls(ctx context.Context, st *turnState,
	msg openai.ChatCompletionMessage,
	mcpHandlers map[string]func(ctx context.Context, args map[string]any) string,
) (results []openai.ChatCompletionMessageParamUnion, interrupted bool) {
	for _, tc := range msg.ToolCalls {
		if tc.Type != "function" {
			// 非 function 类型无法执行：回填错误 result 保证协议配对，
			// 模型下轮自行纠正，而不是把孤儿 tool_use 留给 API 拒绝
			results = append(results, openai.ToolMessage(
				fmt.Sprintf("Error: unsupported tool_call type %q", tc.Type), tc.ID))
			continue
		}
		if a.cancelled(st, ctx) {
			return results, true
		}
		name := tc.Function.Name
		slog.Info("tool: call", "tool", name)

		a.startTool(st, name, tc.Function.Arguments)

		// compact 工具特殊处理：只压缩在飞 assistant(tool_calls) 之前的前缀
		// 并回接在飞消息（见 compactPrefix），使随后 append 的 tool result
		// 仍有配对的 tool_calls —— 下一轮请求协议合法，不会产生孤儿消息。
		// continue 而非 break：同批其余 tool_calls 继续执行并回填结果。
		if name == "compact" {
			a.emitCompactEvents(func() []openai.ChatCompletionMessageParamUnion {
				client, model := a.llmSnapshot()
				return compact.CompactPrefix(a.auxCtx(), client, model, a.transcriptDir, a.msgsSnapshot(), reasoningSuppressOpts()...)
			})
			results = append(results, openai.ToolMessage(
				"[Compacted. Conversation history has been summarized.]", tc.ID))
			a.endTool(st, "completed", "上下文已压缩")
			continue
		}

		var args map[string]any
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
			msgText := fmt.Sprintf("Error parsing arguments: %v", err)
			results = append(results, openai.ToolMessage(msgText, tc.ID))
			a.endTool(st, "error", msgText)
			continue
		}

		tcc := &hooks.ToolCallCtx{ID: tc.ID, Name: name, Input: args, Cwd: tools.GetCwd(), Ctx: ctx}
		if blocked := a.hooks.TriggerPreToolUse(tcc); blocked != "" {
			results = append(results, openai.ToolMessage(blocked, tc.ID))
			a.endTool(st, "denied", blocked)
			continue
		}

		// 工具在回合内同步执行：一切围绕单回合完成任务目标
		output, status := a.runForegroundTool(ctx, tcc, tc.Function.Arguments, args, mcpHandlers)
		// PostToolUse 观察者通知（日志/统计等，不改写输出）
		a.hooks.TriggerPostToolUse(tcc, output)
		// 超长输出即时落盘（与压缩 L3 同款）：历史里只留占位符引用 +
		// 2000 字符预览，模型可用文件工具按路径回读全文，不再截断丢弃
		output = compact.PersistLargeOutput(a.toolResultsDir, tc.ID, output)
		// 工具状态直达 tool_end 事件：失败不再伪装成 completed
		a.endTool(st, toolEventStatus(status), textutil.TruncateStr(output, 80))

		preview := output
		if len(preview) > 200 {
			preview = preview[:200]
		}
		slog.Info("tool: output", "tool", tcc.Name, "preview", preview)

		results = append(results, openai.ToolMessage(output, tc.ID))
	}
	return results, false
}

// runForegroundTool 同步执行单个工具调用：builtin 注册表 → MCP handler → Unknown。
// todo_write 已在 bindAgentTools 中绑定到本 Agent 的存储，分发层无需特判。
func (a *Agent) runForegroundTool(ctx context.Context, tcc *hooks.ToolCallCtx, argsJSON string,
	args map[string]any, mcpHandlers map[string]func(ctx context.Context, args map[string]any) string) (string, tools.ToolStatus) {
	if tool := a.tools.Get(tcc.Name); tool != nil {
		return tool.Execute(argsJSON)
	}
	if h, ok := mcpHandlers[tcc.Name]; ok {
		// MCP 工具分发：回合 ctx 传入，Stop/超时即时中断调用
		return h(ctx, args), tools.ToolStatusSuccess
	}
	return fmt.Sprintf("Unknown: %s", tcc.Name), tools.ToolStatusError
}

// agentTodoTool 把 todo 写入后的回调接到 Agent 的 nag 计数器上。
type agentTodoTool struct {
	inner *tools.TodoWriteTool
	reset func()
}

func (t agentTodoTool) Name() string        { return t.inner.Name() }
func (t agentTodoTool) Description() string { return t.inner.Description() }
func (t agentTodoTool) Definition() openai.ChatCompletionToolUnionParam {
	return t.inner.Definition()
}
func (t agentTodoTool) Execute(args string) (string, tools.ToolStatus) {
	t.reset()
	return t.inner.Execute(args)
}

// bindAgentTools 克隆共享工具集并覆盖 todo_write，使每个 Agent
// （主对话 / cron 子代理）写入自己的计划存储。
func bindAgentTools(base *tools.ToolRegistry, todos *tools.TodoStore, reset func()) *tools.ToolRegistry {
	out := base.Clone()
	out.Register(agentTodoTool{
		inner: tools.NewTodoWriteToolWithStore(todos),
		reset: reset,
	})
	return out
}

// maybeExtractMemories 按回合间隔门控执行记忆提取与合并。
// 每次提取消耗一次 LLM 调用，逐回合执行成本过高。
// ctx 已取消（用户 Stop / 超时）时跳过：取消的回合内容不完整，不值得提取。
// 静默的回合末 LLM 调用是感知盲区：发事件让前端落「正在提取记忆」系统行。
func (a *Agent) maybeExtractMemories(ctx context.Context, preCompress []openai.ChatCompletionMessageParamUnion) {
	if ctx.Err() != nil {
		return
	}
	a.memExtractTurns--
	if a.memExtractTurns > 0 {
		return
	}
	a.memExtractTurns = memExtractIntervalTurns
	a.Emit(AgentEvent{Kind: EventMemoryStart})
	a.memory.ExtractMemories(ctx, preCompress)
	a.memory.ConsolidateMemories(ctx)
	a.Emit(AgentEvent{Kind: EventMemoryEnd})
}

// systemPrompt 返回当前系统提示（cfgMu 读侧快照）。
// 现场组装（无缓存）：每个 Agent 独立组装，杜绝跨 Agent 串号与并发竞争。
func (a *Agent) systemPrompt() string {
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	return assembleSystemPrompt(a.sysCtx)
}

// unfinishedTodoReminder 在回合给出最终文本时检查 todo 收尾情况。
// 返回空串表示可以正常结束；否则返回注入给模型的提醒文本：
//   - 无 todo / 全部 completed：放行。
//   - 有 pending / in_progress 且未到提醒上限：列出未完成项，要求收尾。
//   - 到达上限：放行并记一条 warn，防止模型无视提醒时回合无法结束。
//
// 参数 st 只读其 todoFinishNags（自增由调用方完成），便于独立测试。
func unfinishedTodoReminder(a *Agent, st *turnState) string {
	if a.todos == nil {
		return ""
	}
	// 工具被用户禁用时不能提醒模型调用它
	if a.cfg != nil && !a.cfg.IsToolEnabled("todo_write") {
		return ""
	}
	todos := a.todos.Snapshot()
	if len(todos) == 0 {
		return ""
	}
	var unfinished []string
	for _, todo := range todos {
		if todo.Status == "completed" {
			continue
		}
		unfinished = append(unfinished, fmt.Sprintf("- %s (%s)", todo.Content, todo.Status))
	}
	if len(unfinished) == 0 {
		return ""
	}
	if st.todoFinishNags >= maxTodoFinishNags {
		slog.Warn("todo: unfinished at turn end, nag limit reached",
			"nags", st.todoFinishNags, "unfinished", len(unfinished))
		return ""
	}
	return "Your turn is about to end but the following todos are not completed. " +
		"Finish them (or remove items you decided not to do) by calling todo_write before replying to the user:\n" +
		strings.Join(unfinished, "\n")
}

// setSysCtx 重算系统提示上下文（cfgMu 写侧）。
func (a *Agent) setSysCtx() {
	a.cfgMu.Lock()
	a.sysCtx = a.updateContext()
	a.cfgMu.Unlock()
}

// llmSnapshot 返回当前客户端与模型名的安全快照（cfgMu 读侧）。
// 子代理/压缩等辅助 LLM 调用前取快照，
// 避免与配置热切换并发读写客户端字段。
func (a *Agent) llmSnapshot() (openai.Client, string) {
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	return a.client, a.model
}

// callLLM 向 LLM 发送对话历史（动态附加 system 消息），返回完整响应。
// 使用 withRetry 处理瞬态错误；模型与客户端取 Run 开头绑定的回合级快照，
// maxTokens 从 recovery state 获取。toolDefs 支持动态工具池（builtin + MCP）。
//
// 流式优先：文本增量经 EventTextDelta 实时上报，流成功结束后以 EventTextCommit
// 给出本轮全文（与持久化历史一致）。每次尝试分配新 StreamID，重试或多轮工具的
// 半截文本由前端按 ID 区分，不会串进最终回复。
// 部分 OpenAI 兼容端点不支持 stream：首次遇到非瞬态失败即永久降级为非流式 New，
// 且当次请求仍立即用非流式拿到结果，不丢这一轮。
func (a *Agent) callLLM(ctx context.Context, system string, requestMessages []openai.ChatCompletionMessageParamUnion, toolDefs []openai.ChatCompletionToolUnionParam) (*openai.ChatCompletion, error) {
	maxTokens := recovery.DefaultMaxTokens
	if a.recoveryState.HasEscalated() {
		maxTokens = recovery.EscalatedMaxTokens
	}

	model, client := a.turnModel, a.turnClient
	if model == "" { // 防御：正常调用都在 Run 内，绑定已就绪
		client, model = a.llmSnapshot()
	}
	return recovery.WithRetry(ctx, func() (*openai.ChatCompletion, error) {
		params := openai.ChatCompletionNewParams{
			Model: openai.ChatModel(model),
			Messages: append(
				[]openai.ChatCompletionMessageParamUnion{openai.SystemMessage(system)},
				requestMessages...,
			),
			Tools:     toolDefs,
			MaxTokens: openai.Int(int64(maxTokens)),
		}
		opts := reasoningSuppressOpts()

		streamID := fmt.Sprintf("s%d", streamSeq.Add(1))
		if !a.streamDisabled.Load() {
			resp, err := a.streamCompletion(ctx, client, params, opts, streamID)
			if err == nil {
				a.commitStreamText(streamID, resp)
				return resp, nil
			}
			// 取消与瞬态错误交给 withRetry；下一次尝试换新 StreamID，
			// 前端据此丢弃本轮只发了一半的预览文本。
			if ctx.Err() != nil || recovery.IsTransient(err) {
				return nil, err
			}
			a.streamDisabled.Store(true)
			slog.Warn("streaming unavailable, falling back to non-streaming", "error", err)
		}

		resp, err := client.Chat.Completions.New(ctx, params, opts...)
		if err == nil {
			a.commitStreamText(streamID, resp)
		}
		return resp, err
	})
}

// toolEventStatus 把工具执行状态映射为 tool_end 事件状态：
// success → completed，error → error。
func toolEventStatus(s tools.ToolStatus) string {
	if s == tools.ToolStatusError {
		return "error"
	}
	return "completed"
}

// reasoningSuppressOpts 返回「禁用推理输出」的请求 options：
// Ollama /v1 的 reasoning_effort=none 与 vLLM / llama.cpp 的
// chat_template_kwargs.enable_thinking=false。
// 主循环、子代理与压缩摘要的 LLM 调用统一复用，避免多份拷贝。
func reasoningSuppressOpts() []option.RequestOption {
	return []option.RequestOption{
		option.WithJSONSet("reasoning_effort", "none"),
		option.WithJSONSet("chat_template_kwargs", map[string]interface{}{
			"enable_thinking": false,
		}),
	}
}

// streamCompletion 以流式方式完成一次 LLM 调用：逐块上报文本增量，
// 并用 ChatCompletionAccumulator 正确拼回分片到达的 tool_calls 参数，
// 返回与非流式 New 等价的 ChatCompletion，主循环无需区分两种模式。
func (a *Agent) streamCompletion(ctx context.Context, client openai.Client,
	params openai.ChatCompletionNewParams, opts []option.RequestOption,
	streamID string) (*openai.ChatCompletion, error) {

	stream := client.Chat.Completions.NewStreaming(ctx, params, opts...)
	// Stream 持有底层 HTTP 响应体：早退/取消/错误路径必须显式释放，
	// 否则连接无法复用直至 GC；Close 幂等，正常耗尽后再调是无害空操作
	defer stream.Close()
	acc := openai.ChatCompletionAccumulator{}
	for stream.Next() {
		chunk := stream.Current()
		if !acc.AddChunk(chunk) {
			return nil, fmt.Errorf("stream chunk accumulation failed")
		}
		for _, choice := range chunk.Choices {
			if choice.Delta.Content != "" {
				a.Emit(AgentEvent{
					Kind: EventTextDelta, StreamID: streamID, Text: choice.Delta.Content,
				})
			}
		}
	}
	if err := stream.Err(); err != nil {
		return nil, err
	}
	return &acc.ChatCompletion, nil
}

// commitStreamText 把一次成功的 LLM 输出全文定稿给 UI。
// finishReason=length 的截断输出会被主循环丢弃/续写，不入 final，
// 避免预览里的半截文本被当成正式回复保留。
func (a *Agent) commitStreamText(streamID string, resp *openai.ChatCompletion) {
	if resp == nil || len(resp.Choices) == 0 {
		return
	}
	if resp.Choices[0].FinishReason == "length" {
		return
	}
	text := resp.Choices[0].Message.Content
	if text == "" {
		return
	}
	a.Emit(AgentEvent{Kind: EventTextCommit, StreamID: streamID, Text: text})
}

// trimDanglingToolUse 移除尾部悬挂的 assistant tool_use 消息
// （已带 ToolCalls 但没有对应 tool result），用于中断后的收尾清理。
func trimDanglingToolUse(msgs []openai.ChatCompletionMessageParamUnion) []openai.ChatCompletionMessageParamUnion {
	for len(msgs) > 0 {
		last := msgs[len(msgs)-1]
		if last.OfAssistant != nil && len(last.OfAssistant.ToolCalls) > 0 {
			msgs = msgs[:len(msgs)-1]
			continue
		}
		break
	}
	return msgs
}

// printToolArgs 将 JSON 参数脱敏、格式化后记入 slog 日志。
// 原始参数可能含 Authorization/API Key/文件里的密码，绝不原样落盘。
func printToolArgs(args string) {
	var v any
	if err := json.Unmarshal([]byte(args), &v); err != nil {
		return
	}
	pretty, err := json.MarshalIndent(textutil.RedactToolArgs(v), "  ", "  ")
	if err != nil {
		return
	}
	slog.Info("tool: args", "args", string(pretty))
}

// assembleToolPool 组装 builtin + MCP 工具为动态池。
// 返回 (工具定义列表, MCP handler 映射)；builtin 定义只用于请求，
// 执行统一走 a.tools，不再生成一份从未被分发的 handler。
func (a *Agent) assembleToolPool() ([]openai.ChatCompletionToolUnionParam, map[string]func(ctx context.Context, args map[string]any) string) {
	builtinDefs := make([]openai.ChatCompletionToolUnionParam, 0)
	reserved := make(map[string]bool)
	for _, name := range a.tools.Names() {
		tool := a.tools.Get(name)
		if tool == nil {
			continue
		}
		if a.cfg != nil && !a.cfg.IsToolEnabled(name) {
			continue
		}
		builtinDefs = append(builtinDefs, tool.Definition())
		reserved[name] = true
	}

	return a.mcpManager.AssembleToolPool(builtinDefs, reserved)
}

// RegisterTool 向本 Agent 的克隆工具表追加工具（如 task 工具）。
// 不影响创建它的共享注册表，也不影响其他 Agent。
func (a *Agent) RegisterTool(t tools.Tool) { a.tools.Register(t) }

// DisableMemoryExtraction 关闭本代理的回合末记忆提取。
// 供定时任务等重复执行场景使用：相同 prompt 反复跑，提取只会灌爆记忆库。
// 必须在首次 Run 之前调用；进行中回合不受影响，下一回合起生效。
func (a *Agent) DisableMemoryExtraction() {
	a.memExtractTurns = memExtractDisabled
}

// ApplyConfig 从配置中心刷新当前选中模型与 API 客户端（热切换）。
// 进行中的回合使用 Run 开头绑定的 turnModel/turnClient，不受影响；
// 新模型从下一回合开始生效（与设置页提示一致）。子代理/压缩等辅助调用
// 经 llmSnapshot 立即使用新快照。
func (a *Agent) ApplyConfig() {
	info := a.cfg.LLMInfo()
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	a.client = NewLLMClient(info.BaseURL, info.APIKey)
	a.model = info.Model
	a.sysCtx = a.updateContext()
	if !a.turnActive.Load() {
		a.recoveryState.Reset()
	}
}

// RefreshContext 重新派生系统提示上下文（工具/技能/MCP 开关变化后调用）。
func (a *Agent) RefreshContext() {
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	a.sysCtx = a.updateContext()
}
