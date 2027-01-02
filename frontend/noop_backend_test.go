package frontend

import "desktop-agent/backend"

// noopBackend 提供 Backend 端口全部方法的零值默认实现；fakeBackend 嵌入它，
// 只覆盖测试实际用到或需要记录调用的方法，新增端口方法时无需逐个补桩。
type noopBackend struct{}

func (noopBackend) StateVersion() uint64       { return 0 }
func (noopBackend) Submit(string, string) bool { return false }
func (noopBackend) SendQueuedNow(string, []string) ([]string, error) {
	return nil, backend.ErrTurnBusy
}
func (noopBackend) SubmitWithFiles(string, string, []string) error { return backend.ErrTurnBusy }
func (noopBackend) Steer(string, string) error                     { return nil }
func (noopBackend) Cancel(string)                                  {}
func (noopBackend) ContextUsage(string) backend.ContextUsage       { return backend.ContextUsage{} }
func (noopBackend) ModelHealth() []backend.ModelHealthInfo         { return nil }
func (noopBackend) HistoryTurns(string) []backend.TurnSummary      { return nil }
func (noopBackend) SetOnEvent(func(backend.AgentEvent))            {}
func (noopBackend) SetPermissionAsker(backend.PermissionAsker)     {}
func (noopBackend) SetUserAsker(backend.UserAsker)                 {}
func (noopBackend) ListSessions() []backend.SessionMeta            { return nil }
func (noopBackend) NewSession(string, bool) (backend.SessionMeta, error) {
	return backend.SessionMeta{}, nil
}
func (noopBackend) DeleteSession(string, bool) error     { return nil }
func (noopBackend) SessionModel(string) string           { return "" }
func (noopBackend) SetSessionModel(string, string) error { return nil }
func (noopBackend) ListTodos(string) []backend.Todo      { return nil }
func (noopBackend) ListCronJobs() []backend.CronJob      { return nil }
func (noopBackend) CreateCronJob(backend.JobSpec) (backend.CronJob, error) {
	return backend.CronJob{}, nil
}
func (noopBackend) UpdateCronJob(string, backend.JobSpec) error { return nil }
func (noopBackend) DeleteCronJob(string) bool                   { return false }
func (noopBackend) CronRuns(string) []backend.CronRunRecord     { return nil }
func (noopBackend) CronRunning() map[string]bool                { return nil }
func (noopBackend) RunCronNow(string) bool                      { return false }
func (noopBackend) PauseCronJob(string, bool) bool              { return false }
func (noopBackend) CancelCronRun(string) bool                   { return false }
func (noopBackend) ListTools() []backend.ToolInfo               { return nil }
func (noopBackend) ListMCPServers() []backend.MCPServerStatus   { return nil }
func (noopBackend) ListSkills() []backend.SkillEntry            { return nil }
func (noopBackend) ListSubagentTools() []string                 { return nil }
func (noopBackend) GetMemory() string                           { return "" }
func (noopBackend) WriteMemory(string) error                    { return nil }
func (noopBackend) GetSoul() string                             { return "" }
func (noopBackend) WriteSoul(string) error                      { return nil }
func (noopBackend) GetSkill(string) (backend.Skill, bool)       { return backend.Skill{}, false }
func (noopBackend) WriteSkill(string, string) error             { return nil }
func (noopBackend) ImportSkillZip(string) (string, error)       { return "", nil }
func (noopBackend) DeleteSkill(string) error                    { return nil }
func (noopBackend) ConnectMCPServer(string) string              { return "" }
func (noopBackend) DisconnectMCPServer(string)                  {}
func (noopBackend) SetURLOpener(func(string))                   {}
func (noopBackend) ListSubagents() []backend.SubagentDef        { return nil }
func (noopBackend) SaveSubagent(backend.SubagentDef) error      { return nil }
func (noopBackend) DefaultSubagent() backend.SubagentDef {
	return backend.SubagentDef{Name: backend.DefaultSubagentName, Description: backend.DefaultSubagentDescription, Prompt: backend.DefaultSubagentPrompt}
}
func (noopBackend) SaveDefaultSubagent(backend.SubagentDef) error { return nil }
func (noopBackend) DeleteSubagent(string) error                   { return nil }
func (noopBackend) ListUserCommands() []backend.UserCommandInfo   { return nil }
func (noopBackend) GetUserCommand(string) (backend.UserCommand, bool) {
	return backend.UserCommand{}, false
}
func (noopBackend) SaveUserCommand(string, string) error { return nil }
func (noopBackend) DeleteUserCommand(string) error       { return nil }
func (noopBackend) Config() backend.ConfigInfo           { return backend.ConfigInfo{} }
func (noopBackend) Workspaces() []backend.Workspace      { return nil }
func (noopBackend) CreateWorkspace(string) (backend.Workspace, error) {
	return backend.Workspace{}, nil
}
func (noopBackend) WorkspaceIsGit(string) bool          { return false }
func (noopBackend) RemoveWorkspace(string) error        { return nil }
func (noopBackend) WorktreeDiff(string) (string, error) { return "", nil }
func (noopBackend) WorktreeStatus(string) (backend.WorktreeStatus, error) {
	return backend.WorktreeStatus{}, nil
}
func (noopBackend) MergeWorktree(string) error                      { return nil }
func (noopBackend) ExportLogs(string) error                         { return nil }
func (noopBackend) SetSMTP(backend.SMTPConfig) error                { return nil }
func (noopBackend) ScriptHooks() []backend.ScriptHookConfig         { return nil }
func (noopBackend) SetScriptHooks([]backend.ScriptHookConfig) error { return nil }
func (noopBackend) TestSMTP(backend.SMTPConfig, string) error       { return nil }
func (noopBackend) SetWebSearch(backend.WebSearchConfig) error      { return nil }
func (noopBackend) MemoryEnabled() bool                             { return false }
func (noopBackend) SetMemoryEnabled(bool) error                     { return nil }
func (noopBackend) SetTimezone(string) error                        { return nil }
func (noopBackend) SetToolEnabled(string, bool) error               { return nil }
func (noopBackend) Permissions() backend.PermissionSettings         { return backend.PermissionSettings{} }
func (noopBackend) SetPermissionMode(string, string) error          { return nil }
func (noopBackend) SetSkillEnabled(string, bool) error              { return nil }
func (noopBackend) SetSensitiveWordEnabled(bool) error              { return nil }
func (noopBackend) SetMCPServerEnabled(string, bool) error          { return nil }
func (noopBackend) SetMCPToolEnabled(string, string, bool) error    { return nil }
func (noopBackend) GetMCPServerConfig(string) (backend.MCPServerConfig, bool) {
	return backend.MCPServerConfig{}, false
}
func (noopBackend) AddMCPServer(string, string, string, string, []string, []string, map[string]string, string) error {
	return nil
}
func (noopBackend) RemoveMCPServer(string) error { return nil }
func (noopBackend) SetTheme(string) error        { return nil }
func (noopBackend) SetLanguage(string) error     { return nil }
func (noopBackend) CheckUpdate() (backend.UpdateInfo, error) {
	return backend.UpdateInfo{}, nil
}
func (noopBackend) InstallUpdate() error      { return nil }
func (noopBackend) ExportBackup(string) error { return nil }
func (noopBackend) ImportBackup(string) (*backend.BackupImportSummary, error) {
	return &backend.BackupImportSummary{}, nil
}
func (noopBackend) SaveModelsAndSubagentModel([]backend.ModelEntry, string, string) error {
	return nil
}
func (noopBackend) TestModel(backend.ModelEntry) error { return nil }
func (noopBackend) FetchModelList(backend.ModelEntry) ([]string, error) {
	return nil, nil
}
func (noopBackend) ListPlugins() []backend.PluginInfo             { return nil }
func (noopBackend) RemovePlugin(string) error                     { return nil }
func (noopBackend) ListSlashCommands() []backend.SlashCommandInfo { return nil }
func (noopBackend) ListMarketplaces() []backend.MarketplaceInfo   { return nil }
func (noopBackend) AddMarketplace(string) (string, error)         { return "", nil }
func (noopBackend) RemoveMarketplace(string) error                { return nil }
func (noopBackend) RefreshMarketplace(string) error               { return nil }
func (noopBackend) InstallMarketplacePlugin(string, string) (string, error) {
	return "", nil
}
func (noopBackend) UpdateMarketplacePlugin(string, string) (string, error) {
	return "", nil
}
