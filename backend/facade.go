package backend

import (
	"desktop-agent/backend/agent"
	"desktop-agent/backend/config"
	"desktop-agent/backend/cron"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/mailer"
	"desktop-agent/backend/mcp"
	"desktop-agent/backend/memory"
	"desktop-agent/backend/session"
	"desktop-agent/backend/skill"
	"desktop-agent/backend/tools"
	"log/slog"
	"runtime"
)

// 本文件是 System 对 UI 的门面层：前端（frontend.Backend 接口）只依赖
// 这些稳定入口，不直接触碰 System 的内部组件装配。

// Submit 尝试开始一个异步 agent 回合（见 TurnEngine.Submit）。
func (s *System) Submit(input string) bool { return s.Engine.Submit(input) }

// SetPermissionAsker 注册权限确认通道（转发 hooks.HookSystem.SetAsker）。
// fn 由回合 goroutine 阻塞调用，直至用户在 UI 完成决策；
// 未注册时权限 hook 安全拒绝所有需确认的操作。
func (s *System) SetPermissionAsker(fn hooks.PermissionAsker) { s.Hooks.SetAsker(fn) }

// LastAssistantText 返回对话历史中最近一条助手文本回复（无则空串）。
func (s *System) LastAssistantText() string { return s.Agent.LastAssistantText() }

// ContextUsage 返回当前上下文占用快照（token 估算 + 压缩状态）。
func (s *System) ContextUsage() agent.ContextUsage { return s.Agent.ContextUsage() }

// HistoryTurns 返回跨重启持久化的回合摘要（时间正序，最新在后）。
func (s *System) HistoryTurns() []session.TurnSummary { return s.Agent.HistoryTurns() }

// ListSessions 返回全部会话元数据（按更新时间倒序，最新在前）。
func (s *System) ListSessions() []session.SessionMeta { return s.Agent.ListSessions() }

// SessionID 返回后端当前会话 ID（删除当前会话后自动切换等场景的权威来源）。
func (s *System) SessionID() string { return s.Agent.SessionID() }

// NewSession 新建一个空会话并切换过去（清空 agent 内存历史），返回新会话 ID。
func (s *System) NewSession() string { return s.Agent.NewSession() }

// SwitchSession 切换当前会话：重置 agent 内部历史并加载目标会话；不存在返回 false。
func (s *System) SwitchSession(id string) bool { return s.Agent.SwitchSession(id) }

// DeleteSession 删除会话目录与索引记录；删除当前会话时自动切到最近会话。不存在返回 false。
func (s *System) DeleteSession(id string) bool { return s.Agent.DeleteSession(id) }

// ListTodos 返回 agent 当前计划快照（todo_write 写入的待办列表）。
func (s *System) ListTodos() []tools.Todo { return s.Todos.Snapshot() }

// ListCronJobs 返回全部 cron 任务（按 ID 排序）。
func (s *System) ListCronJobs() []cron.CronJob { return s.Cron.Jobs() }

// CreateCronJob 手动创建一个定时任务（cron 表达式非法时返回错误）。
// opts 覆盖周期性 / 超时 / 重叠策略 / 完成通知，面板与 LLM 工具共用同一套语义。
func (s *System) CreateCronJob(expr, prompt string, opts cron.JobOptions) (cron.CronJob, error) {
	job, err := s.Cron.ScheduleWithOptions(expr, prompt, opts)
	if err != nil {
		slog.Warn("cron create failed", "expr", expr, "error", err)
		return cron.CronJob{}, err
	}
	slog.Info("cron created", "id", job.ID, "expr", expr)
	return job, nil
}

// UpdateCronJob 修改已有定时任务的表达式、内容与可选行为
// （保任务 ID 与运行状态；落盘持久化）。
// 表达式非法或任务不存在返回错误。
func (s *System) UpdateCronJob(id, expr, prompt string, opts cron.JobOptions) error {
	if _, err := s.Cron.Reschedule(id, expr, prompt, opts); err != nil {
		slog.Warn("cron update failed", "id", id, "expr", expr, "error", err)
		return err
	}
	slog.Info("cron updated", "id", id, "expr", expr)
	return nil
}

// DeleteCronJob 删除一个定时任务；任务不存在返回 false。
func (s *System) DeleteCronJob(id string) bool {
	for _, j := range s.Cron.Jobs() {
		if j.ID == id {
			s.Cron.Cancel(id)
			slog.Info("cron cancelled", "id", id)
			return true
		}
	}
	return false
}

