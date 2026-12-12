package backend

import (
	"desktop-agent/backend/agent"
	"desktop-agent/backend/config"
	"desktop-agent/backend/mailer"
	"desktop-agent/backend/safego"
	"log/slog"
	"path/filepath"
	"runtime"
	"sort"
)

// 本文件是 System 对 UI 的门面层：前端（frontend.Backend 接口）只依赖
// 这些稳定入口，不直接触碰 System 的内部组件装配。

// Submit 尝试开始一个异步 agent 回合（见 TurnEngine.Submit）。
func (s *System) Submit(input string) bool { return s.engine.Submit(input) }

// SetPermissionAsker 注册权限确认通道（转发 hooks.HookSystem.SetAsker）。
// fn 由回合 goroutine 阻塞调用，直至用户在 UI 完成决策；
// 未注册时权限 hook 安全拒绝所有需确认的操作。
func (s *System) SetPermissionAsker(fn PermissionAsker) { s.hooks.SetAsker(fromPermissionAsker(fn)) }

// SetUserAsker 注册选择题询问通道（转发 hooks.HookSystem.SetUserAsker）。
// fn 由回合 goroutine 阻塞调用，直至用户在 UI 点选或关闭弹窗；
// 未注册时 ask_user 明确降级为「无法询问」，绝不阻塞无人值守回合。
func (s *System) SetUserAsker(fn UserAsker) { s.hooks.SetUserAsker(fromUserAsker(fn)) }

// LastAssistantText 返回对话历史中最近一条助手文本回复（无则空串）。
func (s *System) LastAssistantText() string { return s.agent.LastAssistantText() }

// ContextUsage 返回当前上下文占用快照（token 估算 + 压缩状态）。
func (s *System) ContextUsage() ContextUsage { return s.agent.ContextUsage() }

// HistoryTurns 返回跨重启持久化的回合摘要（时间正序，最新在后）。
func (s *System) HistoryTurns() []TurnSummary { return toTurnSummaries(s.agent.HistoryTurns()) }

// ListSessions 返回全部会话元数据（按更新时间倒序，最新在前）。
func (s *System) ListSessions() []SessionMeta { return toSessionMetas(s.agent.ListSessions()) }

// SessionID 返回后端当前会话 ID（删除当前会话后自动切换等场景的权威来源）。
func (s *System) SessionID() string { return s.agent.SessionID() }

// NewSession 新建一个空会话并切换过去（清空 agent 内存历史），返回新会话 ID。
// 会话级审批记忆随之切到新会话名下（新会话没有任何已批准项）。
func (s *System) NewSession() string {
	id := s.agent.NewSession()
	if id != "" {
		s.hooks.SetSession(id)
	}
	return id
}

// SwitchSession 切换当前会话：重置 agent 内部历史并加载目标会话；不存在返回 false。
// 会话级审批记忆按会话隔离：目标会话此前批准过的对象仍然有效。
func (s *System) SwitchSession(id string) bool {
	if !s.agent.SwitchSession(id) {
		return false
	}
	s.hooks.SetSession(id)
	return true
}

// DeleteSession 删除会话目录与索引记录；删除当前会话时自动切到最近会话。不存在返回 false。
// 被删会话的审批记忆一并丢弃。
func (s *System) DeleteSession(id string) bool {
	if !s.agent.DeleteSession(id) {
		return false
	}
	s.hooks.DropSession(id)
	s.hooks.SetSession(s.agent.SessionID())
	return true
}

// ListTodos 返回 agent 当前计划快照（todo_write 写入的待办列表）。
func (s *System) ListTodos() []Todo { return toTodos(s.todos.Snapshot()) }

// ListCronJobs 返回全部 cron 任务（按 ID 排序）。
func (s *System) ListCronJobs() []CronJob { return toCronJobs(s.cron.Jobs()) }

// CreateCronJob 手动创建一个定时任务（调度定义非法时返回错误）。
// 面板与 LLM 工具共用同一套语义。
func (s *System) CreateCronJob(spec JobSpec) (CronJob, error) {
	job, err := s.cron.Schedule(fromJobSpec(spec))
	if err != nil {
		slog.Warn("cron create failed", "kind", spec.Kind, "error", err)
		return CronJob{}, err
	}
	slog.Info("cron created", "id", job.ID, "kind", job.Kind)
	return toCronJob(job), nil
}

