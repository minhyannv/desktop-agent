package backend

import (
	"context"
	"encoding/json"
	"strings"

	"desktop-agent/backend/artifact"
	"desktop-agent/backend/errcode"
	"desktop-agent/backend/fileutil"
)

func (s *System) Submit(input string) bool {
	defer s.bumpStateVersion()
	return s.engine.SubmitTurn(s.expandSlashInput(input), input, nil)
}

// Steer 向当前运行中的回合插入引导消息（steering，见 TurnEngine.Steer）。
func (s *System) Steer(input string) error {
	defer s.bumpStateVersion()
	return s.engine.SteerDisplay(s.expandSlashInput(input), input)
}

// SendQueuedNow 把当前回合排队中的插话立即作为下一回合发送。
func (s *System) SendQueuedNow(displays []string) ([]string, error) {
	defer s.bumpStateVersion()
	return s.engine.SendQueuedNow(displays)
}

// SetPermissionAsker 注册权限确认通道（转发 hooks.HookSystem.SetAsker）。
// fn 由回合 goroutine 阻塞调用，直至用户在 UI 完成决策；
// 未注册时权限 hook 安全拒绝所有需确认的操作。
func (s *System) SetPermissionAsker(fn PermissionAsker) { s.hooks.SetAsker(fn) }

// SetUserAsker 注册用户提问通道（转发 hooks.HookSystem.SetUserAsker）。
// fn 由回合 goroutine 阻塞调用，直至用户在 UI 点选或关闭弹窗；
// 未注册时 ask_user 明确降级为「无法询问」，绝不阻塞无人值守回合。
func (s *System) SetUserAsker(fn UserAsker) { s.hooks.SetUserAsker(fn) }

// ContextUsage 返回当前上下文占用快照（token 估算 + 压缩状态）。
func (s *System) ContextUsage() ContextUsage { return s.agent.ContextUsage() }

// HistoryTurns 返回跨重启持久化的回合摘要（时间正序，最新在后）。
func (s *System) HistoryTurns() []TurnSummary { return s.agent.HistoryTurns() }

// ListSessions 返回全部会话元数据（按更新时间倒序，最新在前）。
func (s *System) ListSessions() []SessionMeta { return s.agent.ListSessions() }

// SessionID 返回后端当前会话 ID（删除当前会话后自动切换等场景的权威来源）。
func (s *System) SessionID() string { return s.agent.SessionID() }

// NewSession 新建一个空会话并切换过去（清空 agent 内存历史），返回新会话 ID。
// 会话级审批记忆随之切到新会话名下（新会话没有任何已批准项）。
// 回合进行中（含 Submit 已派发但 goroutine 尚未进入 Run 的窗口）返回空字符串。
func (s *System) NewSession() string {
	defer s.bumpStateVersion()

	if s.engine != nil {
		release, ok := s.engine.TryLockIdle()
		if !ok {
			return ""
		}
		defer release()
	}
	id := s.agent.NewSession()
	if id != "" {
		s.hooks.SetSession(id)
	}
	return id
}

// SwitchSession 切换当前会话：重置 agent 内部历史并加载目标会话；不存在返回 false。
// 会话级审批记忆按会话隔离：目标会话此前批准过的对象仍然有效。
func (s *System) SwitchSession(id string) bool {
	defer s.bumpStateVersion()

	if s.engine != nil {
		release, ok := s.engine.TryLockIdle()
		if !ok {
			return false
		}
		defer release()
	}
	if !s.agent.SwitchSession(id) {
		return false
	}
	s.hooks.SetSession(id)
	return true
}

// DeleteSession 删除会话目录与索引记录；删除当前会话时自动切到最近会话。不存在返回 false。
// 被删会话的审批记忆一并丢弃。
func (s *System) DeleteSession(id string) bool {
	defer s.bumpStateVersion()

	if s.engine != nil {
		release, ok := s.engine.TryLockIdle()
		if !ok {
			return false
		}
		defer release()
	}
	if !s.agent.DeleteSession(id) {
		return false
	}
	s.hooks.DropSession(id)
	s.cfg.DropSessionModel(id)
	if s.usage != nil {
		s.usage.DeleteSession(id)
	}
	if s.artifacts != nil {
		_ = s.artifacts.DeleteSessionArtifacts(context.Background(), artifact.Info{SessionID: id})
	}
	s.hooks.SetSession(s.agent.SessionID())
	return true
}

// SessionModel 返回当前会话生效模型。
func (s *System) SessionModel() string {
	if s.agent == nil || s.cfg == nil {
		return ""
	}
	return s.cfg.SessionModel(s.agent.SessionID())
}

// SetSessionModel 设置当前会话的模型覆盖（空或等于全局当前模型则清除覆盖）。
func (s *System) SetSessionModel(name string) error {
	defer s.bumpStateVersion()

	if s.agent == nil || s.cfg == nil {
		return errcode.Errorf(errcode.ErrAgentIsNotInitialized)
	}
	if err := s.cfg.SetSessionModel(s.agent.SessionID(), name); err != nil {
		return err
	}
	s.agent.ApplyConfig()
	s.logConfigUpdated("setSessionModel", "session", s.agent.SessionID(), "model", name)
	return nil
}

// SetModelRouting 保存辅助模型、默认子代理模型与失败回退链。
func (s *System) SetModelRouting(utility, subagent string, fallbacks []string) error {
	defer s.bumpStateVersion()

	if err := s.cfg.SetModelRouting(utility, subagent, fallbacks); err != nil {
		return err
	}
	s.agent.ApplyConfig()
	s.logConfigUpdated("setModelRouting", "utility", utility, "subagent", subagent, "fallbacks", len(fallbacks))
	return nil
}

// SetDefaultSubagentModel 保存默认子代理模型（子代理页内置默认子代理卡片使用），
// 只更新该字段，辅助模型与失败回退链保持不变。
func (s *System) SetDefaultSubagentModel(model string) error {
	defer s.bumpStateVersion()

	if err := s.cfg.SetSubagentModel(model); err != nil {
		return err
	}
	s.agent.ApplyConfig()
	s.logConfigUpdated("setDefaultSubagentModel", "subagent", model)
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

// ExportUsage 导出当前用量统计快照为 JSON 文件。
func (s *System) ExportUsage(path string) error {
	if strings.TrimSpace(path) == "" {
		return errcode.Errorf(errcode.ErrNoExportPathSpecified)
	}
	snap := s.UsageStats()
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	return fileutil.WriteFile(path, append(data, '\n'))
}

// RenameSession 重命名会话标题（仅改索引元数据）。标题为空或会话不存在返回 false。
func (s *System) RenameSession(id, title string) bool {
	defer s.bumpStateVersion()

	return s.agent.RenameSession(id, title)
}

// ListTodos 返回 agent 当前计划快照（todo_write 写入的待办列表）。
func (s *System) ListTodos() []Todo { return s.todos.Snapshot() }

// ListCronJobs 返回全部 cron 任务（按 ID 排序）。