// CronRuns 返回指定定时任务的运行历史（新的在前；独立会话执行的记录落盘于此）。
func (s *System) CronRuns(jobID string) []cron.CronRunRecord { return s.CronR.Runs(jobID) }

// RunCronNow 手动触发一次定时任务（与到点触发同一执行路径）；任务不存在返回 false。
func (s *System) RunCronNow(jobID string) bool { return s.CronR.RunNow(jobID) }

// CronRunning 返回正在执行的定时任务 ID 集合（运行态权威来源；
// 落盘记录仅在结束时写入，进行中状态只能经此查询）。
func (s *System) CronRunning() map[string]bool { return s.CronR.RunningJobs() }

// PauseCronJob 设置定时任务的手动启停状态（面板「停用/启用」；落盘持久化）。
func (s *System) PauseCronJob(jobID string, paused bool) bool {
	return s.Cron.SetPaused(jobID, paused)
}

// CancelCronRun 取消指定任务正在执行中的运行（面板「取消」按钮）。
func (s *System) CancelCronRun(jobID string) bool {
	return s.CronR.CancelRun(jobID)
}

// ListTools 返回已注册工具的只读快照（名称 + 描述 + 启用状态，按名称排序）。
func (s *System) ListTools() []tools.ToolInfo {
	infos := s.Tools.Snapshot()
	for i := range infos {
		infos[i].Enabled = s.Cfg.IsToolEnabled(infos[i].Name)
	}
	return infos
}

// ListMCPServers 返回全部已配置 MCP 服务器的状态快照（按名称排序）。
func (s *System) ListMCPServers() []mcp.MCPServerStatus { return s.MCP.ServerStatuses() }

// ListSkills 返回全部技能的只读快照（名称 + 描述，按名称排序）。
func (s *System) ListSkills() []skill.SkillEntry { return s.Skills.Entries() }

// ListMemories 返回全部记忆文件的元数据快照（按文件名排序）。
func (s *System) ListMemories() []memory.MemoryFile { return s.Memory.ListFiles() }

// GetMemory 返回单个记忆文件的完整内容（编辑用）。
func (s *System) GetMemory(filename string) (memory.MemoryFile, bool) {
	return s.Memory.GetMemory(filename)
}

// WriteMemory 新建或覆盖一个记忆文件（UI 编辑入口）。
// 成功后刷新系统提示上下文：记忆索引变化即时反映到下一回合。
func (s *System) WriteMemory(filename, name, description, body string) (string, error) {
	target, err := s.Memory.SaveMemory(filename, name, description, body)
	if err != nil {
		return target, err
	}
	// 成功后才记日志：写失败时不得谎报成功
	slog.Info("memory written", "name", name, "filename", filename)
	s.Agent.RefreshContext()
	return target, nil
}

// DeleteMemory 删除一个记忆文件（UI 编辑入口）。
// 成功后刷新系统提示上下文（同 WriteMemory）。
func (s *System) DeleteMemory(filename string) error {
	if err := s.Memory.DeleteMemory(filename); err != nil {
		return err
	}
	// 成功后才记日志：删除失败时不得谎报成功
	slog.Info("memory deleted", "filename", filename)
	s.Agent.RefreshContext()
	return nil
}

// SetOnEvent 注册 agent 回合事件回调（见 agent.Agent.SetOnEvent）。
func (s *System) SetOnEvent(fn func(agent.AgentEvent)) { s.Agent.SetOnEvent(fn) }

// Cancel 请求中断当前进行中的回合（幂等；无回合时为空操作）。
func (s *System) Cancel() { s.Engine.Cancel() }

// ModelEntry 是设置页展示 / 编辑的一条模型配置。
// BaseURL / APIKey 必填：每个模型独占自己的连接参数。
type ModelEntry struct {
	Name    string
	BaseURL string
	APIKey  string
}

// ConfigInfo 是 UI 设置页与输入框模型选择器共用的配置快照。
type ConfigInfo struct {
	Models      []ModelEntry // 全部可切换模型
	ActiveModel string       // 当前选中模型名
	Version     string       // 应用版本（构建时注入，缺省 dev）
	GoVersion   string       // Go 运行时版本
	WorkDir     string
	ConfigPath  string             // 配置文件路径
	SMTP        config.SMTPConfig  // 定时任务邮件通知配置（密码原样回显供设置页编辑，界面掩码显示）
	SensitiveWordEnabled bool      // 敏感词检测开关（用户输入命中即拦截）
}

