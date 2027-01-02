package backend

import (
	"context"
	"errors"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/errcode"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/memory"
	"desktop-agent/backend/plan"
	"desktop-agent/backend/session"
	"desktop-agent/backend/tools"
	"desktop-agent/backend/workspace"
)

// sessionRuntime 是单个会话的独立运行实例：自己的 Agent、回合执行器、
// 工具工作区作用域、计划存储与 Hook 系统。不同会话的 Runtime 并行存在。
type sessionRuntime struct {
	agent   *agent.Agent
	engine  *TurnEngine
	todos   *plan.Store
	hooks   *hooks.HookSystem
	workDir string
}

// runtimeInit 是单会话运行时的单飞初始化占位，避免在全局锁内执行
// NewAgent/Start/启动 hook 拖住其他会话的状态查询。
type runtimeInit struct {
	done chan struct{}
	rt   *sessionRuntime
	err  error
}

// runtimeFor 获取或创建指定会话的运行实例；会话不存在/未绑定工作目录时返回错误。
// 不同会话并行初始化，同一会话的并发调用等待同一个初始化结果。
func (s *System) runtimeFor(id string) (*sessionRuntime, error) {
	if id == "" {
		return nil, errcode.New(errcode.ErrInvalidSessionId)
	}
	s.runtimesMu.Lock()
	if s.deleting[id] {
		s.runtimesMu.Unlock()
		return nil, errcode.New(errcode.ErrSessionDoesNotExist)
	}
	if rt := s.runtimes[id]; rt != nil {
		s.runtimesMu.Unlock()
		return rt, nil
	}
	if init := s.runtimeInits[id]; init != nil {
		s.runtimesMu.Unlock()
		<-init.done
		return init.rt, init.err
	}
	meta, ok := s.sessions.GetMeta(id)
	if !ok {
		s.runtimesMu.Unlock()
		return nil, errcode.New(errcode.ErrSessionDoesNotExist)
	}
	if meta.WorkDir == "" {
		s.runtimesMu.Unlock()
		return nil, errors.New("session has no working directory")
	}
	if s.runtimeInits == nil {
		s.runtimeInits = make(map[string]*runtimeInit)
	}
	init := &runtimeInit{done: make(chan struct{})}
	s.runtimeInits[id] = init
	s.runtimesMu.Unlock()

	rt := s.buildSessionRuntime(meta)

	s.runtimesMu.Lock()
	if s.deleting[id] {
		if rt.agent != nil {
			rt.agent.EndSession("other")
		}
		init.rt, init.err = nil, errcode.New(errcode.ErrSessionDoesNotExist)
		delete(s.runtimeInits, id)
		close(init.done)
		s.runtimesMu.Unlock()
		return nil, init.err
	}
	if s.runtimes == nil {
		s.runtimes = make(map[string]*sessionRuntime)
	}
	s.runtimes[id] = rt
	init.rt = rt
	delete(s.runtimeInits, id)
	close(init.done)
	s.runtimesMu.Unlock()
	return rt, nil
}