// UpdateCronJob 修改已有定时任务的调度定义与内容
// （保任务 ID 与运行统计；落盘持久化）。
// 定义非法或任务不存在返回错误。
func (s *System) UpdateCronJob(id string, spec JobSpec) error {
	if _, err := s.cron.Reschedule(id, fromJobSpec(spec)); err != nil {
		slog.Warn("cron update failed", "id", id, "kind", spec.Kind, "error", err)
		return err
	}
	slog.Info("cron updated", "id", id, "kind", spec.Kind)
	return nil
}

// DeleteCronJob 删除一个定时任务；任务不存在返回 false。
func (s *System) DeleteCronJob(id string) bool {
	if !s.cron.Delete(id) {
		return false
	}
	slog.Info("cron deleted", "id", id)
	return true
}

// CronRuns 返回指定定时任务的运行历史（新的在前；独立会话执行的记录落盘于此）。
func (s *System) CronRuns(jobID string) []CronRunRecord { return toCronRunRecords(s.cronR.Runs(jobID)) }

// RunCronNow 手动触发一次定时任务（与到点触发同一执行路径）；任务不存在返回 false。
func (s *System) RunCronNow(jobID string) bool {
	job, ok := s.cron.GetJob(jobID)
	if !ok {
		return false
	}
	safego.Go("cron.manual", func() { s.cronR.Execute(job) })
	return true
}

// CronRunning 返回正在执行的定时任务 ID 集合（运行态权威来源；
// 落盘记录仅在结束时写入，进行中状态只能经此查询）。
func (s *System) CronRunning() map[string]bool { return s.cronR.RunningJobs() }

// PauseCronJob 设置定时任务的手动启停状态（面板「停用/启用」；落盘持久化）。
func (s *System) PauseCronJob(jobID string, paused bool) bool {
	return s.cron.SetPaused(jobID, paused)
}

// CancelCronRun 取消指定任务正在执行中的运行（面板「取消」按钮）。
func (s *System) CancelCronRun(jobID string) bool {
	return s.cronR.CancelRun(jobID)
}

// ListTools 返回已注册工具的只读快照（名称 + 描述 + 启用状态，按名称排序）。
func (s *System) ListTools() []ToolInfo {
	infos := s.tools.Snapshot()
	for i := range infos {
		infos[i].Enabled = s.cfg.IsToolEnabled(infos[i].Name)
	}
	return toToolInfos(infos)
}

// ListMCPServers 返回全部已配置 MCP 服务器的状态快照（按名称排序）。
func (s *System) ListMCPServers() []MCPServerStatus {
	return toMCPServerStatuses(s.mcp.ServerStatuses())
}

// ListSkills 返回全部技能的只读快照（名称 + 描述，按名称排序）。
func (s *System) ListSkills() []SkillEntry { return toSkillEntries(s.skills.Entries()) }

// ListMemories 返回全部记忆的快照（最近更新在前）。
func (s *System) ListMemories() []MemoryEntry { return toMemoryEntries(s.memory.ListEntries()) }

// GetMemory 按标题返回单条记忆的完整内容（编辑用）。
func (s *System) GetMemory(title string) (MemoryEntry, bool) {
	e, ok := s.memory.GetMemory(title)
	if !ok {
		return MemoryEntry{}, false
	}
	return toMemoryEntry(e), true
}

// WriteMemory 新建或覆盖一条记忆（UI 编辑入口）。
// 标题即标识：同标题原地覆盖，要换标题只能删旧建新。
// 成功后刷新系统提示上下文：记忆索引变化即时反映到下一回合。
func (s *System) WriteMemory(title, body string) error {
	if err := s.memory.SaveMemory(title, body); err != nil {
		return err
	}
	// 成功后才记日志：写失败时不得谎报成功
	slog.Info("memory written", "title", title)
	s.agent.RefreshContext()
	return nil
}

// DeleteMemory 按标题删除一条记忆（UI 编辑入口）。
// 成功后刷新系统提示上下文（同 WriteMemory）。
func (s *System) DeleteMemory(title string) error {
	if err := s.memory.DeleteMemory(title); err != nil {
		return err
	}
	// 成功后才记日志：删除失败时不得谎报成功
	slog.Info("memory deleted", "title", title)
	s.agent.RefreshContext()
	return nil
}