// Config 返回 UI 展示用的配置快照。
func (s *System) Config() ConfigInfo {
	info := s.Cfg.LLMInfo()
	models := make([]ModelEntry, 0, len(info.Models))
	for _, m := range info.Models {
		models = append(models, ModelEntry{Name: m.Name, BaseURL: m.BaseURL, APIKey: m.APIKey})
	}
	return ConfigInfo{
		Models:      models,
		ActiveModel: info.Model,
		Version:     Version,
		GoVersion:   runtime.Version(),
		WorkDir:     s.WorkDir,
		ConfigPath:  s.Cfg.Path(),
		SMTP:        s.Cfg.SMTPInfo(),
		SensitiveWordEnabled: s.Cfg.SensitiveWordEnabled(),
	}
}

// ---------------------------------------------------------------------------
// 运行时配置修改（全部持久化到 config.json，下一回合生效）
// ---------------------------------------------------------------------------

// applyLLMConfig 把配置变更同步到主代理与记忆系统：两者都必须用当前选中
// 模型的连接参数，否则切到另一个供应商后记忆链路仍在打旧端点。
// 进行中的回合不受影响（Agent 在回合开头已绑定模型与客户端）。
func (s *System) applyLLMConfig() {
	s.Agent.ApplyConfig()
	if s.CronR != nil {
		s.CronR.ApplyConfig() // 已缓存的定时任务子 Agent 一并跟随
	}
	llm := s.Cfg.LLMInfo()
	s.Memory.SetLLM(agent.NewLLMClient(llm.BaseURL, llm.APIKey), llm.Model)
}

// SetActiveModel 切换当前模型（输入框左下角选择器）；返回写盘错误。
func (s *System) SetActiveModel(name string) error {
	slog.Info("config updated", "op", "setActiveModel", "model", name)
	err := s.Cfg.SetActiveModel(name)
	s.applyLLMConfig()
	return err
}

// SaveModels 整体替换模型列表并指定当前模型；返回校验或写盘错误。
func (s *System) SaveModels(models []ModelEntry, active string) error {
	list := make([]config.ModelConfig, 0, len(models))
	for _, m := range models {
		list = append(list, config.ModelConfig{Name: m.Name, BaseURL: m.BaseURL, APIKey: m.APIKey})
	}
	slog.Info("config updated", "op", "saveModels", "count", len(list), "active", active)
	err := s.Cfg.SetModels(list, active)
	s.applyLLMConfig()
	return err
}

// SetSMTP 更新 SMTP 邮件通知配置并落盘。Runner 每次发信实时读配置，无需额外热切换。
func (s *System) SetSMTP(cfg config.SMTPConfig) error {
	slog.Info("config updated", "op", "setSMTP", "host", cfg.Host, "port", cfg.Port, "enabled", cfg.Enabled)
	return s.Cfg.SetSMTP(cfg)
}

// TestSMTP 用给定的（可能尚未保存的）配置发送一封测试邮件，供设置页「发送测试邮件」验证连通性。
func (s *System) TestSMTP(cfg config.SMTPConfig, to string) error {
	// 测试发信强制启用，避免草稿里 Enabled 未勾就测不了；其余必填项仍由 Send 校验。
	cfg.Enabled = true
	return mailer.New(cfg).Send(to, "desktop-agent 邮件通知测试", "这是一封来自 desktop-agent 的测试邮件。\n如果你收到它，说明 SMTP 配置正确。")
}

// SetToolEnabled 设置内置工具开关（下一回合的工具池与系统提示生效）。
// 返回写盘错误：UI 侧需要给用户真实的保存回执。
func (s *System) SetToolEnabled(name string, enabled bool) error {
	slog.Info("config updated", "op", "setToolEnabled", "tool", name, "enabled", enabled)
	if err := s.Cfg.SetToolEnabled(name, enabled); err != nil {
		return err
	}
	s.Agent.RefreshContext()
	return nil
}

// SetSkillEnabled 设置技能开关（下一回合的系统提示生效，load_skill 同步拦截）。
// 返回写盘错误：UI 侧需要给用户真实的保存回执。
func (s *System) SetSkillEnabled(name string, enabled bool) error {
	slog.Info("config updated", "op", "setSkillEnabled", "skill", name, "enabled", enabled)
	if err := s.Cfg.SetSkillEnabled(name, enabled); err != nil {
		return err
	}
	s.Agent.RefreshContext()
	return nil
}

