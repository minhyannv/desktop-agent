package agent

// AgentEvent 是前后端交互的统一事件协议：回合的全部阶段、步骤和细节
// 都通过这一条通道流向 UI（对话流内就地展示：回合卡片 / 系统提示行）。
type AgentEvent struct {
	Kind   AgentEventKind // 事件类型
	Tool   string         // 相关工具/对象名（工具事件为工具名；cron 事件为任务 ID）
	Text   string         // 人类可读描述（输入内容/结果预览/错误信息等；cron_end 为最终回复或错误原因）
	Detail string         // 补充细节（参数预览/统计信息等，可为空；cron_end 为运行时长）
	Status string         // 状态标记：tool_end 的 completed | denied | error | cancelled；
	//                cron_end 的 completed | failed | timeout | cancelled；
	//                其余事件为空
	StreamID string // 流式输出标识：一次 LLM 输出尝试一个 ID（重试必换），前端据此丢弃失败轮的半截文本
	// RunID 是子代理运行标识：spawnSubagent 每次启动分配一个，sub_* 事件携带，
	// 前端据此把子步骤归到触发它的 task 工具卡下（同一回合可多次 task，互不串号）。
	RunID string
	// CallID 是工具调用 ID（并行工具调用时前端据此精确配对开始/结束与子代理事件）。
	CallID string
	// SessionID 是事件所属会话（多任务并行时前端据此路由到各自会话视图）。
	SessionID string
}

// AgentEventKind 标识前后端事件的类型。
type AgentEventKind string

const (
	EventTurnStart       AgentEventKind = "turn_start"       // 回合开始（用户输入）
	EventTurnInput       AgentEventKind = "turn_input"       // 回合内新增用户输入（运行中补充已写入时间线并交给模型）
	EventToolStart       AgentEventKind = "tool_start"       // 工具调用开始
	EventToolEnd         AgentEventKind = "tool_end"         // 工具调用结束
	EventError           AgentEventKind = "error"            // LLM/回合错误
	EventTurnEnd         AgentEventKind = "turn_end"         // 回合结束（含错误终止）
	EventCronFire        AgentEventKind = "cron_fire"        // 定时任务触发（独立会话执行开始；Tool=任务 ID，Text=prompt 预览）
	EventCronEnd         AgentEventKind = "cron_end"         // 定时任务运行结束（Tool=任务 ID，Status=结束状态，Text=最终回复或错误原因，Detail=运行时长）
	EventMCPChanged      AgentEventKind = "mcp_changed"      // MCP 服务器连接状态变化（Tool=服务器名；异步连接/开机重连完成时发出）
	EventCompactStart    AgentEventKind = "compact_start"    // 上下文压缩开始（自动压缩或 compact 工具）
	EventCompactEnd      AgentEventKind = "compact_end"      // 上下文压缩结束
	EventTextDelta       AgentEventKind = "text_delta"       // 流式文本增量（StreamID 标识一次 LLM 输出尝试）
	EventTextCommit      AgentEventKind = "text_commit"      // 一次 LLM 输出的完整文本定稿（Text 为全文）
	EventReasoningDelta  AgentEventKind = "reasoning_delta"  // 流式思考/推理增量（StreamID 同一次输出尝试）
	EventReasoningCommit AgentEventKind = "reasoning_commit" // 一次 LLM 输出的完整思考内容定稿（Text 为全文）
	EventTurnCancel      AgentEventKind = "turn_cancel"      // 用户主动中断回合（语义上不是失败）
	EventSubStart        AgentEventKind = "sub_start"        // 子代理开始（RunID；Text=任务描述）
	EventSubTurn         AgentEventKind = "sub_turn"         // 子代理一轮 LLM 结束（RunID；Text=本轮摘要；Detail=轮次）
	EventSubToolStart    AgentEventKind = "sub_tool_start"   // 子代理工具开始（RunID；Tool=工具名；Detail=参数预览）
	EventSubToolEnd      AgentEventKind = "sub_tool_end"     // 子代理工具结束（RunID；Tool=工具名；Status；Text=输出预览）
	EventSubEnd          AgentEventKind = "sub_end"          // 子代理结束（RunID；Status=completed|error|max_turns|cancelled；Text=结果摘要）
)

// SetOnEvent 注册事件回调（nil 清除）。回调在产生事件的 goroutine 中调用。
func (a *Agent) SetOnEvent(fn func(AgentEvent)) {
	a.onEventMu.Lock()
	a.onEvent = fn
	a.onEventMu.Unlock()
}

// Emit 派发一个事件；未注册回调时为空操作。可从任意 goroutine 安全调用。
func (a *Agent) Emit(ev AgentEvent) {
	if ev.SessionID == "" {
		ev.SessionID = a.currentSessionID()
	}
	a.onEventMu.Lock()
	fn := a.onEvent
	a.onEventMu.Unlock()
	if fn != nil {
		fn(ev)
	}
}