// SetOnEvent 注册 agent 回合事件回调（见 agent.Agent.SetOnEvent）。
func (s *System) SetOnEvent(fn func(AgentEvent)) {
	if fn == nil {
		s.agent.SetOnEvent(nil)
		return
	}
	s.agent.SetOnEvent(func(e agent.AgentEvent) { fn(toAgentEvent(e)) })
}

// Cancel 请求中断当前进行中的回合（幂等；无回合时为空操作）。
func (s *System) Cancel() { s.engine.Cancel() }

// ModelEntry 是设置页展示 / 编辑的一条模型配置。
// BaseURL / APIKey 必填：每个模型独占自己的连接参数。
type ModelEntry struct {
	Name    string
	BaseURL string
	APIKey  string
}

// ConfigInfo 是 UI 设置页与输入框模型选择器共用的配置快照。
type ConfigInfo struct {
	Models               []ModelEntry // 全部可切换模型
	ActiveModel          string       // 当前选中模型名
	Version              string       // 应用版本（构建时注入，缺省 dev）
	GoVersion            string       // Go 运行时版本
	WorkDir              string
	ConfigPath           string          // 配置文件路径
	SensitiveWordPath    string          // 自定义敏感词库路径（真实绝对路径）
	SMTP                 SMTPConfig      // 定时任务邮件通知配置（密码原样回显供设置页编辑，界面掩码显示）
	SensitiveWordEnabled bool            // 敏感词检测开关（用户输入命中即拦截）
	WebSearch            WebSearchConfig // 联网搜索配置（web_search 工具后端/Key/结果数）
	// LoadDegraded 表示启动加载配置时读取/解析失败：当前展示的是默认配置，
	// 所有保存被阻止。UI 顶部提示用户修复原文件后重启，避免误以为设置已生效。
	LoadDegraded   bool
	DegradedReason string
}

// modelConfigFromEntries 把 UI 层模型条目转成配置层模型列表。
func modelConfigFromEntries(models []ModelEntry) []config.ModelConfig {
	list := make([]config.ModelConfig, 0, len(models))
	for _, m := range models {
		list = append(list, config.ModelConfig{Name: m.Name, BaseURL: m.BaseURL, APIKey: m.APIKey})
	}
	return list
}

// modelEntriesFromConfig 把配置层模型列表转成 UI 层展示条目。
func modelEntriesFromConfig(models []config.ModelConfig) []ModelEntry {
	entries := make([]ModelEntry, 0, len(models))
	for _, m := range models {
		entries = append(entries, ModelEntry{Name: m.Name, BaseURL: m.BaseURL, APIKey: m.APIKey})
	}
	return entries
}

// Config 返回 UI 展示用的配置快照。
func (s *System) Config() ConfigInfo {
	info := s.cfg.LLMInfo()
	degraded, degradeReason := s.cfg.LoadDegraded()
	return ConfigInfo{
		Models:               modelEntriesFromConfig(info.Models),
		ActiveModel:          info.Model,
		Version:              Version,
		GoVersion:            runtime.Version(),
		WorkDir:              s.workDir,
		ConfigPath:           s.cfg.Path(),
		SensitiveWordPath:    filepath.Join(s.dataDir, "sensitive-words.txt"),
		SMTP:                 toSMTP(s.cfg.SMTPInfo()),
		SensitiveWordEnabled: s.cfg.SensitiveWordEnabled(),
		WebSearch:            toWebSearch(s.cfg.WebSearchInfo()),
		LoadDegraded:         degraded,
		DegradedReason:       degradeReason,
	}
}

// ---------------------------------------------------------------------------
// 运行时配置修改（全部持久化到 config.json，下一回合生效）
// ---------------------------------------------------------------------------

// SetActiveModel 切换当前模型（输入框左下角选择器）；返回写盘错误。
func (s *System) SetActiveModel(name string) error {
	slog.Info("config updated", "op", "setActiveModel", "model", name)
	if err := s.cfg.SetActiveModel(name); err != nil {
		return err
	}
	// 配置变更下一回合生效：进行中的回合在开头已绑定模型与客户端，不受影响。
	s.agent.ApplyConfig()
	return nil
}

