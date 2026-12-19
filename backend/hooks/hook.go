package hooks

import (
	"context"
	"strings"
	"sync"
)

// ToolCallCtx 是 hook 侧的"tool_use block"等价物。
type ToolCallCtx struct {
	ID    string          // 工具调用 ID
	Name  string          // 工具名称
	Input map[string]any  // 工具参数
	Cwd   string          // 执行基目录（空 = 主工作区）
	Ctx   context.Context // 回合 ctx：权限弹窗在 Stop/Shutdown 时据此立即解除阻塞

	// Unattended 标记本次调用来自无人值守执行（定时任务及其子代理）：
	// 即使全局注入了 UI 询问通道，也不得弹窗，需要确认即安全拒绝。
	Unattended bool

	// OutsideApproved 标记本次调用已获准访问工作区外路径：仅由权限 hook 在
	// 用户批准（或越过工作区配置为免审批）后置位，Agent 按次传给路径类工具。
	// 模型无法通过工具参数伪造 —— 它不在 Execute 的入参里。
	OutsideApproved bool

	// InputUpdated 标记 PreToolUse 脚本已通过 updatedInput 改写本次工具参数：
	// Agent 需按改写后的 Input 重新序列化参数再执行工具。
	InputUpdated bool

	// AdditionalContext 是 PreToolUse 脚本返回的附加上下文：
	// Agent 在工具结果旁以 system-reminder 形式送给模型。
	AdditionalContext []string
}

// StopHook 回合结束前回调（模型已给出最终文本）。
// 返回值语义："" = 放行收尾；非空 = 要求模型带着该反馈继续本轮。
type StopHook func(lastAssistantMessage string) string

// UserPromptSubmitHook 用户输入提交后的回调。
// 返回值语义："" = 放行；非空 = 拦截原因（输入不发给模型，直接展示给用户）。
type UserPromptSubmitHook func(prompt string) string

// UserPromptSubmitResult 是用户输入提交事件的完整结果。
type UserPromptSubmitResult struct {
	BlockReason       string   // 非空 = 拦截（输入不发给模型，直接展示给用户）
	AdditionalContext []string // 与提交的输入一起注入模型上下文
}

// UserPromptSubmitResultHook 是支持附加上下文的用户输入提交回调。
type UserPromptSubmitResultHook func(prompt string) UserPromptSubmitResult

// PreToolUseHook 工具执行前回调。
// 返回值语义："" = 放行；非空 = 短路（作为 tool result 直接返回给模型）。
type PreToolUseHook func(tc *ToolCallCtx) string

// PostToolUseHook 工具执行后回调（观察者：只读输出，不改写）。
type PostToolUseHook func(tc *ToolCallCtx, output string)

// PostToolUseResult 是工具执行后回调的合并结果。
type PostToolUseResult struct {
	Output            string   // OutputUpdated=true 时替换工具输出
	OutputUpdated     bool     // 是否有 hook 替换了输出
	AdditionalContext []string // 工具结果旁的附加说明
	Feedback          []string // 面向模型的反馈（如 decision=block 的 reason）
}

// PostToolUseResultHook 是支持替换输出与反馈的工具执行后回调。
type PostToolUseResultHook func(tc *ToolCallCtx, output string) PostToolUseResult

// StopWithStateHook 是带 stop_hook_active 状态的 Stop 回调。
type StopWithStateHook func(lastAssistantMessage string, stopHookActive bool) string

// SessionStartEvent 是会话开始（或恢复/清空/压缩后重启上下文）事件。
type SessionStartEvent struct {
	Source    string // startup / resume / clear / compact / fork
	Cwd       string
	Model     string
	SessionID string
}

// SessionStartHook 会话开始回调；返回值非空时作为上下文注入模型。
type SessionStartHook func(ev SessionStartEvent) string

// SessionEndEvent 是会话结束事件。
type SessionEndEvent struct {
	Reason    string // clear / resume / logout / prompt_input_exit / other
	SessionID string
}

// SessionEndHook 会话结束回调（仅副作用，不能阻塞）。
type SessionEndHook func(ev SessionEndEvent)

