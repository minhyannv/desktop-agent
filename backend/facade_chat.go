package backend

import (
	"context"
	"sort"
	"time"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/artifact"
	"desktop-agent/backend/config"
	"desktop-agent/backend/errcode"
	"desktop-agent/backend/session"
	"desktop-agent/backend/worktree"
)

// Submit 向指定会话提交一次用户输入并异步执行回合。
func (s *System) Submit(sessionID, input string) bool {
	defer s.bumpStateVersion()
	rt, err := s.runtimeFor(sessionID)
	if err != nil {
		s.logger().Warn("submit: runtime unavailable", "session", sessionID, "error", err)
		return false
	}
	return rt.engine.SubmitTurn(s.expandSlashInput(input), input, nil)
}

// Steer 向指定运行中的会话回合插入引导消息（steering）。
func (s *System) Steer(sessionID, input string) error {
	defer s.bumpStateVersion()
	rt, err := s.runtimeFor(sessionID)
	if err != nil {
		return errcode.New(errcode.ErrThereIsNoTurnInProgress)
	}
	return rt.engine.SteerDisplay(s.expandSlashInput(input), input)
}

// SendQueuedNow 把指定会话当前回合排队中的插话立即作为下一回合发送。
func (s *System) SendQueuedNow(sessionID string, displays []string) ([]string, error) {
	defer s.bumpStateVersion()
	rt, err := s.runtimeFor(sessionID)
	if err != nil {
		return nil, errcode.New(errcode.ErrThereIsNoTurnInProgress)
	}
	return rt.engine.SendQueuedNow(displays)
}

// ContextUsage 返回指定会话的上下文占用快照。
// 已有运行实例时直接读实时快照；尚未创建运行时的历史会话直接读会话索引中
// 最后一次回合写入的 ContextTokens，再按当前会话模型的上下文窗口计算百分比。
func (s *System) ContextUsage(sessionID string) ContextUsage {
	if rt := s.peekRuntime(sessionID); rt != nil {
		return rt.agent.ContextUsage()
	}
	if s.sessions == nil || sessionID == "" {
		return ContextUsage{}
	}
	meta, ok := s.sessions.GetMeta(sessionID)
	if !ok {
		return ContextUsage{}
	}
	window := config.DefaultModelContextWindow
	if s.cfg != nil {
		if m, ok := s.cfg.SessionModelConfig(sessionID); ok && m.ContextWindow > 0 {
			window = m.ContextWindow
		}
	}
	return agent.ContextUsageFromTokens(meta.ContextTokens, window, false)
}

// HistoryTurns 返回指定会话跨重启持久化的回合摘要（时间正序，最新在后）。
func (s *System) HistoryTurns(sessionID string) []TurnSummary {
	if rt := s.peekRuntime(sessionID); rt != nil {
		return rt.agent.HistoryTurns()
	}
	if turns, ok := s.loadSessionFromStore(sessionID); ok {
		return turns
	}
	return []TurnSummary{}
}

// loadSessionFromStore 从会话存储读取基线历史（不创建运行时）。
func (s *System) loadSessionFromStore(sessionID string) ([]TurnSummary, bool) {
	if s.sessions == nil || sessionID == "" {
		return nil, false
	}
	if _, ok := s.sessions.GetMeta(sessionID); !ok {
		return nil, false
	}
	_, turns := s.sessions.Load(sessionID)
	return turns, true
}

// ListSessions 返回全部已绑定工作区的会话元数据（按更新时间倒序，最新在前）。
func (s *System) ListSessions() []SessionMeta {
	if s.sessions == nil {
		return []SessionMeta{}
	}
	all := s.sessions.LoadIndex()
	out := make([]SessionMeta, 0, len(all))
	for _, m := range all {
		if m.WorkDir == "" {
			continue // 无兼容旧数据：未绑定工作目录的旧索引项不再展示
		}
		out = append(out, m)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].UpdatedAt > out[j].UpdatedAt })
	return out
}

// NewSession 在工作区下创建新任务（空会话），Git 工作区按 isolate 决定是否创建 worktree。
func (s *System) NewSession(workspaceID string, isolate bool) (SessionMeta, error) {
	defer s.bumpStateVersion()
	if s.registry == nil || s.sessions == nil {
		return SessionMeta{}, errcode.New(errcode.ErrWorkspaceIsNotInitialized)
	}
	ws, ok := s.registry.Get(workspaceID)
	if !ok {
		return SessionMeta{}, errcode.New(errcode.ErrWorkspaceNotFound)
	}
	id := session.NewSessionID()
	meta := SessionMeta{
		ID:          id,
		Title:       "",
		UpdatedAt:   time.Now().Unix(),
		WorkspaceID: ws.ID,
		WorkDir:     ws.Path,
	}
	var worktreeInfo worktree.Info
	hasWorktree := false
	if isolate {
		repoRoot, detectedGit := worktree.Detect(ws.Path)
		if !detectedGit {
			return SessionMeta{}, errcode.New(errcode.ErrWorkspaceIsNotAGitRepository)
		}
		info, err := worktree.Create(repoRoot, ws.Path, s.worktreeRoot, id, s.dataDir)
		if err != nil {
			return SessionMeta{}, err
		}
		worktreeInfo = info
		hasWorktree = true
		meta.WorkDir = info.WorkDir
		meta.Worktree = &session.WorktreeMeta{
			RepoRoot: info.RepoRoot,
			Path:     info.Path,
			Branch:   info.Branch,
			BaseSHA:  info.BaseSHA,
			Subdir:   info.Subdir,
		}
	}
	if !s.sessions.Create(meta) {
		if hasWorktree {
			if err := worktree.Remove(worktreeInfo, true); err != nil {
				s.logger().Warn("new session: rollback worktree failed", "session", id, "error", err)
			}
		}
		return SessionMeta{}, errcode.New(errcode.ErrFailedToCreateSession)
	}
	s.logger().Info("session created", "id", id, "workspace", ws.ID, "workDir", meta.WorkDir, "isolated", isolate)
	return meta, nil
}

