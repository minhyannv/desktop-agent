package hooks

import (
	"context"
	"sync"
)

// ApprovalStore 保存会话级审批记忆与权限询问通道：
// 会话 ID → 已批准的审批对象集合，按会话隔离、切回仍有效，纯内存态。
// HookSystem 与 PermissionHook 共享同一实例：权限 hook 只依赖本端口，
// 不再反向引用事件总线 HookSystem。
type ApprovalStore struct {
	mu        sync.Mutex
	askSem    chan struct{}   // 容量 1 的 FIFO 权限询问名额（阻塞发送按 FIFO 唤醒；惰性初始化支持零值结构体）
	asker     PermissionAsker // 权限询问通道（nil = 未接入 UI，一律安全拒绝）
	sessionID string          // 当前会话 ID（空 = 匿名桶）
	allowed   map[string]map[string]bool
}

// NewApprovalStore 创建空的审批存储。
func NewApprovalStore() *ApprovalStore {
	return &ApprovalStore{allowed: make(map[string]map[string]bool)}
}

// SetAsker 注册权限询问通道（UI 启动时注入；传 nil 清除）。
func (s *ApprovalStore) SetAsker(fn PermissionAsker) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asker = fn
}

// SetSession 切换当前会话：此后的审批查询与记忆都落在该会话名下。
func (s *ApprovalStore) SetSession(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessionID = id
}

// SessionID 返回当前会话 ID（空 = 尚未绑定会话）。
func (s *ApprovalStore) SessionID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionID
}

// DropSession 丢弃一个会话的全部审批记忆（会话被删除时调用）。
func (s *ApprovalStore) DropSession(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.allowed, id)
}

// IsAllowed 查询当前会话是否已批准某审批对象。
func (s *ApprovalStore) IsAllowed(scope string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.allowed[s.sessionID][scope]
}

// Allow 在当前会话记下已批准的审批对象。
func (s *ApprovalStore) Allow(scopes ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	allowed := s.allowed[s.sessionID]
	if allowed == nil {
		allowed = make(map[string]bool, len(scopes))
		s.allowed[s.sessionID] = allowed
	}
	for _, scope := range scopes {
		allowed[scope] = true
	}
}

// CanAsk 报告是否接入了权限询问通道（无人值守执行没有通道）。
func (s *ApprovalStore) CanAsk() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.asker != nil
}

// AskPermission 发起一次权限确认。未注册通道时安全拒绝（无人值守执行：
// 需要确认即视为拒绝）。决策为「本会话允许」时，把 sessionScopes 全部记入当前会话。
func (s *ApprovalStore) AskPermission(req PermissionRequest, sessionScopes []string) PermissionDecision {
	return s.AskPermissionIf(req, sessionScopes, nil)
}

// AskPermissionIf 同 AskPermission，并在排队拿到询问名额后调用 recheck 复查：
// 并行工具调用等待弹窗期间，前一个弹窗可能已选择「本会话允许」，
// recheck 返回 true 时直接放行，不重复打扰用户。
func (s *ApprovalStore) AskPermissionIf(req PermissionRequest, sessionScopes []string, recheck func() bool) PermissionDecision {
	ctx := req.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if req.SessionID == "" {
		req.SessionID = s.SessionID()
	}
	if ctx.Err() != nil {
		return PermissionDeny // Stop/Shutdown 已生效：不再弹窗，直接安全拒绝
	}
	if recheck != nil && recheck() {
		return PermissionAllowOnce
	}
	s.mu.Lock()
	fn := s.asker
	s.mu.Unlock()
	if fn == nil {
		return PermissionDeny
	}
	// 串行化 UI 弹窗：并行工具调用同时需要审批时按 FIFO 排队，避免互相覆盖待确认请求；
	// 排队期间同时监听 ctx：Stop/超时取消在等待阶段即放弃，不会排在弹窗后面继续闪出旧请求。
	s.mu.Lock()
	if s.askSem == nil {
		s.askSem = make(chan struct{}, 1)
	}
	sem := s.askSem
	s.mu.Unlock()
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return PermissionDeny
	}
	defer func() { <-sem }()
	// 拿到名额后再复查一次取消，杜绝取消已生效仍把弹窗画到屏幕上。
	if ctx.Err() != nil {
		return PermissionDeny
	}
	// 排队期间可能已有同批调用获批本会话权限：复查放行，避免重复弹窗。
	if recheck != nil && recheck() {
		return PermissionAllowOnce
	}
	dec := fn(ctx, req)
	// 用户可能已点 Stop 而弹窗仍返回了允许：以取消为准，绝不执行。
	if ctx.Err() != nil && dec.Allowed() {
		return PermissionDeny
	}
	if dec == PermissionAllowSession {
		s.Allow(sessionScopes...)
	}
	return dec
}