// SetSensitiveWordEnabled 更新敏感词检测开关并落盘。
// 先切内存（主代理与 cron 子代理共用同一 Service，即时生效）再落盘：
// 写盘失败时本进程内已生效，与 SetToolEnabled 同口径。
func (s *System) SetSensitiveWordEnabled(enabled bool) error {
	slog.Info("config updated", "op", "setSensitiveWordEnabled", "enabled", enabled)
	if s.SW != nil {
		s.SW.SetEnabled(enabled)
	}
	return s.Cfg.SetSensitiveWordEnabled(enabled)
}

// GetSkill 返回单个技能的完整内容（编辑用）。
func (s *System) GetSkill(name string) (skill.Skill, bool) { return s.Skills.Get(name) }

// WriteSkill 写入完整 SKILL.md 内容（UI 编辑入口）。
// srcName 非空表示编辑该既有技能（支持改名）；校验错误原样返回给 UI。
// 成功后刷新系统提示上下文：新技能从下一回合即可被模型发现，无需重启。
func (s *System) WriteSkill(srcName, content string) error {
	slog.Info("skill written", "src", srcName)
	if err := s.Skills.WriteSkill(srcName, content); err != nil {
		return err
	}
	s.Agent.RefreshContext()
	return nil
}

// ImportSkillZip 从 zip 压缩包导入一个技能，返回技能名；冲突与
// 校验错误原样返回给 UI。成功后刷新系统提示上下文（同 WriteSkill）。
func (s *System) ImportSkillZip(zipPath string) (string, error) {
	name, err := s.Skills.ImportSkillZip(zipPath)
	if err != nil {
		return "", err
	}
	slog.Info("skill imported", "name", name, "zip", zipPath)
	s.Agent.RefreshContext()
	return name, nil
}

// DeleteSkill 删除一个技能并刷新注册表（UI 编辑入口）。
// 成功后刷新系统提示上下文，被删技能不再出现在下一回合的系统提示里。
func (s *System) DeleteSkill(name string) error {
	slog.Info("skill deleted", "name", name)
	if err := s.Skills.DeleteSkill(name); err != nil {
		return err
	}
	s.Agent.RefreshContext()
	return nil
}

// SetMCPServerEnabled 设置 MCP 服务器启用状态；服务器不存在返回错误。
// 启用状态持久化到配置：启用即异步自动连接，禁用即断开连接。
func (s *System) SetMCPServerEnabled(name string, enabled bool) error {
	if err := s.Cfg.SetMCPServerEnabled(name, enabled); err != nil {
		return err
	}
	if enabled {
		// 连接是网络/进程 IO（最长 30s）：放后台，前端经状态轮询看到结果
		go func() {
			if msg := s.MCP.Connect(name); msg != "" {
				slog.Warn("mcp: connect on enable failed", "server", name, "msg", msg)
			}
		}()
	} else {
		s.MCP.Disconnect(name)
	}
	return nil
}

// ConnectMCPServer 连接一个 MCP 服务器（同步，最长 30s），
// 返回连接结果文本（失败原因会同时记录在状态快照 LastError 中）。
func (s *System) ConnectMCPServer(name string) string {
	return s.MCP.Connect(name)
}

// DisconnectMCPServer 断开一个 MCP 服务器连接（幂等，未连接时空操作）。
func (s *System) DisconnectMCPServer(name string) {
	s.MCP.Disconnect(name)
}

// SetMCPToolEnabled 设置服务器内单个 MCP 工具的启用状态（下一回合工具池生效）。
func (s *System) SetMCPToolEnabled(server, tool string, enabled bool) error {
	return s.Cfg.SetMCPToolEnabled(server, tool, enabled)
}

// AddMCPServer 新增或更新一个 MCP 服务器配置。
// transport 为空时视为 stdio；sse/http 需提供 url（可带 headers），stdio 需提供 command。
func (s *System) AddMCPServer(name, transport, url, command string, args, env []string, headers map[string]string) error {
	return s.Cfg.SetMCPServer(name, config.MCPServerConfig{
		Transport: transport,
		URL:       url,
		Headers:   headers,
		Command:   command,
		Args:      args,
		Env:       env,
	})
}

// RemoveMCPServer 删除一个 MCP 服务器配置（先断开连接）；服务器不存在返回错误。
func (s *System) RemoveMCPServer(name string) error {
	s.MCP.Disconnect(name)
	return s.Cfg.RemoveMCPServer(name)
}