// buildSessionRuntime 构造单个会话的 Agent、Hook、计划存储与回合执行器（不持全局锁）。
func (s *System) buildSessionRuntime(meta session.SessionMeta) *sessionRuntime {
	id := meta.ID
	ws := workspace.Static(meta.WorkDir)
	approvals := s.approvalStore(id)
	var guard hooks.PreToolUseHook
	if meta.Worktree != nil {
		guard = worktreeGuard(meta.Worktree.RepoRoot, meta.WorkDir)
	}
	hookSys := buildHooksWith(s.cfg, s.sw, ws, approvals, guard, s.log)
	hookSys.RegisterUserPromptSubmit(hooks.NewContextInjectHook(ws, s.log))
	hookSys.SetAsker(func(ctx context.Context, req hooks.PermissionRequest) hooks.PermissionDecision {
		req.SessionID = id
		return s.invokePermissionAsker(ctx, req)
	})
	hookSys.SetUserAsker(func(ctx context.Context, q hooks.UserQuestion) hooks.UserAnswer {
		q.SessionID = id
		return s.invokeUserAsker(ctx, q)
	})
	todoStore := plan.NewStore()
	ag := agent.NewAgent(agent.Params{
		Cfg:          s.cfg,
		Tools:        s.tools,
		Hooks:        hookSys,
		Catalog:      s.skills,
		Memory:       s.memory,
		Soul:         s.soul,
		Workspace:    ws,
		DataDir:      s.dataDir,
		Artifacts:    s.artifacts,
		MCP:          s.mcp,
		Todos:        todoStore,
		Sessions:     s.sessions,
		Subagents:    s.userSubagents,
		Health:       s.modelHealth,
		SessionID:    meta.ID,
		SessionTitle: meta.Title,
		Log:          s.log,
	})
	attachMainOnlyTools(ag, s.memory, askUserAdapter(hookSys))
	if s.cron != nil {
		// 定时任务工具绑定当前会话所属工作区，确保 Agent 创建的任务归属正确。
		ag.RegisterTool(tools.NewCreateScheduleTaskTool(s.cron).WithWorkspace(meta.WorkspaceID))
	}
	ag.SetOnEvent(func(e agent.AgentEvent) { s.emitEvent(e) })
	ag.Start()
	return &sessionRuntime{
		agent:   ag,
		todos:   todoStore,
		hooks:   hookSys,
		workDir: meta.WorkDir,
		engine:  NewTurnEngine(TurnDeps{Ctx: s.ctx, Agent: ag, Todos: todoStore, Log: s.log}),
	}
}

// approvalStore 返回会话级持久（进程内）审批存储；运行时重建后「本会话允许」仍有效。
func (s *System) approvalStore(id string) *hooks.ApprovalStore {
	s.approvalsMu.Lock()
	defer s.approvalsMu.Unlock()
	if s.approvals == nil {
		s.approvals = make(map[string]*hooks.ApprovalStore)
	}
	store := s.approvals[id]
	if store == nil {
		store = hooks.NewApprovalStore()
		s.approvals[id] = store
	}
	store.SetSession(id)
	return store
}

func (s *System) dropApprovalStore(id string) {
	s.approvalsMu.Lock()
	if store := s.approvals[id]; store != nil {
		store.DropSession(id)
		delete(s.approvals, id)
	}
	s.approvalsMu.Unlock()
}

// forEachRuntime 对当前所有活跃运行时执行 fn。
func (s *System) forEachRuntime(fn func(*sessionRuntime)) {
	s.runtimesMu.Lock()
	rts := make([]*sessionRuntime, 0, len(s.runtimes))
	for _, rt := range s.runtimes {
		rts = append(rts, rt)
	}
	s.runtimesMu.Unlock()
	for _, rt := range rts {
		fn(rt)
	}
}

// applyConfigToRuntimes 让所有活跃运行时立即应用最新配置（模型、工具开关等）。
func (s *System) applyConfigToRuntimes() {
	s.forEachRuntime(func(rt *sessionRuntime) { rt.agent.ApplyConfig() })
}

// refreshRuntimesContext 刷新所有活跃运行时的系统提示上下文。
func (s *System) refreshRuntimesContext() {
	s.forEachRuntime(func(rt *sessionRuntime) { rt.agent.RefreshContext() })
}

// allRuntimesIdle 检查全部运行时是否空闲；全部空闲时返回一个一次性释放函数。
// 用于备份导入等需要全局暂停的管理操作。
func (s *System) allRuntimesIdle() (func(), bool) {
	s.runtimesMu.Lock()
	defer s.runtimesMu.Unlock()
	if len(s.runtimeInits) > 0 || len(s.deleting) > 0 {
		return nil, false
	}
	releases := make([]func(), 0, len(s.runtimes))
	for _, rt := range s.runtimes {
		release, ok := rt.engine.TryLockIdle()
		if !ok {
			for _, r := range releases {
				r()
			}
			return nil, false
		}
		releases = append(releases, release)
	}
	return func() {
		for _, r := range releases {
			r()
		}
	}, true
}

// emitEvent 统一事件出口：补齐会话 ID、推进状态版本后投递给 UI。
// 纯流式增量不推进版本（避免流式期间快照 seqlock 反复失败丢帧）。
func (s *System) emitEvent(e agent.AgentEvent) {
	ev := toAgentEvent(e)
	switch e.Kind {
	case agent.EventTextDelta, agent.EventReasoningDelta:
		ev.Version = s.stateVersion.Load()
	default:
		ev.Version = s.bumpStateVersion()
	}
	s.eventMu.RLock()
	sink := s.eventSink
	s.eventMu.RUnlock()
	if sink != nil {
		sink(ev)
	}
}