// SaveModels 整体替换模型列表并指定当前模型；返回校验或写盘错误。
func (s *System) SaveModels(models []ModelEntry, active string) error {
	list := modelConfigFromEntries(models)
	slog.Info("config updated", "op", "saveModels", "count", len(list), "active", active)
	if err := s.cfg.SetModels(list, active); err != nil {
		return err
	}
	s.agent.ApplyConfig()
	return nil
}

// SetSMTP 更新 SMTP 邮件通知配置并落盘。Runner 每次发信实时读配置，无需额外热切换。
func (s *System) SetSMTP(cfg SMTPConfig) error {
	slog.Info("config updated", "op", "setSMTP", "host", cfg.Host, "port", cfg.Port, "enabled", cfg.Enabled)
	return s.cfg.SetSMTP(fromSMTP(cfg))
}

// SetWebSearch 更新联网搜索配置并落盘。web_search 工具在启动时用配置快照构造，
// 已运行进程内不会热切换——保存后重启生效（设置页回执已明示）。
// 规范化（provider 回退、Key 去空白、结果数收敛）由 config.SetWebSearch 负责。
func (s *System) SetWebSearch(cfg WebSearchConfig) error {
	slog.Info("config updated", "op", "setWebSearch", "provider", cfg.Provider, "maxResults", cfg.MaxResults)
	return s.cfg.SetWebSearch(fromWebSearch(cfg))
}

// TestSMTP 用给定的（可能尚未保存的）配置发送一封测试邮件，供设置页「发送测试邮件」验证连通性。
func (s *System) TestSMTP(cfg SMTPConfig, to string) error {
	// 测试发信强制启用，避免草稿里 Enabled 未勾就测不了；其余必填项仍由 Send 校验。
	c := fromSMTP(cfg)
	c.Enabled = true
	return mailer.New(c).Send(to, "desktop-agent 邮件通知测试", "这是一封来自 desktop-agent 的测试邮件。\n如果你收到它，说明 SMTP 配置正确。")
}

// SetToolEnabled 设置内置工具开关（下一回合的工具池与系统提示生效）。
// 返回写盘错误：UI 侧需要给用户真实的保存回执。
func (s *System) SetToolEnabled(name string, enabled bool) error {
	slog.Info("config updated", "op", "setToolEnabled", "tool", name, "enabled", enabled)
	if err := s.cfg.SetToolEnabled(name, enabled); err != nil {
		return err
	}
	s.agent.RefreshContext()
	return nil
}

// Permissions 返回工具审批配置快照：默认模式、越过工作区模式、按工具的显式配置，
// 以及当前可单独配置审批的工具名（内置工具 + 工具池内的 MCP 工具，排序）。
func (s *System) Permissions() PermissionSettings {
	p := s.cfg.Permissions()
	names := append([]string(nil), s.tools.Names()...)
	names = append(names, s.mcp.ToolPoolNames()...)
	sort.Strings(names)
	return PermissionSettings{
		Default:          p.Default,
		OutsideWorkspace: p.OutsideWorkspace,
		Tools:            p.Tools,
		ToolNames:        names,
	}
}

// SetPermissionMode 更新一个审批对象的模式并落盘，下一次工具调用即时按新值判定。
// target 为 PermissionTargetDefault / PermissionTargetOutsideWorkspace 或工具名；
// 工具名 target 传空 mode 表示删除该工具的覆盖（改回跟随默认）。
func (s *System) SetPermissionMode(target, mode string) error {
	slog.Info("config updated", "op", "setPermissionMode", "target", target, "mode", mode)
	return s.cfg.SetPermission(target, mode)
}

// SetSkillEnabled 设置技能开关（下一回合的系统提示生效，load_skill 同步拦截）。
// 返回写盘错误：UI 侧需要给用户真实的保存回执。
func (s *System) SetSkillEnabled(name string, enabled bool) error {
	slog.Info("config updated", "op", "setSkillEnabled", "skill", name, "enabled", enabled)
	if err := s.cfg.SetSkillEnabled(name, enabled); err != nil {
		return err
	}
	s.agent.RefreshContext()
	return nil
}

