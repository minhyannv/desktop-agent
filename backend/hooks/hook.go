package hooks

// Hook 系统：事件 -> 有序回调，返回非空字符串即短路。
//
// 每类事件有严格的回调签名；
// 需要用户决策的权限确认不读 stdin（原生 UI 无控制台），
// 经 SetAsker 注入的 UI 询问通道完成，未注册时一律安全拒绝。

import (
	"context"
	"errors"
	"log/slog"

	"github.com/openai/openai-go/v3"
	"sync"
)

// ToolCallCtx 是 hook 侧的"tool_use block"等价物。
type ToolCallCtx struct {
	ID    string          // 工具调用 ID
	Name  string          // 工具名称
	Input map[string]any  // 工具参数
	Cwd   string          // 执行基目录（空 = 主工作区）
	Ctx   context.Context // 回合 ctx：权限弹窗在 Stop/Shutdown 时据此立即解除阻塞
}

// UserPromptSubmitHook 用户输入提交后的回调。
// 返回值语义："" = 放行；非空 = 注入给模型的内容。
type UserPromptSubmitHook func(prompt string) string

// PreToolUseHook 工具执行前回调。
// 返回值语义："" = 放行；非空 = 短路（作为 tool result 直接返回给模型）。
type PreToolUseHook func(tc *ToolCallCtx) string

// PostToolUseHook 工具执行后回调（不可短路，仅观察/记录）。
type PostToolUseHook func(tc *ToolCallCtx, output string)

// StopHook 回合正常结束前的回调。
// 返回值语义："" = 结束回合；非空 = 作为 user 消息注入并强制继续。
type StopHook func(messages []openai.ChatCompletionMessageParamUnion) string

// PermissionRequest 是一次需要用户决策的权限确认请求。
type PermissionRequest struct {
	Tool   string          // 触发确认的工具名
	Reason string          // 触发原因（人类可读，如"破坏性命令"/"工作区外写入"）
	Scope  string          // 决策记忆键（机器可读，如 "bash:rm"；空 = 不支持记忆）
	Input  map[string]any  // 工具调用参数（供 UI 展示细节）
	Ctx    context.Context // 回合 ctx：取消时 UI 必须放弃等待并返回拒绝
}

// PermissionDecision 是权限确认的显式决策语义。
// 按「本次 → 本回合 → 永久」三级放宽；拒绝是安全默认值。
type PermissionDecision uint8

const (
	PermissionDeny         PermissionDecision = iota // 拒绝（未接入 UI 时的安全默认）
	PermissionAllowOnce                              // 仅允许本次调用
	PermissionAllowSession                           // 本回合内同 Scope 不再询问
	PermissionAllowAlways                            // 永久允许（经配置中心落盘）
)

// Allowed 报告决策是否放行本次调用。
func (d PermissionDecision) Allowed() bool { return d >= PermissionAllowOnce }

// PermissionAsker 是 UI 注入的权限询问通道：展示请求并阻塞等待用户决策。
// 必须在任意 goroutine 安全调用。
type PermissionAsker func(ctx context.Context, req PermissionRequest) PermissionDecision

// PermissionAlwaysStore 是「永久允许」清单的持久化接口（由配置中心实现）。
type PermissionAlwaysStore interface {
	IsAllowed(scope string) bool // 查询是否已永久允许
	Allow(scope string) error    // 记录永久允许并落盘
}

// HookSystem 管理事件钩子的注册和触发，以及权限询问通道。
type HookSystem struct {
	mu    sync.Mutex
	hooks struct {
		userPromptSubmit []UserPromptSubmitHook // 用户输入提交 hook 列表
		preToolUse       []PreToolUseHook       // 工具执行前 hook 列表
		postToolUse      []PostToolUseHook      // 工具执行后 hook 列表
		stop             []StopHook             // 回合结束 hook 列表
	}
	asker PermissionAsker // 权限询问通道（nil = 未接入 UI，一律安全拒绝）

	// 权限决策记忆（按 Scope 键）：session 级为内存态，回合开始时由引擎
	// 清空（见 ClearSessionPermissions）；always 级经注入的存储落盘，重启仍生效。
	allowedSession map[string]bool
	alwaysStore    PermissionAlwaysStore
}