// PreCompactEvent 是上下文压缩前事件。
type PreCompactEvent struct {
	Trigger            string // manual / auto
	CustomInstructions string
	SessionID          string
	Ctx                context.Context // 脚本执行上下文（取消时中止脚本）
}

// PreCompactResult 是压缩前事件的合并结果。
type PreCompactResult struct {
	BlockReason  string // 非空 = 阻止本次压缩
	Instructions string // 追加给摘要模型的指示
}

// PreCompactHook 压缩前回调。
type PreCompactHook func(ev PreCompactEvent) PreCompactResult

// SubagentStopEvent 是子代理结束事件。
type SubagentStopEvent struct {
	AgentID              string
	AgentType            string
	LastAssistantMessage string
	StopHookActive       bool
	SessionID            string
	Ctx                  context.Context // 脚本执行上下文（取消时中止脚本）
}

// SubagentStopHook 子代理结束回调；返回值非空要求子代理带着反馈继续。
type SubagentStopHook func(ev SubagentStopEvent) string

// PermissionRequest 是一次需要用户决策的权限确认请求。
type PermissionRequest struct {
	Tool   string         // 触发确认的工具名
	Reason string         // 触发原因（人类可读，如"执行命令"/"访问工作区外路径"）
	Scope  string         // 审批对象键（展示用；记忆逻辑由 HookSystem 内部按闸门 scope 处理）
	Input  map[string]any // 工具调用参数（供 UI 展示细节）
	Ctx    context.Context

	// SessionAllowed 报告本次确认是否提供「本会话允许」选项：
	// 仅当待确认的闸门里有会话级审批模式时为 true（每次审批模式只允许「允许一次」）。
	SessionAllowed bool
}

// PermissionDecision 是权限确认的显式决策语义；拒绝是安全默认值。
type PermissionDecision uint8

const (
	PermissionDeny         PermissionDecision = iota // 拒绝（未接入 UI 时的安全默认）
	PermissionAllowOnce                              // 仅允许本次调用
	PermissionAllowSession                           // 本会话内同一审批对象不再询问
)

// Allowed 报告决策是否放行本次调用。
func (d PermissionDecision) Allowed() bool { return d >= PermissionAllowOnce }

// PermissionAsker 是 UI 注入的权限询问通道：展示请求并阻塞等待用户决策。
// 必须在任意 goroutine 安全调用。
type PermissionAsker func(ctx context.Context, req PermissionRequest) PermissionDecision

// UserQuestion 是模型向用户征询的一次提问：Options 为空表示纯自由文本模式，
// 非空时最多 4 个快捷选项；无论有无选项，用户都能自由输入。
// 它与权限确认是两件事，不能复用 PermissionAsker：
// 权限决策会写入会话级审批记忆，而提问只回传一次答复。
type UserQuestion struct {
	Question string
	Options  []string
}

// UserAnswer 是一次提问的答复。Choice 与 Text 互斥：点选快捷选项填 Choice，
// 自由输入填 Text；两者都为空且 Cancelled 为真表示用户关闭弹窗或回合被中断，
// 模型应自行基于已有信息继续。
type UserAnswer struct {
	Choice    string
	Text      string
	Cancelled bool
}

// UserAsker 是 UI 注入的提问通道，由回合 goroutine 阻塞调用。
// 必须能在任意 goroutine 安全调用，且在 ctx 取消时立即返回。
type UserAsker func(ctx context.Context, q UserQuestion) UserAnswer

// HookSystem 管理事件钩子的注册和触发，以及权限询问通道。
type HookSystem struct {
	mu    sync.Mutex
	hooks struct {
		userPromptSubmit []UserPromptSubmitResultHook // 用户输入提交 hook 列表
		preToolUse       []PreToolUseHook             // 工具执行前 hook 列表
		postToolUse      []PostToolUseResultHook      // 工具执行后 hook 列表
		stop             []StopWithStateHook          // 回合结束前 hook 列表
		sessionStart     []SessionStartHook           // 会话开始 hook 列表
		sessionEnd       []SessionEndHook             // 会话结束 hook 列表
		preCompact       []PreCompactHook             // 压缩前 hook 列表
		subagentStop     []SubagentStopHook           // 子代理结束 hook 列表
	}
	asker     PermissionAsker // 权限询问通道（nil = 未接入 UI，一律安全拒绝）
	userAsker UserAsker       // 提问通道（nil = 无人值守，ask_user 明确降级）

	// 会话级审批记忆：会话 ID → 已批准的审批对象集合。按会话隔离，切换会话
	// 互不影响、切回时仍有效；纯内存态，进程重启后清空。
	allowedSession map[string]map[string]bool
	sessionID      string // 当前会话 ID（SetSession 切换；空 = 匿名桶）
}