// SetSensitiveWordEnabled 更新敏感词检测开关并落盘。
// 先切内存（主代理与 cron 子代理共用同一 Service，即时生效）再落盘：
// 写盘失败时本进程内已生效，与 SetToolEnabled 同口径。
func (s *System) SetSensitiveWordEnabled(enabled bool) error {
	slog.Info("config updated", "op", "setSensitiveWordEnabled", "enabled", enabled)
	if s.sw != nil {
		s.sw.SetEnabled(enabled)
	}
	return s.cfg.SetSensitiveWordEnabled(enabled)
}

// GetSkill 返回单个技能的完整内容（编辑用）。
func (s *System) GetSkill(name string) (Skill, bool) {
	sk, ok := s.skills.Get(name)
	if !ok {
		return Skill{}, false
	}
	return toSkill(sk), true
}

// WriteSkill 写入完整 SKILL.md 内容（UI 编辑入口）。
// srcName 非空表示编辑该既有技能（支持改名）；校验错误原样返回给 UI。
// 成功后刷新系统提示上下文：新技能从下一回合即可被模型发现，无需重启。
func (s *System) WriteSkill(srcName, content string) error {
	slog.Info("skill written", "src", srcName)
	if err := s.skills.WriteSkill(srcName, content); err != nil {
		return err
	}
	s.agent.RefreshContext()
	return nil
}

// ImportSkillZip 从 zip 压缩包导入一个技能，返回技能名；冲突与
// 校验错误原样返回给 UI。成功后刷新系统提示上下文（同 WriteSkill）。
func (s *System) ImportSkillZip(zipPath string) (string, error) {
	name, err := s.skills.ImportSkillZip(zipPath)
	if err != nil {
		return "", err
	}
	slog.Info("skill imported", "name", name, "zip", zipPath)
	s.agent.RefreshContext()
	return name, nil
}

// DeleteSkill 删除一个技能并刷新注册表（UI 编辑入口）。
// 成功后刷新系统提示上下文，被删技能不再出现在下一回合的系统提示里。
func (s *System) DeleteSkill(name string) error {
	slog.Info("skill deleted", "name", name)
	if err := s.skills.DeleteSkill(name); err != nil {
		return err
	}
	s.agent.RefreshContext()
	return nil
}

// SetMCPServerEnabled 设置 MCP 服务器启用状态；服务器不存在返回错误。
// 启用状态持久化到配置：启用即异步自动连接，禁用即断开连接。
func (s *System) SetMCPServerEnabled(name string, enabled bool) error {
	if err := s.cfg.SetMCPServerEnabled(name, enabled); err != nil {
		return err
	}
	if enabled {
		// 连接是网络/进程 IO（最长 30s）：放后台，前端经状态轮询看到结果
		safego.Go("mcp.enable", func() {
			if msg := s.mcp.Connect(name); msg != "" {
				slog.Warn("mcp: connect on enable failed", "server", name, "msg", msg)
			}
		})
	} else {
		s.mcp.Disconnect(name)
	}
	return nil
}

// ConnectMCPServer 连接一个 MCP 服务器（同步，最长 30s），
// 返回连接结果文本（失败原因会同时记录在状态快照 LastError 中）。
func (s *System) ConnectMCPServer(name string) string {
	return s.mcp.Connect(name)
}

// DisconnectMCPServer 断开一个 MCP 服务器连接（幂等，未连接时空操作）。
func (s *System) DisconnectMCPServer(name string) {
	s.mcp.Disconnect(name)
}

// SetMCPToolEnabled 设置服务器内单个 MCP 工具的启用状态（下一回合工具池生效）。
func (s *System) SetMCPToolEnabled(server, tool string, enabled bool) error {
	return s.cfg.SetMCPToolEnabled(server, tool, enabled)
}

// AddMCPServer 新增或更新一个 MCP 服务器配置。
// transport 为空时视为 stdio；sse/http 需提供 url（可带 headers），stdio 需提供 command。
func (s *System) AddMCPServer(name, transport, url, command string, args, env []string, headers map[string]string) error {
	return s.cfg.SetMCPServer(name, config.MCPServerConfig{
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
	s.mcp.Disconnect(name)
	return s.cfg.RemoveMCPServer(name)
}