// NewHookSystem 创建一个空的 HookSystem。
func NewHookSystem() *HookSystem {
	return &HookSystem{allowedSession: make(map[string]bool)}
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

// RegisterStop 注册回合结束 hook。
func (h *HookSystem) RegisterStop(cb StopHook) {
	appendHook(h, &h.hooks.stop, cb)
}

// SetAsker 注册权限询问通道（UI 启动时注入；传 nil 清除）。
func (h *HookSystem) SetAsker(fn PermissionAsker) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.asker = fn
}

// SetAlwaysStore 注入「永久允许」清单的持久化存储（配置中心）。
func (h *HookSystem) SetAlwaysStore(store PermissionAlwaysStore) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.alwaysStore = store
}

// ClearSessionPermissions 清空本回合的会话级允许决策。
// 由引擎在回合开始时调用：上一回合的「本回合总是允许」不跨回合生效。
func (h *HookSystem) ClearSessionPermissions() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.allowedSession = make(map[string]bool)
}

// IsSessionAllowed 查询会话级允许决策。
func (h *HookSystem) IsSessionAllowed(scope string) bool {
	if scope == "" {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.allowedSession[scope]
}

// AllowSession 记录一条会话级允许决策。
func (h *HookSystem) AllowSession(scope string) {
	if scope == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.allowedSession[scope] = true
}

// IsAlwaysAllowed 查询永久允许决策（未注入存储时恒为 false）。
func (h *HookSystem) IsAlwaysAllowed(scope string) bool {
	if scope == "" {
		return false
	}
	h.mu.Lock()
	store := h.alwaysStore
	h.mu.Unlock()
	return store != nil && store.IsAllowed(scope)
}

// AllowAlways 记录一条永久允许决策并落盘（未注入存储时返回错误）。
func (h *HookSystem) AllowAlways(scope string) error {
	if scope == "" {
		return errors.New("scope 为空，无法记录永久允许")
	}
	h.mu.Lock()
	store := h.alwaysStore
	h.mu.Unlock()
	if store == nil {
		return errors.New("永久允许存储未初始化")
	}
	return store.Allow(scope)
}

// askPermission 发起一次权限确认：按 Scope 查两级记忆，命中直接放行；
// 未命中经 UI 通道询问，并按决策语义记录（session 记忆在内存、always 落盘）。
// 未注册通道时安全拒绝。
func (h *HookSystem) askPermission(req PermissionRequest) PermissionDecision {
	ctx := req.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return PermissionDeny // Stop/Shutdown 已生效：不再弹窗，直接安全拒绝
	}
	h.mu.Lock()
	fn := h.asker
	sessionOK := h.allowedSession[req.Scope]
	store := h.alwaysStore
	h.mu.Unlock()

	if sessionOK {
		return PermissionAllowSession
	}
	if store != nil && store.IsAllowed(req.Scope) {
		return PermissionAllowAlways
	}
	if fn == nil {
		return PermissionDeny
	}
	dec := fn(ctx, req)
	// 用户可能已点 Stop 而弹窗仍返回了允许：以取消为准，绝不执行。
	if ctx.Err() != nil && dec.Allowed() {
		return PermissionDeny
	}
	switch dec {
	case PermissionAllowSession:
		h.AllowSession(req.Scope)
	case PermissionAllowAlways:
		// 永久允许落盘失败时降级为会话级：本回合内仍生效，并让用户看到原因
		if err := h.AllowAlways(req.Scope); err != nil {
			slog.Warn("always-allow persist failed; downgrade to session", "scope", req.Scope, "error", err)
			h.AllowSession(req.Scope)
			return PermissionAllowSession
		}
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

// TriggerPostToolUse 触发工具执行后事件（仅观察，全部执行）。
func (h *HookSystem) TriggerPostToolUse(tc *ToolCallCtx, output string) {
	for _, cb := range snapshotHooks(h, &h.hooks.postToolUse) {
		cb(tc, output)
	}
}

// TriggerStop 触发回合结束事件，返回第一个非空结果（强制继续）。
func (h *HookSystem) TriggerStop(messages []openai.ChatCompletionMessageParamUnion) string {
	for _, cb := range snapshotHooks(h, &h.hooks.stop) {
		if result := cb(messages); result != "" {
			return result
		}
	}
	return ""
}