// NewHookSystem 创建一个空的 HookSystem。
func NewHookSystem() *HookSystem {
	return &HookSystem{allowedSession: make(map[string]map[string]bool)}
}

// SetSession 切换当前会话：此后的审批查询与记忆都落在该会话名下。
// 由引擎在会话建立/切换时调用；会话 ID 为空时记忆落在匿名桶里（仅测试或未绑定会话时出现）。
func (h *HookSystem) SetSession(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sessionID = id
}

// CurrentSessionID 返回当前会话 ID（空 = 尚未绑定会话），供脚本 hook 载荷使用。
func (h *HookSystem) CurrentSessionID() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sessionID
}

// DropSession 丢弃一个会话的全部审批记忆（会话被删除时调用）。
func (h *HookSystem) DropSession(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.allowedSession, id)
}

// IsSessionAllowed 查询当前会话是否已批准某审批对象。
func (h *HookSystem) IsSessionAllowed(scope string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.allowedSession[h.sessionID][scope]
}

// AllowSession 在当前会话记下已批准的审批对象。
func (h *HookSystem) AllowSession(scopes ...string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	allowed := h.allowedSession[h.sessionID]
	if allowed == nil {
		allowed = make(map[string]bool, len(scopes))
		h.allowedSession[h.sessionID] = allowed
	}
	for _, s := range scopes {
		allowed[s] = true
	}
}

// canAsk 报告是否接入了权限询问通道（无人值守执行没有通道）。
func (h *HookSystem) canAsk() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.asker != nil
}

// appendHook 在锁内把回调追加到列表（Register* 共用样板）。
func appendHook[T any](h *HookSystem, lst *[]T, cb T) {
	h.mu.Lock()
	defer h.mu.Unlock()
	*lst = append(*lst, cb)
}

// snapshotHooks 在锁内取回调列表快照（Trigger* 共用样板）。
// 快照即切片头：长度固定，锁外遍历不受并发注册影响。
func snapshotHooks[T any](h *HookSystem, lst *[]T) []T {
	h.mu.Lock()
	defer h.mu.Unlock()
	return *lst
}

// RegisterUserPromptSubmit 注册用户输入提交 hook。
func (h *HookSystem) RegisterUserPromptSubmit(cb UserPromptSubmitHook) {
	h.RegisterUserPromptSubmitResult(func(prompt string) UserPromptSubmitResult {
		return UserPromptSubmitResult{BlockReason: cb(prompt)}
	})
}

// RegisterUserPromptSubmitResult 注册带附加上下文的用户输入提交 hook。
func (h *HookSystem) RegisterUserPromptSubmitResult(cb UserPromptSubmitResultHook) {
	appendHook(h, &h.hooks.userPromptSubmit, cb)
}

// RegisterPreToolUse 注册工具执行前 hook。
func (h *HookSystem) RegisterPreToolUse(cb PreToolUseHook) {
	appendHook(h, &h.hooks.preToolUse, cb)
}

// RegisterPostToolUse 注册工具执行后观察 hook。
func (h *HookSystem) RegisterPostToolUse(cb PostToolUseHook) {
	h.RegisterPostToolUseResult(func(tc *ToolCallCtx, output string) PostToolUseResult {
		cb(tc, output)
		return PostToolUseResult{}
	})
}

// RegisterPostToolUseResult 注册可替换工具输出/返回反馈的工具执行后 hook。
func (h *HookSystem) RegisterPostToolUseResult(cb PostToolUseResultHook) {
	appendHook(h, &h.hooks.postToolUse, cb)
}

// RegisterStop 注册回合结束前 hook。
func (h *HookSystem) RegisterStop(cb StopHook) {
	h.RegisterStopWithState(func(msg string, _ bool) string { return cb(msg) })
}