// beginDelete 预检会话空闲并原子标记 deleting、摘除运行时，阻止并发提交/删除。
// 若同一会话正在初始化运行时，先等待初始化完成后再检查是否空闲。
func (s *System) beginDelete(id string) (*sessionRuntime, error) {
	for {
		s.runtimesMu.Lock()
		if s.deleting[id] {
			s.runtimesMu.Unlock()
			return nil, errcode.New(errcode.ErrSessionDoesNotExist)
		}
		if init := s.runtimeInits[id]; init != nil {
			s.runtimesMu.Unlock()
			<-init.done
			continue
		}
		rt := s.runtimes[id]
		if rt != nil {
			release, ok := rt.engine.TryLockIdle()
			if !ok {
				s.runtimesMu.Unlock()
				return nil, errcode.New(errcode.ErrSessionHasRunningTask)
			}
			release()
		}
		if s.deleting == nil {
			s.deleting = make(map[string]bool)
		}
		s.deleting[id] = true
		if rt != nil {
			delete(s.runtimes, id)
		}
		s.runtimesMu.Unlock()
		return rt, nil
	}
}

func (s *System) finishDelete(id string) {
	s.runtimesMu.Lock()
	delete(s.deleting, id)
	s.runtimesMu.Unlock()
}

// abortDelete 回滚删除标记并恢复原运行时（worktree 删除失败时会话仍保留）。
func (s *System) abortDelete(id string, rt *sessionRuntime) {
	s.runtimesMu.Lock()
	if rt != nil {
		if s.runtimes == nil {
			s.runtimes = make(map[string]*sessionRuntime)
		}
		s.runtimes[id] = rt
	}
	delete(s.deleting, id)
	s.runtimesMu.Unlock()
}

// DeleteSession 删除会话记录、产物与 worktree（分支保留）。
// 运行中拒绝删除；worktree 有未提交改动且 force=false 时拒绝删除；
// worktree 删除失败时回滚删除标记并保留会话，避免出现「会话没了、目录还在」。
func (s *System) DeleteSession(id string, force bool) error {
	defer s.bumpStateVersion()
	if s.sessions == nil {
		return errcode.New(errcode.ErrSessionDoesNotExist)
	}
	meta, ok := s.sessions.GetMeta(id)
	if !ok {
		return errcode.New(errcode.ErrSessionDoesNotExist)
	}
	rt, err := s.beginDelete(id)
	if err != nil {
		return err
	}
	if info, ok := worktreeInfoFromMeta(meta); ok {
		if err := worktree.Remove(info, force); err != nil {
			s.abortDelete(id, rt)
			return err
		}
	}
	if rt != nil && rt.agent != nil {
		rt.agent.EndSession("other")
	}
	s.sessions.DeleteIndex(id)
	s.sessions.Remove(id)
	s.dropApprovalStore(id)
	if s.cfg != nil {
		s.cfg.DropSessionModel(id)
	}
	if s.artifacts != nil {
		_ = s.artifacts.DeleteSessionArtifacts(context.Background(), artifact.Info{SessionID: id})
	}
	s.finishDelete(id)
	return nil
}

// SessionModel 返回指定会话生效模型（含会话覆盖；空 = 跟随全局当前模型）。
func (s *System) SessionModel(sessionID string) string {
	if s.cfg == nil {
		return ""
	}
	return s.cfg.SessionModel(sessionID)
}

// SetSessionModel 设置指定会话的模型覆盖（空或等于全局当前模型则清除覆盖）。
func (s *System) SetSessionModel(sessionID, name string) error {
	defer s.bumpStateVersion()
	if s.cfg == nil {
		return errcode.Errorf(errcode.ErrAgentIsNotInitialized)
	}
	if err := s.cfg.SetSessionModel(sessionID, name); err != nil {
		return err
	}
	if rt := s.peekRuntime(sessionID); rt != nil {
		rt.agent.ApplyConfig()
	}
	s.logConfigUpdated("setSessionModel", "session", sessionID, "model", name)
	return nil
}

// ModelHealth 返回模型运行时健康状态快照。
func (s *System) ModelHealth() []ModelHealthInfo {
	if s == nil || s.cfg == nil {
		return nil
	}
	return s.modelHealth.Snapshot(s.cfg.LLMInfo().Models)
}

// TestModel 用给定模型配置（可未保存）做连通性测试。
func (s *System) TestModel(entry ModelEntry) error { return probeModel(s.ctx, entry) }

// FetchModelList 从 OpenAI 兼容端点的 /models 拉取模型 ID 列表。
func (s *System) FetchModelList(entry ModelEntry) ([]string, error) {
	return fetchModelList(s.ctx, entry)
}

// ListTodos 返回指定会话的计划快照；无运行时读最后回合保存的 todo。
func (s *System) ListTodos(sessionID string) []Todo {
	if rt := s.peekRuntime(sessionID); rt != nil {
		return rt.todos.Snapshot()
	}
	if turns, ok := s.loadSessionFromStore(sessionID); ok && len(turns) > 0 {
		return append([]Todo(nil), turns[len(turns)-1].Todos...)
	}
	return []Todo{}
}

// Cancel 请求中断指定会话当前进行中的回合（幂等；无回合时为空操作）。
func (s *System) Cancel(sessionID string) {
	defer s.bumpStateVersion()
	if rt := s.peekRuntime(sessionID); rt != nil {
		rt.engine.Cancel()
	}
}
