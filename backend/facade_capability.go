package backend

import (
	"sort"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/config"
	"desktop-agent/backend/errcode"
)

func (s *System) ListTools() []ToolInfo {
	infos := s.allToolInfos()
	for i := range infos {
		infos[i].Enabled = s.cfg.IsToolEnabled(infos[i].Name)
	}
	return infos
}

// allToolInfos 合并共享工具表与主 Agent 工具表（去重，按名称排序）。
func (s *System) allToolInfos() []ToolInfo {
	byName := make(map[string]ToolInfo)
	for _, info := range s.tools.Snapshot() {
		byName[info.Name] = info
	}
	if s.agent != nil {
		for _, info := range s.agent.ToolInfos() {
			byName[info.Name] = info
		}
	}
	out := make([]ToolInfo, 0, len(byName))
	for _, info := range byName {
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// ListMCPServers 返回全部已配置 MCP 服务器的状态快照（按名称排序）。
func (s *System) ListMCPServers() []MCPServerStatus {
	return s.mcp.ServerStatuses()
}

// ListSkills 返回全部技能的只读快照（名称 + 描述，按名称排序）。
func (s *System) ListSkills() []SkillEntry { return s.skills.Entries() }

// ListSubagentTools 返回子代理可用的内置工具名快照（来自子代理工具注册表，按名称排序）。
func (s *System) ListSubagentTools() []string {
	if s.agent == nil {
		return []string{}
	}
	return s.agent.SubagentToolNames()
}

// ListSubagents 返回全部用户自定义具名子代理定义（按名称排序）。
func (s *System) ListSubagents() []SubagentDef {
	if s.cfg == nil {
		return []SubagentDef{}
	}
	out := s.cfg.Subagents()
	if out == nil {
		return []SubagentDef{}
	}
	return out
}

// DefaultSubagent 返回内置默认子代理配置（含默认模型与可编辑的描述/提示/工具/轮次上限）。
func (s *System) DefaultSubagent() SubagentDef {
	if s.cfg == nil {
		return SubagentDef{
			Name:        config.DefaultSubagentName,
			Description: config.DefaultSubagentDescription,
			Prompt:      config.DefaultSubagentPrompt,
		}
	}
	return s.cfg.DefaultSubagent()
}

// SaveDefaultSubagent 保存内置默认子代理配置（名称固定 default，不可删除）。
func (s *System) SaveDefaultSubagent(def SubagentDef) error {
	defer s.bumpStateVersion()

	if s.cfg == nil {
		return errcode.Errorf(errcode.ErrConfigurationIsNotInitialized)
	}
	if err := s.cfg.SaveDefaultSubagent(def); err != nil {
		return err
	}
	if s.agent != nil {
		s.agent.RefreshContext()
		s.agent.ApplyConfig()
	}
	s.logConfigUpdated("saveDefaultSubagent", "subagent", config.DefaultSubagentName)
	return nil
}

// SaveSubagent 新增或按名称覆盖一条用户自定义子代理定义并落盘。
func (s *System) SaveSubagent(def SubagentDef) error {
	defer s.bumpStateVersion()

	if s.cfg == nil {
		return errcode.Errorf(errcode.ErrConfigurationIsNotInitialized)
	}
	if err := s.cfg.SaveSubagent(def); err != nil {
		return err
	}
	if s.agent != nil {
		s.agent.RefreshContext()
	}
	s.logConfigUpdated("saveSubagent", "subagent", def.Name)
	return nil
}

// DeleteSubagent 删除一条用户自定义子代理定义并落盘。
func (s *System) DeleteSubagent(name string) error {
	defer s.bumpStateVersion()

	if s.cfg == nil {
		return errcode.Errorf(errcode.ErrConfigurationIsNotInitialized)
	}
	if err := s.cfg.DeleteSubagent(name); err != nil {
		return err
	}
	if s.agent != nil {
		s.agent.RefreshContext()
	}
	s.logConfigUpdated("deleteSubagent", "subagent", name)
	return nil
}

// GetMemory 返回整份记忆内容（MEMORY.md 纯文本）；未设置时为空串。
func (s *System) GetMemory() string { return s.memory.Read() }

// MemoryEnabled 返回记忆功能总开关当前状态。
func (s *System) MemoryEnabled() bool { return s.cfg.MemoryEnabled() }

// SetMemoryEnabled 更新记忆功能总开关并落盘。
// 先切内存（主代理与 cron 共享同一 MemorySystem，即时生效）再落盘：
// 写盘失败时本进程内已生效，与 SetSensitiveWordEnabled 同口径。
func (s *System) SetMemoryEnabled(enabled bool) error {
	defer s.bumpStateVersion()

	// 配置先落盘（Config 写盘失败自动回滚内存），成功后才切换运行时开关，保证三者一致。
	if err := s.cfg.SetMemoryEnabled(enabled); err != nil {
		return err
	}
	s.memory.SetEnabled(enabled)
	if s.agent != nil {
		s.agent.RefreshContext()
	}
	s.logConfigUpdated("setMemoryEnabled", "enabled", enabled)
	return nil
}

// WriteMemory 覆盖整份记忆（UI 编辑入口）；空内容清除记忆文件。
// 成功后刷新系统提示上下文：记忆变化即时反映到下一回合。
func (s *System) WriteMemory(content string) error {
	defer s.bumpStateVersion()

	if err := s.memory.Save(content); err != nil {
		return err
	}
	// 成功后才记日志：写失败时不得谎报成功。
	s.logger().Info("memory written")
	s.agent.RefreshContext()
	return nil
}

// GetSoul 返回当前人格设定（SOUL.md）内容；未设置时为空串。
func (s *System) GetSoul() string {
	if s.soul == nil {
		return ""
	}
	return s.soul.Read()
}

// WriteSoul 保存人格设定（UI 编辑入口）；空内容清除人格文件。
// 成功后刷新系统提示上下文，下一回合立即生效。
func (s *System) WriteSoul(content string) error {
	if s.soul == nil {
		return errcode.Errorf(errcode.ErrPersonaSettingsAreNotInitialized)
	}
	if err := s.soul.Save(content); err != nil {
		return err
	}
	defer s.bumpStateVersion()
	if s.agent != nil {
		s.agent.RefreshContext()
	}
	s.logger().Info("soul updated", "bytes", len(content))
	return nil
}

// SetURLOpener 注册打开外部链接的回调（MCP OAuth 浏览器授权经此前端打开系统浏览器）。
func (s *System) SetURLOpener(fn func(string)) {
	if s.mcp != nil {
		s.mcp.SetURLOpener(fn)
	}
}

// SetOnEvent 注册 agent 回合事件回调（见 agent.Agent.SetOnEvent）。
func (s *System) SetOnEvent(fn func(AgentEvent)) {
	if fn == nil {
		s.agent.SetOnEvent(nil)
		return
	}
	s.agent.SetOnEvent(func(e agent.AgentEvent) {
		ev := toAgentEvent(e)
		// 纯流式增量（每个 token 都可能一条）不改变列表/配置/运行态快照结构：
		// 不推进全局状态版本，否则前端快照采集的 v1==v2 seqlock 会在流式期间反复失败丢帧。
		switch e.Kind {
		case agent.EventTextDelta, agent.EventReasoningDelta:
			ev.Version = s.stateVersion.Load()
		default:
			// 其余事件先推进状态版本再投递：前端收到事件时本地记录的版本号不早于该事件对应的状态。
			ev.Version = s.bumpStateVersion()
		}
		fn(ev)
	})
}

// Cancel 请求中断当前进行中的回合（幂等；无回合时为空操作）。
func (s *System) Cancel() {
	defer s.bumpStateVersion()
	s.engine.Cancel()
}

// Config 返回 UI 展示用的配置快照。