// RegisterStopWithState 注册带 stop_hook_active 状态的回合结束前 hook。
func (h *HookSystem) RegisterStopWithState(cb StopWithStateHook) {
	appendHook(h, &h.hooks.stop, cb)
}

// RegisterSessionStart 注册会话开始 hook。
func (h *HookSystem) RegisterSessionStart(cb SessionStartHook) {
	appendHook(h, &h.hooks.sessionStart, cb)
}

// RegisterSessionEnd 注册会话结束 hook。
func (h *HookSystem) RegisterSessionEnd(cb SessionEndHook) {
	appendHook(h, &h.hooks.sessionEnd, cb)
}

// RegisterPreCompact 注册上下文压缩前 hook。
func (h *HookSystem) RegisterPreCompact(cb PreCompactHook) {
	appendHook(h, &h.hooks.preCompact, cb)
}

// RegisterSubagentStop 注册子代理结束 hook。
func (h *HookSystem) RegisterSubagentStop(cb SubagentStopHook) {
	appendHook(h, &h.hooks.subagentStop, cb)
}

// SetAsker 注册权限询问通道（UI 启动时注入；传 nil 清除）。
func (h *HookSystem) SetAsker(fn PermissionAsker) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.asker = fn
}

// SetUserAsker 注册用户提问通道（UI 启动时注入；传 nil 清除）。
func (h *HookSystem) SetUserAsker(fn UserAsker) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.userAsker = fn
}

// AskUser 发起一次用户提问。ok=false 表示根本没有询问通道（无人值守的
// cron / 子代理，或回合已取消）：调用方必须给出可继续的工具结果，绝不阻塞。
// 通道返回后再次检查 ctx：用户点了选项但同一瞬间按了 Stop，以取消为准。
func (h *HookSystem) AskUser(ctx context.Context, q UserQuestion) (UserAnswer, bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return UserAnswer{Cancelled: true}, false
	}
	h.mu.Lock()
	fn := h.userAsker
	h.mu.Unlock()
	if fn == nil {
		return UserAnswer{Cancelled: true}, false
	}
	ans := fn(ctx, q)
	if ctx.Err() != nil {
		return UserAnswer{Cancelled: true}, true
	}
	return ans, true
}

// askPermission 发起一次权限确认。未注册通道时安全拒绝（无人值守执行：
// 需要确认即视为拒绝）。决策为「本会话允许」时，把 sessionScopes 全部记入当前会话。
func (h *HookSystem) askPermission(req PermissionRequest, sessionScopes []string) PermissionDecision {
	ctx := req.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return PermissionDeny // Stop/Shutdown 已生效：不再弹窗，直接安全拒绝
	}
	h.mu.Lock()
	fn := h.asker
	h.mu.Unlock()

	if fn == nil {
		return PermissionDeny
	}
	req.SessionAllowed = len(sessionScopes) > 0
	dec := fn(ctx, req)
	// 用户可能已点 Stop 而弹窗仍返回了允许：以取消为准，绝不执行。
	if ctx.Err() != nil && dec.Allowed() {
		return PermissionDeny
	}
	if dec == PermissionAllowSession {
		h.AllowSession(sessionScopes...)
	}
	return dec
}

// TriggerUserPromptSubmit 触发用户输入提交事件，返回第一个非空拦截原因。
func (h *HookSystem) TriggerUserPromptSubmit(prompt string) string {
	return h.TriggerUserPromptSubmitResult(prompt).BlockReason
}

// TriggerUserPromptSubmitResult 触发用户输入提交事件，合并全部附加上下文；
// 任一 hook 拦截时短路返回拦截原因（不再收集上下文）。
func (h *HookSystem) TriggerUserPromptSubmitResult(prompt string) UserPromptSubmitResult {
	var res UserPromptSubmitResult
	for _, cb := range snapshotHooks(h, &h.hooks.userPromptSubmit) {
		r := cb(prompt)
		if r.BlockReason != "" {
			return UserPromptSubmitResult{BlockReason: r.BlockReason}
		}
		res.AdditionalContext = appendNonEmptyStrings(res.AdditionalContext, r.AdditionalContext...)
	}
	return res
}

