package backend

import (
	"encoding/json"
	"fmt"
	"runtime"
	"sort"
	"strings"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/changes"
	"desktop-agent/backend/config"
	"desktop-agent/backend/fileutil"
	"desktop-agent/backend/mailer"
	"desktop-agent/backend/plugin"
	"desktop-agent/backend/safego"
	"desktop-agent/backend/session"
	"desktop-agent/backend/textutil"
	"desktop-agent/backend/tools"
	"desktop-agent/backend/updatecheck"
	"desktop-agent/backend/usage"
	"desktop-agent/backend/usercommand"
)

// Submit 尝试开始一个异步 agent 回合（见 TurnEngine.Submit）。
func (s *System) Submit(input string) bool { return s.engine.Submit(input) }

// Steer 向当前运行中的回合插入引导消息（steering，见 TurnEngine.Steer）。
func (s *System) Steer(input string) error { return s.engine.Steer(input) }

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
	if s.agent == nil || s.cfg == nil {
		return fmt.Errorf("代理未初始化")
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
	if err := s.cfg.SetModelRouting(utility, subagent, fallbacks); err != nil {
		return err
	}
	s.agent.ApplyConfig()
	s.logConfigUpdated("setModelRouting", "utility", utility, "subagent", subagent, "fallbacks", len(fallbacks))
	return nil
}

// ModelHealth 返回模型运行时健康状态快照。
func (s *System) ModelHealth() []ModelHealthInfo { return s.cfg.ModelHealth() }

// TestModel 用给定模型配置（可未保存）做连通性测试。
func (s *System) TestModel(entry ModelEntry) error { return probeModel(s.ctx, entry) }

// FetchModelList 从 OpenAI 兼容端点的 /models 拉取模型 ID 列表。
func (s *System) FetchModelList(entry ModelEntry) ([]string, error) {
	return fetchModelList(s.ctx, entry)
}

// ExportUsage 导出当前用量统计快照为 JSON 文件。
func (s *System) ExportUsage(path string) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("未指定导出路径")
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
	return s.agent.RenameSession(id, title)
}

// ListTodos 返回 agent 当前计划快照（todo_write 写入的待办列表）。
func (s *System) ListTodos() []Todo { return s.todos.Snapshot() }

// ListCronJobs 返回全部 cron 任务（按 ID 排序）。
func (s *System) ListCronJobs() []CronJob { return toCronJobs(s.cron.Jobs()) }

// CreateCronJob 手动创建一个定时任务（调度定义非法时返回错误）。
// 面板与 LLM 工具共用同一套语义。
func (s *System) CreateCronJob(spec JobSpec) (CronJob, error) {
	job, err := s.cron.Schedule(fromJobSpec(spec))
	if err != nil {
		s.logger().Warn("cron create failed", "kind", spec.Kind, "error", err)
		return CronJob{}, err
	}
	s.logger().Info("cron created", "id", job.ID, "kind", job.Kind)
	return toCronJob(job), nil
}

// UpdateCronJob 修改已有定时任务的调度定义与内容
// （保任务 ID 与运行统计；落盘持久化）。
// 定义非法或任务不存在返回错误。
func (s *System) UpdateCronJob(id string, spec JobSpec) error {
	if _, err := s.cron.Reschedule(id, fromJobSpec(spec)); err != nil {
		s.logger().Warn("cron update failed", "id", id, "kind", spec.Kind, "error", err)
		return err
	}
	s.logger().Info("cron updated", "id", id, "kind", spec.Kind)
	return nil
}

// DeleteCronJob 删除一个定时任务；任务不存在返回 false。
func (s *System) DeleteCronJob(id string) bool {
	if !s.cron.Delete(id) {
		return false
	}
	s.logger().Info("cron deleted", "id", id)
	return true
}

// CronRuns 返回指定定时任务的运行历史（新的在前；独立会话执行的记录落盘于此）。
func (s *System) CronRuns(jobID string) []CronRunRecord { return s.cronR.Runs(jobID) }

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
// 合并共享工具表与仅主 Agent 注册的工具（memory_read/memory_write/ask_user 等），
// 保证设置页能开关全部内置工具。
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