// SetOnEvent 注册全局事件回调；各会话运行时的 Agent 事件统一经此转发。
func (s *System) SetOnEvent(fn func(AgentEvent)) {
	s.eventMu.Lock()
	s.eventSink = fn
	s.eventMu.Unlock()
}

// invokePermissionAsker 调用 UI 注册的权限询问通道；未注册时安全拒绝。
func (s *System) invokePermissionAsker(ctx context.Context, req hooks.PermissionRequest) hooks.PermissionDecision {
	s.askerMu.RLock()
	fn := s.permissionAsker
	s.askerMu.RUnlock()
	if fn == nil {
		return hooks.PermissionDeny
	}
	s.noteAttention(req.SessionID, 1)
	defer s.noteAttention(req.SessionID, -1)
	return fn(ctx, req)
}

// invokeUserAsker 调用 UI 注册的提问通道；未注册时返回取消并降级。
func (s *System) invokeUserAsker(ctx context.Context, q hooks.UserQuestion) hooks.UserAnswer {
	s.askerMu.RLock()
	fn := s.userAsker
	s.askerMu.RUnlock()
	if fn == nil {
		return hooks.UserAnswer{Cancelled: true}
	}
	s.noteAttention(q.SessionID, 1)
	defer s.noteAttention(q.SessionID, -1)
	return fn(ctx, q)
}

// SetPermissionAsker 注册权限确认通道（全局路由，请求携带 SessionID）。
func (s *System) SetPermissionAsker(fn PermissionAsker) {
	s.askerMu.Lock()
	s.permissionAsker = fn
	s.askerMu.Unlock()
}

// SetUserAsker 注册用户提问通道（全局路由，问题携带 SessionID）。
func (s *System) SetUserAsker(fn UserAsker) {
	s.askerMu.Lock()
	s.userAsker = fn
	s.askerMu.Unlock()
}

// attachMainOnlyTools 给一个主会话 Agent 挂载只属于主 Agent 的交互工具。
// spawn_subagent 由 agent.NewAgent 自动绑定到本 Agent 实例。
func attachMainOnlyTools(ag *agent.Agent, memSys *memory.MemorySystem, askUser tools.AskUserFunc) {
	if memSys != nil {
		ag.RegisterTool(tools.NewMemoryWriteTool(memSys))
		ag.RegisterTool(tools.NewMemoryReadTool(memSys))
	}
	ag.RegisterTool(tools.NewAskUserTool(askUser))
}

// peekRuntime 返回已存在的会话运行实例（不存在返回 nil，不创建）。
func (s *System) peekRuntime(id string) *sessionRuntime {
	s.runtimesMu.Lock()
	defer s.runtimesMu.Unlock()
	return s.runtimes[id]
}

// runtimeInitializing 报告指定会话是否正在初始化运行时。
func (s *System) runtimeInitializing(id string) bool {
	s.runtimesMu.Lock()
	defer s.runtimesMu.Unlock()
	return s.runtimeInits[id] != nil
}

// runtimeDeleting 报告指定会话是否正在删除（含 worktree 清理阶段）。
func (s *System) runtimeDeleting(id string) bool {
	s.runtimesMu.Lock()
	defer s.runtimesMu.Unlock()
	return s.deleting[id]
}

// runtimeBusy 报告指定会话是否有回合进行中。
func (s *System) runtimeBusy(id string) bool {
	rt := s.peekRuntime(id)
	if rt == nil {
		return false
	}
	release, ok := rt.engine.TryLockIdle()
	if ok {
		release()
		return false
	}
	return true
}

// noteAttention 记录/清除会话的待人工处理计数（权限确认、用户提问）。
func (s *System) noteAttention(sessionID string, delta int) {
	if sessionID == "" {
		return
	}
	s.pendingMu.Lock()
	if s.pendingAttention == nil {
		s.pendingAttention = make(map[string]int)
	}
	s.pendingAttention[sessionID] += delta
	if s.pendingAttention[sessionID] <= 0 {
		delete(s.pendingAttention, sessionID)
	}
	s.pendingMu.Unlock()
	s.bumpStateVersion()
}