// TriggerPreToolUse 触发工具执行前事件，返回第一个非空结果（短路）。
func (h *HookSystem) TriggerPreToolUse(tc *ToolCallCtx) string {
	for _, cb := range snapshotHooks(h, &h.hooks.preToolUse) {
		if result := cb(tc); result != "" {
			return result
		}
	}
	return ""
}

// TriggerPostToolUse 触发工具执行后事件（兼容旧调用：忽略输出替换与反馈）。
func (h *HookSystem) TriggerPostToolUse(tc *ToolCallCtx, output string) {
	h.TriggerPostToolUseResult(tc, output)
}

// TriggerPostToolUseResult 触发工具执行后事件，按注册顺序合并输出替换、
// 附加上下文与反馈；后续 hook 收到前面 hook 替换后的输出。
func (h *HookSystem) TriggerPostToolUseResult(tc *ToolCallCtx, output string) PostToolUseResult {
	var merged PostToolUseResult
	current := output
	for _, cb := range snapshotHooks(h, &h.hooks.postToolUse) {
		r := cb(tc, current)
		if r.OutputUpdated {
			current = r.Output
			merged.Output = r.Output
			merged.OutputUpdated = true
		}
		merged.AdditionalContext = appendNonEmptyStrings(merged.AdditionalContext, r.AdditionalContext...)
		merged.Feedback = appendNonEmptyStrings(merged.Feedback, r.Feedback...)
	}
	return merged
}

// TriggerStop 触发回合结束前事件（stop_hook_active=false）。
func (h *HookSystem) TriggerStop(lastAssistantMessage string) string {
	return h.TriggerStopWithState(lastAssistantMessage, false)
}

// TriggerStopWithState 触发回合结束前事件，返回第一个非空反馈（要求模型继续本轮）。
func (h *HookSystem) TriggerStopWithState(lastAssistantMessage string, stopHookActive bool) string {
	for _, cb := range snapshotHooks(h, &h.hooks.stop) {
		if result := cb(lastAssistantMessage, stopHookActive); result != "" {
			return result
		}
	}
	return ""
}

// TriggerSessionStart 触发会话开始事件，收集全部附加上下文。
func (h *HookSystem) TriggerSessionStart(ev SessionStartEvent) []string {
	var contexts []string
	for _, cb := range snapshotHooks(h, &h.hooks.sessionStart) {
		if text := cb(ev); text != "" {
			contexts = appendNonEmptyStrings(contexts, text)
		}
	}
	return contexts
}

// TriggerSessionEnd 触发会话结束事件（仅副作用）。
func (h *HookSystem) TriggerSessionEnd(ev SessionEndEvent) {
	for _, cb := range snapshotHooks(h, &h.hooks.sessionEnd) {
		cb(ev)
	}
}

// TriggerPreCompact 触发压缩前事件：任一 hook 阻止即短路返回阻止原因；
// 未阻止时合并全部附加指示。
func (h *HookSystem) TriggerPreCompact(ev PreCompactEvent) PreCompactResult {
	var res PreCompactResult
	var instructions []string
	for _, cb := range snapshotHooks(h, &h.hooks.preCompact) {
		r := cb(ev)
		if r.BlockReason != "" {
			return PreCompactResult{BlockReason: r.BlockReason}
		}
		if r.Instructions != "" {
			instructions = appendNonEmptyStrings(instructions, r.Instructions)
		}
	}
	res.Instructions = strings.Join(instructions, "\n\n")
	return res
}

// TriggerSubagentStop 触发子代理结束事件，返回第一个非空反馈（要求继续）。
func (h *HookSystem) TriggerSubagentStop(ev SubagentStopEvent) string {
	for _, cb := range snapshotHooks(h, &h.hooks.subagentStop) {
		if result := cb(ev); result != "" {
			return result
		}
	}
	return ""
}

// appendNonEmptyStrings 追加去空白后非空的文本，保持顺序。
func appendNonEmptyStrings(dst []string, values ...string) []string {
	for _, v := range values {
		if v != "" {
			dst = append(dst, v)
		}
	}
	return dst
}
