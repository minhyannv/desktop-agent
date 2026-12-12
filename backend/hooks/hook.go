package hooks

// Hook 系统：事件 -> 有序回调，返回非空字符串即短路。
//
// 每类事件有严格的回调签名；
// 需要用户决策的权限确认不读 stdin（原生 UI 无控制台），
// 经 SetAsker 注入的 UI 询问通道完成，未注册时一律安全拒绝。

import (
	"context"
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
}

// UserPromptSubmitHook 用户输入提交后的回调。
// 返回值语义："" = 放行；非空 = 拦截原因（输入不发给模型，直接展示给用户）。
type UserPromptSubmitHook func(prompt string) string

// PreToolUseHook 工具执行前回调。
// 返回值语义："" = 放行；非空 = 短路（作为 tool result 直接返回给模型）。
type PreToolUseHook func(tc *ToolCallCtx) string

// PostToolUseHook 工具执行后回调（观察者：只读输出，不改写）。
type PostToolUseHook func(tc *ToolCallCtx, output string)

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

// UserQuestion 是模型向用户征询的一次选择题：只允许 2~4 个选项，
// 没有自由文本输入。它与权限确认是两件事，不能复用 PermissionAsker：
// 权限决策会写入会话级审批记忆，而选择题只回传一个选项。
type UserQuestion struct {
	Question string
	Options  []string
}

// UserAnswer 是选择题的答复；Cancelled 表示用户关闭弹窗或回合被中断，
// 两者都不是「做出了选择」，模型应自行基于已有信息继续。
type UserAnswer struct {
	Choice    string
	Cancelled bool
}

// UserAsker 是 UI 注入的提问通道，由回合 goroutine 阻塞调用。
// 必须能在任意 goroutine 安全调用，且在 ctx 取消时立即返回。
type UserAsker func(ctx context.Context, q UserQuestion) UserAnswer

// HookSystem 管理事件钩子的注册和触发，以及权限询问通道。
type HookSystem struct {
	mu    sync.Mutex
	hooks struct {
		userPromptSubmit []UserPromptSubmitHook // 用户输入提交 hook 列表
		preToolUse       []PreToolUseHook       // 工具执行前 hook 列表
		postToolUse      []PostToolUseHook      // 工具执行后 hook 列表
	}
	asker     PermissionAsker // 权限询问通道（nil = 未接入 UI，一律安全拒绝）
	userAsker UserAsker       // 选择题询问通道（nil = 无人值守，ask_user 明确降级）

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
	appendHook(h, &h.hooks.userPromptSubmit, cb)
}

// RegisterPreToolUse 注册工具执行前 hook。
func (h *HookSystem) RegisterPreToolUse(cb PreToolUseHook) {
	appendHook(h, &h.hooks.preToolUse, cb)
}

// RegisterPostToolUse 注册工具执行后 hook。
func (h *HookSystem) RegisterPostToolUse(cb PostToolUseHook) {
	appendHook(h, &h.hooks.postToolUse, cb)
}

// SetAsker 注册权限询问通道（UI 启动时注入；传 nil 清除）。
func (h *HookSystem) SetAsker(fn PermissionAsker) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.asker = fn
}

// SetUserAsker 注册选择题询问通道（UI 启动时注入；传 nil 清除）。
func (h *HookSystem) SetUserAsker(fn UserAsker) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.userAsker = fn
}

// AskUser 发起一次选择题询问。ok=false 表示根本没有询问通道（无人值守的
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

// TriggerUserPromptSubmit 触发用户输入提交事件，返回第一个非空结果。
func (h *HookSystem) TriggerUserPromptSubmit(prompt string) string {
	for _, cb := range snapshotHooks(h, &h.hooks.userPromptSubmit) {
		if result := cb(prompt); result != "" {
			return result
		}
	}
	return ""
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

// TriggerPostToolUse 触发工具执行后事件（观察者通知，无返回值）。
func (h *HookSystem) TriggerPostToolUse(tc *ToolCallCtx, output string) {
	for _, cb := range snapshotHooks(h, &h.hooks.postToolUse) {
		cb(tc, output)
	}
}