// SaveSubagent 新增或按名称覆盖一条用户自定义子代理定义并落盘。
func (s *System) SaveSubagent(def SubagentDef) error {
	if s.cfg == nil {
		return fmt.Errorf("配置未初始化")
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
	if s.cfg == nil {
		return fmt.Errorf("配置未初始化")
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

// ListMemories 返回全部记忆的轻量摘要（最近更新在前；正文经 GetMemory 按需读取）。
func (s *System) ListMemories() []MemorySummary { return s.memory.ListSummaries() }

// GetMemory 按标题返回单条记忆的完整内容（编辑用）。
func (s *System) GetMemory(title string) (MemoryEntry, bool) {
	return s.memory.GetMemory(title)
}

// SearchMemories 按关键词全文搜索记忆（标题与正文，BM25 宽松模式，最多 50 条）。
func (s *System) SearchMemories(query string) []MemorySummary {
	return s.memory.SearchMemories(query, 50)
}

// MemoryEnabled 返回记忆功能总开关当前状态。
func (s *System) MemoryEnabled() bool { return s.cfg.MemoryEnabled() }

// SetMemoryEnabled 更新记忆功能总开关并落盘。
// 先切内存（主代理与 cron 共享同一 MemorySystem，即时生效）再落盘：
// 写盘失败时本进程内已生效，与 SetSensitiveWordEnabled 同口径。
func (s *System) SetMemoryEnabled(enabled bool) error {
	s.memory.SetEnabled(enabled)
	err := s.cfg.SetMemoryEnabled(enabled)
	// 写盘失败时内存开关也已生效，上下文必须同步刷新，避免系统提示残留旧索引/旧提示。
	if s.agent != nil {
		s.agent.RefreshContext()
	}
	if err != nil {
		return err
	}
	s.logConfigUpdated("setMemoryEnabled", "enabled", enabled)
	return nil
}

// WriteMemory 新建或覆盖一条记忆（UI 编辑入口）。
// 标题即标识：同标题原地覆盖，要换标题只能删旧建新。
// 成功后刷新系统提示上下文：记忆索引变化即时反映到下一回合。
func (s *System) WriteMemory(title, body string) error {
	if err := s.memory.SaveMemory(title, body); err != nil {
		return err
	}
	// 成功后才记日志：写失败时不得谎报成功。
	s.logger().Info("memory written", "title", title)
	s.agent.RefreshContext()
	return nil
}

// DeleteMemory 按标题删除一条记忆（UI 编辑入口）。
// 成功后刷新系统提示上下文（同 WriteMemory）。
func (s *System) DeleteMemory(title string) error {
	if err := s.memory.DeleteMemory(title); err != nil {
		return err
	}
	// 成功后才记日志：删除失败时不得谎报成功。
	s.logger().Info("memory deleted", "title", title)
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

// Config 返回 UI 展示用的配置快照。
func (s *System) Config() ConfigInfo {
	info := s.cfg.LLMInfo()
	degraded, degradeReason := s.cfg.LoadDegraded()
	uiPrefs := s.cfg.UIPreferencesInfo()
	routing := s.cfg.ModelRoutingInfo()
	return ConfigInfo{
		Models:               info.Models,
		ActiveModel:          info.Model,
		Version:              Version,
		GoVersion:            runtime.Version(),
		WorkDir:              s.currentWorkspace(),
		ConfigPath:           s.cfg.Path(),
		SensitiveWordPath:    sensitiveWordsPath(s.dataDir),
		SMTP:                 s.cfg.SMTPInfo(),
		SensitiveWordEnabled: s.cfg.SensitiveWordEnabled(),
		MemoryEnabled:        s.cfg.MemoryEnabled(),
		WebSearch:            s.cfg.WebSearchInfo(),
		Timezone:             s.cfg.TimezoneInfo(),
		TimezoneOptions:      config.TimezoneOptions(),
		LoadDegraded:         degraded,
		DegradedReason:       degradeReason,
		Theme:                uiPrefs.Theme,
		Language:             uiPrefs.Language,
		UpdateSource:         uiPrefs.UpdateSource,
		KeychainKind:         s.keychainKind(),
		UtilityModel:         routing.UtilityModel,
		SubagentModel:        routing.SubagentModel,
		FallbackModels:       routing.FallbackModels,
		SessionModel:         s.cfg.SessionModel(s.agent.SessionID()),
	}
}

// 运行时配置修改全部持久化到 config.json，下一回合生效。

// logConfigUpdated 在配置写入成功后再记录变更日志：校验或落盘失败时
// 不留下「config updated」的误导记录。fields 为附加的结构化字段。
func (s *System) logConfigUpdated(op string, fields ...any) {
	s.logger().Info("config updated", append([]any{"op", op}, fields...)...)
}

// SetActiveModel 切换当前模型（输入框左下角选择器）；返回写盘错误。
func (s *System) SetActiveModel(name string) error {
	if err := s.cfg.SetActiveModel(name); err != nil {
		return err
	}
	// 配置变更下一回合生效：进行中的回合在开头已绑定模型与客户端，不受影响。
	s.agent.ApplyConfig()
	s.logConfigUpdated("setActiveModel", "model", name)
	return nil
}

// SaveModels 整体替换模型列表并指定当前模型；返回校验或写盘错误。
// API Key 优先写入系统钥匙串（或私有回退文件），config.json 只保存引用标记。
func (s *System) SaveModels(models []ModelEntry, active string) error {
	old := s.cfg.LLMInfo().Models
	// 深拷贝切片：写入钥匙串时会改写副本条目的密钥与 Keychain 标记，
	// 不得反向污染调用方持有的切片与条目。
	models = append([]ModelEntry(nil), models...)
	// 先校验再写钥匙串：非法模型列表若先写密钥，会在配置未变更的情况下
	// 覆盖/残留钥匙串条目，导致下次启动读取到与配置不一致的密钥。
	if err := config.ValidateModels(models, active); err != nil {
		return err
	}
	if degraded, reason := s.cfg.LoadDegraded(); degraded {
		return fmt.Errorf("配置加载失败（%s），已阻止写盘以免覆盖原文件；请修复后重启应用", reason)
	}
	var stored []struct{ account, previous string }
	rollbackSecrets := func() {
		for i := len(stored) - 1; i >= 0; i-- {
			if stored[i].previous == "" {
				_ = s.secrets.Delete(stored[i].account)
			} else {
				_ = s.secrets.Set(stored[i].account, stored[i].previous)
			}
		}
	}
	if s.secrets != nil && s.secrets.Available() {
		for i := range models {
			key := strings.TrimSpace(models[i].APIKey)
			if key != "" {
				account := "model:" + strings.TrimSpace(models[i].Name)
				previous, _ := s.secrets.Get(account)
				if err := s.secrets.Set(account, key); err != nil {
					rollbackSecrets()
					return fmt.Errorf("保存模型密钥失败：%w", err)
				}
				stored = append(stored, struct{ account, previous string }{account, previous})
				models[i].Keychain = true
				models[i].APIKey = ""
			}
		}
	}
	if err := s.cfg.SetModels(models, active); err != nil {
		// SetModels 在写盘失败时内存已切换为新配置：回填钥匙串密钥，保证
		// 「本进程内已生效」的模型仍可用（密钥保留在存储中）。
		if s.secrets != nil {
			s.cfg.HydrateModelKeys(func(account string) (string, error) { return s.secrets.Get(account) })
		}
		return err
	}
	if s.secrets != nil {
		// 删除已移除模型的钥匙串条目。
		keep := make(map[string]bool, len(models))
		for _, m := range models {
			keep[strings.TrimSpace(m.Name)] = true
		}
		for _, m := range old {
			if m.Keychain && !keep[m.Name] {
				_ = s.secrets.Delete("model:" + m.Name)
			}
		}
		s.cfg.HydrateModelKeys(func(account string) (string, error) { return s.secrets.Get(account) })
	}
	s.agent.ApplyConfig()
	s.logConfigUpdated("saveModels", "count", len(models), "active", active)
	return nil
}

// keychainKind 返回密钥存储类型（system / file / 空）。
func (s *System) keychainKind() string {
	if s.secrets == nil {
		return ""
	}
	return s.secrets.Kind()
}

// SearchSessions 在全部会话中做全文搜索。
func (s *System) SearchSessions(query string) []session.SearchHit {
	if s.agent == nil {
		return []session.SearchHit{}
	}
	return s.agent.SearchSessions(query)
}

// EditAndResend 截断当前会话到指定回合之前并重新提交编辑后的用户消息。
func (s *System) EditAndResend(turnIndex int, input string) error {
	if strings.TrimSpace(input) == "" {
		return fmt.Errorf("消息不能为空")
	}
	unlock, ok := s.engine.TryLockIdle()
	if !ok {
		return fmt.Errorf("回合进行中，无法编辑历史消息")
	}
	err := s.agent.TruncateForEdit(turnIndex)
	unlock()
	if err != nil {
		return err
	}
	if !s.engine.Submit(input) {
		return fmt.Errorf("提交失败：应用正在关闭或上一回合尚未结束")
	}
	return nil
}

// BranchSession 从指定回合创建分支会话并切换过去。
func (s *System) BranchSession(turnIndex int) (string, error) {
	if s.agent == nil {
		return "", fmt.Errorf("代理未初始化")
	}
	if s.engine != nil {
		release, ok := s.engine.TryLockIdle()
		if !ok {
			return "", fmt.Errorf("回合进行中，无法创建分支")
		}
		defer release()
	}
	id, err := s.agent.BranchSession(turnIndex)
	if err != nil {
		return "", err
	}
	if s.hooks != nil {
		s.hooks.SetSession(id)
	}
	return id, nil
}

// SubmitWithFiles 读取用户选择的附件并提交回合（图片转 data URL，文本内嵌，
// 音频/Word 按协议能力处理；附件总大小与文本内容受当前模型上下文预算约束）。
func (s *System) SubmitWithFiles(input string, paths []string) bool {
	atts, err := loadAttachmentsWithContext(paths, s.attachmentContextWindow())
	if err != nil {
		s.logger().Warn("attachments: load failed", "error", err)
		return false
	}
	if len(atts) == 0 {
		return s.engine.Submit(input)
	}
	return s.engine.SubmitWithAttachments(input, atts)
}

// attachmentContextWindow 返回当前会话生效模型声明的上下文窗口；
// 未配置时返回 0，交由附件预算使用保守默认值。
func (s *System) attachmentContextWindow() int {
	if s == nil || s.cfg == nil || s.agent == nil {
		return 0
	}
	info := s.cfg.LLMInfo()
	target := s.cfg.SessionModel(s.agent.SessionID())
	for _, m := range info.Models {
		if m.Name == target {
			return m.ContextWindow
		}
	}
	return info.Active.ContextWindow
}

// UsageStats 返回 token 用量统计快照（按当前会话、今日、累计与今日按模型）。
func (s *System) UsageStats() usage.Snapshot {
	if s.usage == nil {
		return usage.Snapshot{Models: map[string]usage.Bucket{}}
	}
	return s.usage.Snapshot(s.SessionID())
}

// ListJobs 返回后台 shell 任务快照。
func (s *System) ListJobs() []tools.JobInfo {
	if s.jobs == nil {
		return []tools.JobInfo{}
	}
	return s.jobs.List()
}

// JobOutput 返回指定后台任务快照。
func (s *System) JobOutput(id string) (tools.JobInfo, bool) {
	if s.jobs == nil {
		return tools.JobInfo{}, false
	}
	return s.jobs.Output(id)
}

// KillJob 终止指定后台任务。
func (s *System) KillJob(id string) bool {
	if s.jobs == nil {
		return false
	}
	return s.jobs.Kill(id)
}

// ListFileChanges 返回工作区文件变更记录（最新在前）。
func (s *System) ListFileChanges() []changes.Change {
	if s.changes == nil {
		return []changes.Change{}
	}
	return s.changes.List()
}

// RollbackFileChange 回滚一条文件变更。
func (s *System) RollbackFileChange(id string) error {
	if s.changes == nil {
		return fmt.Errorf("变更跟踪未初始化")
	}
	return s.changes.Rollback(id)
}

// ClearFileChanges 清空文件变更记录与备份。
func (s *System) ClearFileChanges() {
	if s.changes != nil {
		s.changes.Clear()
	}
}

// ListUserCommands 返回用户自定义斜杠命令列表。
func (s *System) ListUserCommands() []usercommand.Info {
	if s.commands == nil {
		return []usercommand.Info{}
	}
	return s.commands.Infos()
}

// GetUserCommand 读取单条用户命令完整内容。
func (s *System) GetUserCommand(name string) (usercommand.Command, bool) {
	if s.commands == nil {
		return usercommand.Command{}, false
	}
	return s.commands.Get(name)
}

// SaveUserCommand 新建或更新用户自定义斜杠命令。
func (s *System) SaveUserCommand(srcName, content string) error {
	if s.commands == nil {
		return fmt.Errorf("命令目录未初始化")
	}
	return s.commands.Save(srcName, content)
}

// DeleteUserCommand 删除用户自定义斜杠命令。
func (s *System) DeleteUserCommand(name string) error {
	if s.commands == nil {
		return fmt.Errorf("命令目录未初始化")
	}
	return s.commands.Delete(name)
}

// SetTheme 设置界面主题（system/light/dark）。
func (s *System) SetTheme(theme string) error {
	if err := s.cfg.SetTheme(theme); err != nil {
		return err
	}
	s.logConfigUpdated("setTheme", "theme", theme)
	return nil
}

// SetLanguage 设置界面语言（zh/en）。
func (s *System) SetLanguage(lang string) error {
	if err := s.cfg.SetLanguage(lang); err != nil {
		return err
	}
	s.logConfigUpdated("setLanguage", "language", lang)
	return nil
}

// SetUpdateSource 设置更新检查源地址。
func (s *System) SetUpdateSource(url string) error {
	if err := s.cfg.SetUpdateSource(url); err != nil {
		return err
	}
	s.logConfigUpdated("setUpdateSource", "url", url)
	return nil
}

// CheckUpdate 从配置的更新源检查新版本。
func (s *System) CheckUpdate() (updatecheck.Info, error) {
	src := s.cfg.UIPreferencesInfo().UpdateSource
	if strings.TrimSpace(src) == "" {
		return updatecheck.Info{}, fmt.Errorf("未配置更新源，请在设置中填写")
	}
	return updatecheck.Check(s.ctx, Version, src)
}

// DownloadUpdate 下载更新包到指定路径并校验可选 SHA256。
func (s *System) DownloadUpdate(url, destPath, sha string) error {
	return updatecheck.Download(s.ctx, url, destPath, sha)
}

// SetSMTP 更新 SMTP 邮件发送配置并落盘。send_email 工具每次发信实时读配置，无需额外热切换。
func (s *System) SetSMTP(cfg SMTPConfig) error {
	if err := s.cfg.SetSMTP(cfg); err != nil {
		return err
	}
	s.logConfigUpdated("setSMTP", "host", cfg.Host, "port", cfg.Port, "enabled", cfg.Enabled)
	return nil
}

// SetWebSearch 更新联网搜索配置并落盘。web_search 工具每次执行时实时读取配置，
// 保存后无需重启，下一次搜索立即使用新后端/Key/结果数。
// 规范化（provider 回退、Key 去空白、结果数收敛）由 config.SetWebSearch 负责。
func (s *System) SetWebSearch(cfg WebSearchConfig) error {
	if err := s.cfg.SetWebSearch(cfg); err != nil {
		return err
	}
	s.logConfigUpdated("setWebSearch", "provider", cfg.Provider, "maxResults", cfg.MaxResults)
	return nil
}

// SetTimezone 更新时区配置并落盘（空串 = 跟随系统本地时区）。
// get_current_time 每次执行时实时读取配置，保存后下一次查询立即生效；
// 非法 IANA 名称返回错误且不改动配置。
func (s *System) SetTimezone(name string) error {
	if err := s.cfg.SetTimezone(name); err != nil {
		return err
	}
	s.logConfigUpdated("setTimezone", "timezone", name)
	return nil
}

// TestSMTP 用给定的（可能尚未保存的）配置发送一封测试邮件，供设置页验证 send_email 连通性。
func (s *System) TestSMTP(cfg SMTPConfig, to string) error {
	// 测试发信强制启用，避免草稿里 Enabled 未勾就测不了；其余必填项仍由 Send 校验。
	c := cfg
	c.Enabled = true
	return mailer.New(c).Send(to, "desktop-agent 邮件测试", "这是一封来自 desktop-agent 的测试邮件。\n如果你收到它，说明 SMTP 配置可用于 send_email 工具。")
}

// SetToolEnabled 设置内置工具开关（下一回合的工具池与系统提示生效）。
// 返回写盘错误：UI 侧需要给用户真实的保存回执。
func (s *System) SetToolEnabled(name string, enabled bool) error {
	if err := s.cfg.SetToolEnabled(name, enabled); err != nil {
		return err
	}
	s.agent.RefreshContext()
	s.logConfigUpdated("setToolEnabled", "tool", name, "enabled", enabled)
	return nil
}

// Permissions 返回工具审批配置快照：默认模式、越过工作区模式、按工具的显式配置，
// 以及当前可单独配置审批的工具名（共享表 + 仅主 Agent 工具 + MCP 工具池，排序）。
func (s *System) Permissions() PermissionSettings {
	p := s.cfg.Permissions()
	seen := make(map[string]bool)
	names := make([]string, 0)
	for _, info := range s.allToolInfos() {
		// ask_user 的弹窗本身就是用户决策，策略层恒放行；不列为可配置项，
		// 避免 UI 给出改了也不生效的审批选项（禁用请走工具开关）。
		if info.Name != "ask_user" && !seen[info.Name] {
			seen[info.Name] = true
			names = append(names, info.Name)
		}
	}
	for _, name := range s.mcp.ToolPoolNames() {
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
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
	if err := s.cfg.SetPermission(target, mode); err != nil {
		return err
	}
	s.logConfigUpdated("setPermissionMode", "target", target, "mode", mode)
	return nil
}

// ScriptHooks 返回用户脚本 hook 配置快照（内置安全 hook 不在其中）。
func (s *System) ScriptHooks() []ScriptHookConfig { return s.cfg.ScriptHooksInfo() }

// SetScriptHooks 校验并整体替换用户脚本 hook 列表，落盘后下一次事件触发即生效。
func (s *System) SetScriptHooks(list []ScriptHookConfig) error {
	if err := s.cfg.SetScriptHooks(list); err != nil {
		return err
	}
	s.logConfigUpdated("setScriptHooks", "count", len(list))
	return nil
}

// SetSkillEnabled 设置技能开关（下一回合的系统提示生效，load_skill 同步拦截）。
// 返回写盘错误：UI 侧需要给用户真实的保存回执。
func (s *System) SetSkillEnabled(name string, enabled bool) error {
	if err := s.cfg.SetSkillEnabled(name, enabled); err != nil {
		return err
	}
	s.agent.RefreshContext()
	s.logConfigUpdated("setSkillEnabled", "skill", name, "enabled", enabled)
	return nil
}

// SetSensitiveWordEnabled 更新敏感词检测开关并落盘。
// 先切内存（主代理与 cron 子代理共用同一 Service，即时生效）再落盘：
// 写盘失败时本进程内已生效，与 SetToolEnabled 同口径。
func (s *System) SetSensitiveWordEnabled(enabled bool) error {
	s.sw.SetEnabled(enabled)
	if err := s.cfg.SetSensitiveWordEnabled(enabled); err != nil {
		return err
	}
	s.logConfigUpdated("setSensitiveWordEnabled", "enabled", enabled)
	return nil
}

// GetSkill 返回单个技能的完整内容（编辑用）。
func (s *System) GetSkill(name string) (Skill, bool) { return s.skills.Get(name) }

// WriteSkill 写入完整 SKILL.md 内容（UI 编辑入口）。
// srcName 非空表示编辑该既有技能（支持改名）；校验错误原样返回给 UI。
// 成功后刷新系统提示上下文：新技能从下一回合即可被模型发现，无需重启。
func (s *System) WriteSkill(srcName, content string) error {
	if err := s.skills.WriteSkill(srcName, content); err != nil {
		return err
	}
	s.agent.RefreshContext()
	s.logger().Info("skill written", "src", srcName)
	return nil
}

// ImportSkillZip 从 zip 压缩包导入一个技能，返回技能名；冲突与
// 校验错误原样返回给 UI。成功后刷新系统提示上下文（同 WriteSkill）。
func (s *System) ImportSkillZip(zipPath string) (string, error) {
	name, err := s.skills.ImportSkillZip(zipPath)
	if err != nil {
		return "", err
	}
	s.logger().Info("skill imported", "name", name, "zip", zipPath)
	s.agent.RefreshContext()
	return name, nil
}

// DeleteSkill 删除一个技能并刷新注册表（UI 编辑入口）。
// 成功后刷新系统提示上下文，被删技能不再出现在下一回合的系统提示里。
func (s *System) DeleteSkill(name string) error {
	if err := s.skills.DeleteSkill(name); err != nil {
		return err
	}
	s.agent.RefreshContext()
	s.logger().Info("skill deleted", "name", name)
	return nil
}

// SetMCPServerEnabled 设置 MCP 服务器启用状态；服务器不存在返回错误。
// 启用状态持久化到配置：启用即异步自动连接，禁用即断开连接。
func (s *System) SetMCPServerEnabled(name string, enabled bool) error {
	if err := s.cfg.SetMCPServerEnabled(name, enabled); err != nil {
		return err
	}
	if enabled {
		// 连接是网络/进程 IO（最长 30s）：放后台，前端经状态轮询看到结果。
		seq := s.beginMCPOp(name)
		s.connectMCPAsync("mcp.enable", name, seq, "mcp: connect on enable failed")
	} else {
		s.beginMCPOp(name)
		s.mcp.Disconnect(name)
	}
	return nil
}

// ConnectMCPServer 连接一个 MCP 服务器（同步，最长 30s）。
// 成功返回空串，失败返回原因文本（同时记录在状态快照 LastError 中）。
func (s *System) ConnectMCPServer(name string) string {
	return s.mcp.Connect(name)
}

// DisconnectMCPServer 断开一个 MCP 服务器连接（幂等，未连接时空操作）。
func (s *System) DisconnectMCPServer(name string) {
	s.beginMCPOp(name)
	s.mcp.Disconnect(name)
}

// SetMCPToolEnabled 设置服务器内单个 MCP 工具的启用状态（下一回合工具池生效）。
func (s *System) SetMCPToolEnabled(server, tool string, enabled bool) error {
	return s.cfg.SetMCPToolEnabled(server, tool, enabled)
}

// GetMCPServerConfig 返回指定 MCP 服务器的完整配置（编辑表单回填用）。
// 返回副本；服务器不存在时 ok 为 false。
func (s *System) GetMCPServerConfig(name string) (MCPServerConfig, bool) {
	sc, ok := s.cfg.MCPServerConfigs()[name]
	if !ok {
		return MCPServerConfig{}, false
	}
	return *sc, true
}

// AddMCPServer 新增或更新一个 MCP 服务器配置。
// transport 需显式提供 stdio/sse/http；sse/http 需提供 url（可带 headers），stdio 需提供 command。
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

// RemoveMCPServer 删除一个 MCP 服务器配置；落盘成功后再断开连接，
// 配置删除失败（不存在/写盘失败）时保持连接不受影响。
func (s *System) RemoveMCPServer(name string) error {
	if err := s.cfg.RemoveMCPServer(name); err != nil {
		return err
	}
	s.beginMCPOp(name)
	s.mcp.Disconnect(name)
	return nil
}

// ListPlugins 返回全部已安装插件的快照（按名称排序，包含加载失败的条目）。
func (s *System) ListPlugins() []PluginInfo {
	if s.plugins == nil {
		return []PluginInfo{}
	}
	return s.plugins.List()
}

// InstallPluginDir 校验并安装一个本地插件目录（复制到缓存副本），返回插件名。
// 安装后默认不启用：启用需经 SetPluginEnabled 由用户显式确认（插件 hooks/MCP 会执行外部进程）。
func (s *System) InstallPluginDir(path string) (string, error) {
	if s.plugins == nil {
		return "", fmt.Errorf("插件管理器未初始化")
	}
	name, err := s.plugins.InstallDir(path)
	if err != nil {
		return "", err
	}
	s.logger().Info("plugin installed", "plugin", name)
	return name, nil
}

// ImportPluginZip 从 zip 压缩包安装插件（不自动启用），返回插件名。
func (s *System) ImportPluginZip(zipPath string) (string, error) {
	if s.plugins == nil {
		return "", fmt.Errorf("插件管理器未初始化")
	}
	name, err := s.plugins.InstallZip(zipPath)
	if err != nil {
		return "", err
	}
	s.logger().Info("plugin imported", "plugin", name)
	return name, nil
}

// SetPluginEnabled 启用/停用一个插件：
//   - 启用：技能以「插件名:技能名」注册进 SkillCatalog（只读），MCP 服务器进入工具池视图并异步连接，
//     hooks 追加到脚本 hook 链；写盘失败或技能同步失败回滚启用状态。
//   - 停用：断开其 MCP 服务器、移除技能与 hooks（下一回合生效）。
func (s *System) SetPluginEnabled(name string, enabled bool) error {
	if s.plugins == nil || s.skills == nil || s.mcp == nil {
		return fmt.Errorf("插件运行时未初始化")
	}
	info, ok := s.plugins.Get(name)
	if !ok {
		return fmt.Errorf("插件不存在：%s", name)
	}
	if enabled && info.Error != "" {
		return fmt.Errorf("插件 %q 加载失败，无法启用：%s", name, info.Error)
	}
	if enabled {
		if cfgInfo, cfgErr := s.plugins.UserConfig(name); cfgErr == nil && len(cfgInfo.Missing) > 0 {
			return fmt.Errorf("插件 %q 缺少必填配置：%s，请先在插件配置中填写", name, strings.Join(cfgInfo.Missing, "、"))
		}
	}
	if err := s.plugins.SetEnabled(name, enabled); err != nil {
		return err
	}
	if err := syncPluginSkills(s.skills, s.plugins); err != nil {
		// 技能同步失败：回滚启用状态并恢复原技能集合，避免留下半启用状态。
		_ = s.plugins.SetEnabled(name, !enabled)
		_ = syncPluginSkills(s.skills, s.plugins)
		return err
	}
	if enabled {
		for _, raw := range info.MCPServers {
			serverID := plugin.ServerKey(name, raw)
			seq := s.beginMCPOp(serverID)
			s.connectMCPAsync("plugin.mcpConnect", serverID, seq, "plugin: mcp connect on enable failed")
		}
	} else {
		for _, raw := range info.MCPServers {
			serverID := plugin.ServerKey(name, raw)
			s.beginMCPOp(serverID)
			s.mcp.Disconnect(serverID)
		}
	}
	if s.agent != nil {
		s.agent.RefreshContext()
	}
	s.logConfigUpdated("setPluginEnabled", "plugin", name, "enabled", enabled)
	return nil
}

// RemovePlugin 删除一个已安装插件（启用中的先停用并清理其技能/MCP/hooks 与数据目录）。
func (s *System) RemovePlugin(name string) error {
	if s.plugins == nil {
		return fmt.Errorf("插件管理器未初始化")
	}
	info, ok := s.plugins.Get(name)
	if !ok {
		return fmt.Errorf("插件不存在：%s", name)
	}
	if info.Enabled {
		if err := s.SetPluginEnabled(name, false); err != nil {
			return err
		}
	}
	if err := s.plugins.Remove(name); err != nil {
		return err
	}
	if s.skills != nil {
		if err := syncPluginSkills(s.skills, s.plugins); err != nil {
			s.logger().Warn("plugin: sync skills after remove failed", "plugin", name, "error", err)
		}
	}
	if s.agent != nil {
		s.agent.RefreshContext()
	}
	return nil
}

// ListSlashCommands 返回已启用插件提供的斜杠命令快照（按限定名排序）。
func (s *System) ListSlashCommands() []SlashCommandInfo {
	out := make([]SlashCommandInfo, 0)
	if s.commands != nil {
		for _, info := range s.commands.Infos() {
			out = append(out, SlashCommandInfo{Name: info.Name, Description: info.Description})
		}
	}
	if s.plugins != nil {
		out = append(out, s.plugins.SlashCommands()...)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// ExpandSlashCommand 把 "/plugin:command args" 展开为提示词；未匹配返回 ("", false)。
func (s *System) ExpandSlashCommand(input string) (string, bool) {
	if s.commands != nil {
		if expanded, ok := s.commands.Expand(input); ok {
			return expanded, true
		}
	}
	if s.plugins == nil {
		return "", false
	}
	return s.plugins.ExpandSlashCommand(input)
}

// GetPluginConfig 返回插件 userConfig 的表单快照（敏感值不回显）。
func (s *System) GetPluginConfig(name string) (PluginConfigInfo, error) {
	if s.plugins == nil {
		return PluginConfigInfo{}, fmt.Errorf("插件管理器未初始化")
	}
	return s.plugins.UserConfig(name)
}

// SetPluginConfig 保存插件 userConfig 并重载其展开配置；启用中的插件会重连其 MCP 服务器使新配置生效。
func (s *System) SetPluginConfig(name string, values map[string]any) error {
	if s.plugins == nil {
		return fmt.Errorf("插件管理器未初始化")
	}
	if err := s.plugins.SetUserConfig(name, values); err != nil {
		return err
	}
	info, ok := s.plugins.Get(name)
	if ok && info.Enabled && s.mcp != nil {
		for _, raw := range info.MCPServers {
			serverID := plugin.ServerKey(name, raw)
			s.beginMCPOp(serverID)
			s.mcp.Disconnect(serverID)
			seq := s.beginMCPOp(serverID)
			s.connectMCPAsync("plugin.mcpReconnect", serverID, seq, "plugin: mcp reconnect after config change failed")
		}
	}
	if s.agent != nil {
		s.agent.RefreshContext()
	}
	s.logConfigUpdated("setPluginConfig", "plugin", name)
	return nil
}

// ListMarketplaces 返回已添加插件市场的快照（按名称排序）。
func (s *System) ListMarketplaces() []MarketplaceInfo {
	if s.plugins == nil {
		return []MarketplaceInfo{}
	}
	out := s.plugins.Marketplaces()
	if out == nil {
		return []MarketplaceInfo{}
	}
	return out
}

// UpdateMarketplacePlugin 从已缓存市场更新一个已安装插件（保留数据目录与启用状态）；
// 启用中的插件会同步技能并重连其 MCP 服务器使新版本生效。
func (s *System) UpdateMarketplacePlugin(market, pluginName string) (string, error) {
	if s.plugins == nil {
		return "", fmt.Errorf("插件管理器未初始化")
	}
	oldInfo, _ := s.plugins.Get(pluginName)
	name, err := s.plugins.UpdateMarketplacePlugin(market, pluginName)
	if err != nil {
		return "", err
	}
	if s.skills != nil {
		if err := syncPluginSkills(s.skills, s.plugins); err != nil {
			s.logger().Warn("plugin: sync skills after update failed", "plugin", name, "error", err)
		}
	}
	if oldInfo.Enabled && s.mcp != nil {
		newInfo, _ := s.plugins.Get(name)
		// 先断开新旧声明涉及的服务器，再连接新版本声明的服务器。
		seen := map[string]bool{}
		for _, raw := range append(append([]string(nil), oldInfo.MCPServers...), newInfo.MCPServers...) {
			serverID := plugin.ServerKey(name, raw)
			if seen[serverID] {
				continue
			}
			seen[serverID] = true
			s.beginMCPOp(serverID)
			s.mcp.Disconnect(serverID)
		}
		for _, raw := range newInfo.MCPServers {
			serverID := plugin.ServerKey(name, raw)
			seq := s.beginMCPOp(serverID)
			s.connectMCPAsync("plugin.mcpReconnect", serverID, seq, "plugin: mcp reconnect after update failed")
		}
	}
	if s.agent != nil {
		s.agent.RefreshContext()
	}
	s.logger().Info("plugin updated from marketplace", "plugin", name, "marketplace", market)
	return name, nil
}

// AddMarketplace 拉取并添加一个插件市场（本地目录 / Git 仓库 / owner-repo / npm:包名）。
func (s *System) AddMarketplace(source string) (string, error) {
	if s.plugins == nil {
		return "", fmt.Errorf("插件管理器未初始化")
	}
	name, err := s.plugins.AddMarketplace(source)
	if err != nil {
		return "", err
	}
	s.logger().Info("plugin marketplace added", "marketplace", name, "source", textutil.RedactSecrets(source))
	return name, nil
}

// RemoveMarketplace 移除一个插件市场记录与缓存（不影响已安装插件）。
func (s *System) RemoveMarketplace(name string) error {
	if s.plugins == nil {
		return fmt.Errorf("插件管理器未初始化")
	}
	if err := s.plugins.RemoveMarketplace(name); err != nil {
		return err
	}
	s.logConfigUpdated("removeMarketplace", "marketplace", name)
	return nil
}

// RefreshMarketplace 按记录来源刷新一个插件市场的缓存。
func (s *System) RefreshMarketplace(name string) error {
	if s.plugins == nil {
		return fmt.Errorf("插件管理器未初始化")
	}
	if err := s.plugins.RefreshMarketplace(name); err != nil {
		return err
	}
	s.logConfigUpdated("refreshMarketplace", "marketplace", name)
	return nil
}

// InstallMarketplacePlugin 从已缓存市场安装指定插件（不自动启用），返回插件名。
func (s *System) InstallMarketplacePlugin(market, pluginName string) (string, error) {
	if s.plugins == nil {
		return "", fmt.Errorf("插件管理器未初始化")
	}
	name, err := s.plugins.InstallMarketplacePlugin(market, pluginName)
	if err != nil {
		return "", err
	}
	s.logger().Info("plugin installed from marketplace", "plugin", name, "marketplace", market)
	return name, nil
}
