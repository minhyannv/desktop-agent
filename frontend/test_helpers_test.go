package frontend

import (
	"errors"
	"fmt"
	"strings"

	"desktop-agent/backend"
)

// fakeBackend 是 Backend 端口的测试替身：记录关键调用，未覆盖的方法返回零值或固定值。
type fakeBackend struct {
	stateVersion uint64 // 模拟服务端单调状态版本（测试显式推进）
	noopBackend
	submitted        []string
	queuedTakeCalls  [][]string // SendQueuedNow 调用记录
	queuedTakeErr    error
	queuedTakeResult []string // 非空时模拟部分消息已生效、仅摘出指定展示文本
	steerCalls       []string
	steerErr         error
	pausedJobs       map[string]bool // PauseCronJob 调用记录（jobID → paused）
	sessionID        string          // 后端当前会话 ID（会话同步测试用）
	history          []backend.TurnSummary
	cfg              backend.ConfigInfo
	cfgReadOnly      bool // 模拟写盘失败
	recent           []string
	switchCalls      []string
	switchErr        error
	jobs             []backend.CronJob
	cronRunsCalls    int
	todos            []backend.Todo
	createdSpec      backend.JobSpec
	updatedSpec      backend.JobSpec
	updatedJob       backend.CronJob              // UpdateCronJob 最近一次调用快照
	submitBusy       bool                         // true = 模拟引擎忙（Submit 返回 false）
	submitFilesErr   error                        // SubmitWithFiles 固定错误（附件校验失败测试用）
	smtpSet          []backend.SMTPConfig         // SetSMTP 调用记录
	smtpTestErr      error                        // TestSMTP 返回值（模拟发送失败）
	smtpTestCalls    int                          // TestSMTP 调用次数
	webSearchSet     []backend.WebSearchConfig    // SetWebSearch 调用记录
	timezoneSet      []string                     // SetTimezone 调用记录
	languageSet      []string                     // SetLanguage 调用记录
	hooks            []backend.ScriptHookConfig   // ScriptHooks 当前快照
	hookSet          [][]backend.ScriptHookConfig // SetScriptHooks 调用记录

	tools          []backend.ToolInfo        // 内置工具快照（开关指针稳定性测试用）
	mcps           []backend.MCPServerStatus // MCP 快照（子代理权限提示测试用）
	saveModelsErr  error                     // SaveModels 固定错误（写盘失败测试用）
	existingSkills map[string]backend.Skill  // GetSkill 背景数据（技能改名测试用）
	skillCalls     []string                  // WriteSkill/DeleteSkill 调用顺序
	writeSkillErr  error                     // WriteSkill 固定错误

	plugins              []backend.PluginInfo                // ListPlugins 背景数据
	pluginListCalls      int                                 // ListPlugins 调用计数（页面裁剪测试用）
	userCommands         map[string]backend.UserCommand      // GetUserCommand 背景数据
	userCommandInfos     []backend.UserCommandInfo           // ListUserCommands 快照
	userCommandSaves     []string                            // SaveUserCommand 调用记录
	pluginInstallDir     string                              // InstallPluginDir 最近一次路径
	pluginImportZip      string                              // ImportPluginZip 最近一次路径
	pluginSet            []fakePluginSet                     // SetPluginEnabled 调用记录
	pluginRemoved        []string                            // RemovePlugin 调用记录
	pluginErr            error                               // 插件安装/启停/移除固定错误
	slashCommands        []backend.SlashCommandInfo          // ListSlashCommands 快照
	pluginConfigs        map[string]backend.PluginConfigInfo // GetPluginConfig 背景数据
	pluginConfigSet      []fakePluginConfigSet               // SetPluginConfig 调用记录
	pluginConfigErr      error                               // GetPluginConfig/SetPluginConfig 固定错误
	marketplaces         []backend.MarketplaceInfo           // ListMarketplaces 快照
	marketAdded          []string                            // AddMarketplace 调用记录
	marketRemoved        []string                            // RemoveMarketplace 调用记录
	marketRefreshed      []string                            // RefreshMarketplace 调用记录
	marketInstalled      [][2]string                         // InstallMarketplacePlugin 调用记录（market, plugin）
	marketUpdated        [][2]string                         // UpdateMarketplacePlugin 调用记录（market, plugin）
	marketErr            error                               // 市场操作固定错误
	subagents            []backend.SubagentDef               // ListSubagents 背景数据
	subagentListCall     int                                 // ListSubagents 调用计数
	subagentSaves        []backend.SubagentDef               // SaveSubagent 调用记录
	defaultSubagent      backend.SubagentDef                 // DefaultSubagent 背景数据
	defaultSubagentSaves []backend.SubagentDef               // SaveDefaultSubagent 调用记录
	subagentDeletes      []string                            // DeleteSubagent 调用记录
	subagentErr          error                               // 子代理保存/删除固定错误

	perm      backend.PermissionSettings // 工具审批配置快照
	permCalls [][2]string                // SetPermissionMode 调用记录（target, mode）
	permErr   error                      // SetPermissionMode 固定错误（写盘失败测试用）

	mcpConfigs        map[string]backend.MCPServerConfig // GetMCPServerConfig 背景数据
	mcpSaves          []fakeMCPSave                      // AddMCPServer 调用记录
	mcpDisconnected   []string                           // DisconnectMCPServer 调用记录
	mcpConnects       []string                           // ConnectMCPServer 调用记录
	mcpConnectErr     string                             // ConnectMCPServer 固定失败原因
	mcpToggles        []fakeMCPToggle                    // SetMCPServerEnabled 调用记录
	mcpToggleErr      error                              // SetMCPServerEnabled 固定错误
	mcpRemoved        []string                           // RemoveMCPServer 调用记录
	mcpRemoveErr      error                              // RemoveMCPServer 固定错误
	exportErr         error                              // ExportLogs 固定错误
	exportLogPath     string                             // 最近一次 ExportLogs 目标路径
	configCalls       int                                // Config() 调用计数（轮询不应触发）
	todoCalls         int                                // ListTodos() 调用计数
	mcpListCalls      int                                // ListMCPServers() 调用计数
	memoryCalls       int                                // GetMemory() 调用计数
	memoryContent     string                             // GetMemory 背景内容
	memoryWrites      []string                           // WriteMemory 调用记录
	memoryErr         error                              // WriteMemory 固定错误（保存失败测试用）
	memDisabled       bool                               // 记忆功能总开关（true = 已关闭）
	memSetErr         error                              // SetMemoryEnabled 固定错误（写盘失败测试用）
	soulCalls         int                                // GetSoul 调用计数
	soulContent       string                             // GetSoul 当前内容
	soulWrites        []string                           // WriteSoul 调用记录
	soulErr           error                              // WriteSoul 固定错误（写盘失败测试用）
	sessionCalls      int                                // ListSessions() 调用计数
	sessions          []backend.SessionMeta              // ListSessions 返回值（重命名/搜索测试用）
	exportSessionErr  error                              // ExportSession 固定错误
	exportSessionID   string                             // 最近一次 ExportSession 会话 ID
	exportSessionPath string                             // 最近一次 ExportSession 目标路径
	modelHealth       []backend.ModelHealthInfo
	modelRoutingSet   [3]any
	usageExportPath   string
	testModelErr      error
	fetchedModels     []string
}

// fakeMCPSave 记录一次 AddMCPServer 调用（编辑测试断言用）。
type fakeMCPSave struct {
	name string
	cfg  backend.MCPServerConfig
}

// fakeMCPToggle 记录一次 SetMCPServerEnabled 调用。
type fakeMCPToggle struct {
	name    string
	enabled bool
}

// fakePluginSet 记录一次 SetPluginEnabled 调用。
type fakePluginSet struct {
	name    string
	enabled bool
}

// fakePluginConfigSet 记录一次 SetPluginConfig 调用。
type fakePluginConfigSet struct {
	name   string
	values map[string]any
}

// cronJobFromSpec 把 JobSpec 映射为 fakeBackend 返回的 CronJob 快照。
func cronJobFromSpec(id string, spec backend.JobSpec) backend.CronJob {
	return backend.CronJob{
		ID:     id,
		Kind:   spec.Kind,
		Cron:   spec.Cron,
		OnceAt: spec.OnceAt,
		Prompt: spec.Prompt,
		State:  backend.CronStateActive,
	}
}

func (f *fakeBackend) StateVersion() uint64 {
	if f.stateVersion == 0 {
		return 1
	}
	return f.stateVersion
}

func (f *fakeBackend) Submit(input string) bool {
	if f.submitBusy {
		return false
	}
	f.submitted = append(f.submitted, input)
	return true
}

func (f *fakeBackend) Steer(input string) error {
	f.steerCalls = append(f.steerCalls, input)
	return f.steerErr
}

func (f *fakeBackend) ListSessions() []backend.SessionMeta {
	f.sessionCalls++
	return append([]backend.SessionMeta(nil), f.sessions...)
}

func (f *fakeBackend) SessionID() string { return f.sessionID }

func (fake *fakeBackend) SwitchSession(id string) bool { return true }

func (f *fakeBackend) RenameSession(id, title string) bool {
	if f.sessions == nil {
		return false
	}
	for i := range f.sessions {
		if f.sessions[i].ID == id {
			f.sessions[i].Title = title
			return true
		}
	}
	return false
}

func (fake *fakeBackend) DeleteSession(id string) bool { return true }

func (f *fakeBackend) ExportSession(id, path string) error {
	if f.exportSessionErr != nil {
		return f.exportSessionErr
	}
	f.exportSessionID, f.exportSessionPath = id, path
	return nil
}

func (f *fakeBackend) HistoryTurns() []backend.TurnSummary { return f.history }

func (f *fakeBackend) ListTodos() []backend.Todo {
	f.todoCalls++
	return f.todos
}

func (f *fakeBackend) ListTools() []backend.ToolInfo { return f.tools }

func (f *fakeBackend) ListCronJobs() []backend.CronJob { return f.jobs }

func (f *fakeBackend) CreateCronJob(spec backend.JobSpec) (backend.CronJob, error) {
	f.createdSpec = spec
	return cronJobFromSpec("new-job", spec), nil
}

func (f *fakeBackend) UpdateCronJob(id string, spec backend.JobSpec) error {
	f.updatedSpec = spec
	f.updatedJob = cronJobFromSpec(id, spec)
	return nil
}

func (f *fakeBackend) DeleteCronJob(id string) bool { return true }

func (f *fakeBackend) CronRuns(jobID string) []backend.CronRunRecord {
	f.cronRunsCalls++
	return nil
}

func (f *fakeBackend) RunCronNow(jobID string) bool { return true }

func (f *fakeBackend) PauseCronJob(id string, paused bool) bool {
	f.pausedJobs[id] = paused
	return true
}

func (f *fakeBackend) CancelCronRun(jobID string) bool { return true }

func (f *fakeBackend) ListMCPServers() []backend.MCPServerStatus {
	f.mcpListCalls++
	return append([]backend.MCPServerStatus(nil), f.mcps...)
}

func (f *fakeBackend) MemoryEnabled() bool { return !f.memDisabled }

func (f *fakeBackend) SetMemoryEnabled(enabled bool) error {
	if f.memSetErr != nil {
		return f.memSetErr
	}
	f.memDisabled = !enabled
	f.cfg.MemoryEnabled = enabled
	return nil
}

func (f *fakeBackend) GetMemory() string {
	f.memoryCalls++
	return f.memoryContent
}

func (f *fakeBackend) WriteMemory(content string) error {
	f.memoryWrites = append(f.memoryWrites, content)
	if f.memoryErr != nil {
		return f.memoryErr
	}
	f.memoryContent = content
	return nil
}

func (f *fakeBackend) GetSoul() string {
	f.soulCalls++
	return f.soulContent
}

func (f *fakeBackend) WriteSoul(content string) error {
	f.soulWrites = append(f.soulWrites, content)
	if f.soulErr != nil {
		return f.soulErr
	}
	f.soulContent = content
	return nil
}

func (f *fakeBackend) Config() backend.ConfigInfo {
	f.configCalls++
	return f.cfg
}

func (f *fakeBackend) RecentWorkspaces() []string {
	return append([]string(nil), f.recent...)
}

func (f *fakeBackend) SwitchWorkspace(dir string) error {
	f.switchCalls = append(f.switchCalls, dir)
	if f.switchErr != nil {
		return f.switchErr
	}
	old := f.cfg.WorkDir
	f.cfg.WorkDir = dir
	if old != "" && old != dir {
		recent := []string{old}
		for _, d := range f.recent {
			if d != dir && d != old {
				recent = append(recent, d)
			}
		}
		f.recent = recent
	}
	return nil
}

func (f *fakeBackend) ExportLogs(path string) error {
	if f.exportErr != nil {
		return f.exportErr
	}
	f.exportLogPath = path
	return nil
}

// 配置 setter 与真实 config 语义一致：整体替换、校验名称唯一性、active 必须在列表内；
// cfgReadOnly 模拟落盘失败：内存不变并返回 error。
func (f *fakeBackend) SetActiveModel(name string) error {
	if f.cfgReadOnly {
		return errors.New("写盘失败：配置文件只读")
	}
	for _, m := range f.cfg.Models {
		if m.Name == name {
			f.cfg.ActiveModel = name
			return nil
		}
	}
	return errors.New("模型不在配置列表中")
}

func (f *fakeBackend) SaveModels(models []backend.ModelEntry, active string) error {
	if f.saveModelsErr != nil {
		return f.saveModelsErr
	}
	if f.cfgReadOnly {
		return errors.New("写盘失败：配置文件只读")
	}
	if len(models) == 0 {
		return errors.New("至少保留一个模型")
	}
	seen := make(map[string]bool, len(models))
	for _, m := range models {
		if m.Name == "" || seen[m.Name] {
			return errors.New("模型名称为空或重复")
		}
		if strings.TrimSpace(m.BaseURL) == "" {
			return errors.New("模型 " + m.Name + " 缺少 API 地址")
		}
		if strings.TrimSpace(m.APIKey) == "" && !m.Keychain {
			return errors.New("模型 " + m.Name + " 缺少 API Key")
		}
		seen[m.Name] = true
	}
	if !seen[active] {
		return errors.New("当前模型不在列表中")
	}
	stored := append([]backend.ModelEntry(nil), models...)
	if f.cfg.KeychainKind != "" {
		// 与真实后端一致：启用钥匙串时，带明文密钥的条目保存后由钥匙串托管。
		for i := range stored {
			if strings.TrimSpace(stored[i].APIKey) != "" {
				stored[i].Keychain = true
			}
		}
	}
	f.cfg.Models = stored
	f.cfg.ActiveModel = active
	return nil
}

func (f *fakeBackend) SetSMTP(cfg backend.SMTPConfig) error {
	if f.cfgReadOnly {
		return errors.New("写盘失败：配置文件只读")
	}
	f.smtpSet = append(f.smtpSet, cfg)
	f.cfg.SMTP = cfg
	return nil
}

func (f *fakeBackend) TestSMTP(cfg backend.SMTPConfig, to string) error {
	f.smtpTestCalls++
	return f.smtpTestErr
}

func (f *fakeBackend) SetWebSearch(cfg backend.WebSearchConfig) error {
	if f.cfgReadOnly {
		return errors.New("写盘失败：配置文件只读")
	}
	f.webSearchSet = append(f.webSearchSet, cfg)
	f.cfg.WebSearch = cfg
	return nil
}

func (f *fakeBackend) SetTimezone(name string) error {
	if f.cfgReadOnly {
		return errors.New("写盘失败：配置文件只读")
	}
	f.timezoneSet = append(f.timezoneSet, name)
	f.cfg.Timezone = name
	return nil
}

func (f *fakeBackend) SetLanguage(lang string) error {
	if f.cfgReadOnly {
		return errors.New("写盘失败：配置文件只读")
	}
	f.languageSet = append(f.languageSet, lang)
	f.cfg.Language = lang
	return nil
}

func (f *fakeBackend) ScriptHooks() []backend.ScriptHookConfig {
	out := make([]backend.ScriptHookConfig, len(f.hooks))
	copy(out, f.hooks)
	for i := range out {
		out[i].Args = append([]string(nil), out[i].Args...)
	}
	return out
}

// SetScriptHooks 与真实配置一致：整体替换、校验事件与命令非空，
// 失败策略/超时留空按默认回填；cfgReadOnly 时模拟写盘失败且不改当前配置。
func (f *fakeBackend) SetScriptHooks(list []backend.ScriptHookConfig) error {
	if f.cfgReadOnly {
		return errors.New("写盘失败：配置文件只读")
	}
	norm := make([]backend.ScriptHookConfig, 0, len(list))
	for i, h := range list {
		if strings.TrimSpace(h.Event) == "" {
			return fmt.Errorf("hooks[%d]: 未知事件", i)
		}
		if strings.TrimSpace(h.Command) == "" {
			return fmt.Errorf("hooks[%d]: 命令不能为空", i)
		}
		h.Args = append([]string(nil), h.Args...)
		if h.OnFailure == "" {
			h.OnFailure = backend.ScriptHookFailureBlock
		}
		if h.TimeoutSeconds == 0 {
			h.TimeoutSeconds = backend.ScriptHookDefaultTimeoutSeconds
		}
		norm = append(norm, h)
	}
	if len(norm) == 0 {
		norm = nil
	}
	f.hooks = norm
	f.hookSet = append(f.hookSet, norm)
	return nil
}

func (f *fakeBackend) Permissions() backend.PermissionSettings { return f.perm }

func (f *fakeBackend) SetPermissionMode(target, mode string) error {
	if f.permErr != nil {
		return f.permErr
	}
	f.permCalls = append(f.permCalls, [2]string{target, mode})
	if f.perm.Tools == nil {
		f.perm.Tools = map[string]string{}
	}
	switch target {
	case backend.PermissionTargetDefault:
		f.perm.Default = mode
	case backend.PermissionTargetOutsideWorkspace:
		f.perm.OutsideWorkspace = mode
	default:
		if mode == "" {
			delete(f.perm.Tools, target)
		} else {
			f.perm.Tools[target] = mode
		}
	}
	return nil
}

func (f *fakeBackend) SetMCPServerEnabled(name string, enabled bool) error {
	f.mcpToggles = append(f.mcpToggles, fakeMCPToggle{name: name, enabled: enabled})
	return f.mcpToggleErr
}

func (f *fakeBackend) GetSkill(name string) (backend.Skill, bool) {
	s, ok := f.existingSkills[name]
	return s, ok
}

func (f *fakeBackend) WriteSkill(srcName, content string) error {
	fm, err := backend.ParseSkillMD([]byte(content))
	if err != nil {
		return err
	}
	name := fm.Name
	if _, exists := f.existingSkills[name]; exists && srcName != name {
		return fmt.Errorf("已存在同名技能：%s", name)
	}
	f.skillCalls = append(f.skillCalls, "write:"+name)
	if f.writeSkillErr != nil {
		return f.writeSkillErr
	}
	if f.existingSkills == nil {
		f.existingSkills = map[string]backend.Skill{}
	}
	f.existingSkills[name] = backend.Skill{}
	// 与真实后端一致：编辑改名时写新目录成功后删旧目录。
	if srcName != "" && srcName != name {
		f.skillCalls = append(f.skillCalls, "delete:"+srcName)
		delete(f.existingSkills, srcName)
	}
	return nil
}

func (f *fakeBackend) DeleteSkill(name string) error {
	f.skillCalls = append(f.skillCalls, "delete:"+name)
	delete(f.existingSkills, name)
	return nil
}

func (f *fakeBackend) ListPlugins() []backend.PluginInfo {
	f.pluginListCalls++
	return append([]backend.PluginInfo(nil), f.plugins...)
}

func (f *fakeBackend) InstallPluginDir(path string) (string, error) {
	f.pluginInstallDir = path
	if f.pluginErr != nil {
		return "", f.pluginErr
	}
	return "demo-plugin", nil
}

func (f *fakeBackend) ImportPluginZip(zipPath string) (string, error) {
	f.pluginImportZip = zipPath
	if f.pluginErr != nil {
		return "", f.pluginErr
	}
	return "zip-plugin", nil
}

func (f *fakeBackend) SetPluginEnabled(name string, enabled bool) error {
	f.pluginSet = append(f.pluginSet, fakePluginSet{name: name, enabled: enabled})
	if f.pluginErr != nil {
		return f.pluginErr
	}
	for i := range f.plugins {
		if f.plugins[i].Name == name {
			f.plugins[i].Enabled = enabled
		}
	}
	return nil
}

func (f *fakeBackend) RemovePlugin(name string) error {
	f.pluginRemoved = append(f.pluginRemoved, name)
	if f.pluginErr != nil {
		return f.pluginErr
	}
	out := f.plugins[:0]
	for _, p := range f.plugins {
		if p.Name != name {
			out = append(out, p)
		}
	}
	f.plugins = out
	return nil
}

func (f *fakeBackend) ConnectMCPServer(name string) string {
	f.mcpConnects = append(f.mcpConnects, name)
	return f.mcpConnectErr
}

func (f *fakeBackend) ListSlashCommands() []backend.SlashCommandInfo {
	return append([]backend.SlashCommandInfo(nil), f.slashCommands...)
}

func (f *fakeBackend) GetPluginConfig(name string) (backend.PluginConfigInfo, error) {
	if f.pluginConfigErr != nil {
		return backend.PluginConfigInfo{}, f.pluginConfigErr
	}
	info, ok := f.pluginConfigs[name]
	if !ok {
		return backend.PluginConfigInfo{}, fmt.Errorf("插件 %q 不存在", name)
	}
	return info, nil
}

func (f *fakeBackend) SetPluginConfig(name string, values map[string]any) error {
	copied := make(map[string]any, len(values))
	for k, v := range values {
		copied[k] = v
	}
	f.pluginConfigSet = append(f.pluginConfigSet, fakePluginConfigSet{name: name, values: copied})
	if f.pluginConfigErr != nil {
		return f.pluginConfigErr
	}
	return nil
}

func (f *fakeBackend) ListSubagents() []backend.SubagentDef {
	f.subagentListCall++
	out := make([]backend.SubagentDef, len(f.subagents))
	for i, d := range f.subagents {
		d.Tools = append([]string(nil), d.Tools...)
		d.MCPServers = append([]string(nil), d.MCPServers...)
		out[i] = d
	}
	return out
}

func (f *fakeBackend) DefaultSubagent() backend.SubagentDef {
	if f.defaultSubagent.Name != "" {
		return f.defaultSubagent
	}
	return backend.SubagentDef{
		Name:        backend.DefaultSubagentName,
		Description: backend.DefaultSubagentDescription,
		Prompt:      backend.DefaultSubagentPrompt,
		Model:       f.cfg.SubagentModel,
		Tools:       backend.DefaultSubagentTools(),
	}
}

func (f *fakeBackend) SaveDefaultSubagent(def backend.SubagentDef) error {
	copied := def
	copied.Name = backend.DefaultSubagentName
	copied.Tools = append([]string(nil), def.Tools...)
	f.defaultSubagentSaves = append(f.defaultSubagentSaves, copied)
	if f.subagentErr != nil {
		return f.subagentErr
	}
	f.defaultSubagent = copied
	f.cfg.SubagentModel = copied.Model
	return nil
}

func (f *fakeBackend) SaveSubagent(def backend.SubagentDef) error {
	copied := def
	copied.Tools = append([]string(nil), def.Tools...)
	copied.MCPServers = append([]string(nil), def.MCPServers...)
	f.subagentSaves = append(f.subagentSaves, copied)
	if f.subagentErr != nil {
		return f.subagentErr
	}
	for i := range f.subagents {
		if f.subagents[i].Name == def.Name {
			f.subagents[i] = copied
			return nil
		}
	}
	f.subagents = append(f.subagents, copied)
	return nil
}

func (f *fakeBackend) DeleteSubagent(name string) error {
	f.subagentDeletes = append(f.subagentDeletes, name)
	if f.subagentErr != nil {
		return f.subagentErr
	}
	for i := range f.subagents {
		if f.subagents[i].Name == name {
			f.subagents = append(f.subagents[:i], f.subagents[i+1:]...)
			return nil
		}
	}
	return fmt.Errorf("子代理不存在：%s", name)
}

func (f *fakeBackend) ListMarketplaces() []backend.MarketplaceInfo {
	out := make([]backend.MarketplaceInfo, len(f.marketplaces))
	for i, mk := range f.marketplaces {
		mk.Plugins = append([]backend.MarketplacePluginInfo(nil), mk.Plugins...)
		out[i] = mk
	}
	return out
}

func (f *fakeBackend) AddMarketplace(source string) (string, error) {
	f.marketAdded = append(f.marketAdded, source)
	if f.marketErr != nil {
		return "", f.marketErr
	}
	name := source
	if i := strings.LastIndexAny(name, "/\\"); i >= 0 {
		name = name[i+1:]
	}
	if name == "" {
		name = "market"
	}
	f.marketplaces = append(f.marketplaces, backend.MarketplaceInfo{Name: name, Source: source})
	return name, nil
}

func (f *fakeBackend) RemoveMarketplace(name string) error {
	f.marketRemoved = append(f.marketRemoved, name)
	if f.marketErr != nil {
		return f.marketErr
	}
	out := f.marketplaces[:0]
	for _, mk := range f.marketplaces {
		if mk.Name != name {
			out = append(out, mk)
		}
	}
	f.marketplaces = out
	return nil
}

func (f *fakeBackend) RefreshMarketplace(name string) error {
	f.marketRefreshed = append(f.marketRefreshed, name)
	return f.marketErr
}

func (f *fakeBackend) InstallMarketplacePlugin(market, pluginName string) (string, error) {
	f.marketInstalled = append(f.marketInstalled, [2]string{market, pluginName})
	if f.marketErr != nil {
		return "", f.marketErr
	}
	return pluginName, nil
}

func (f *fakeBackend) UpdateMarketplacePlugin(market, pluginName string) (string, error) {
	f.marketUpdated = append(f.marketUpdated, [2]string{market, pluginName})
	if f.marketErr != nil {
		return "", f.marketErr
	}
	return pluginName, nil
}

func (f *fakeBackend) DisconnectMCPServer(name string) {
	f.mcpDisconnected = append(f.mcpDisconnected, name)
}

func (f *fakeBackend) GetMCPServerConfig(name string) (backend.MCPServerConfig, bool) {
	cfg, ok := f.mcpConfigs[name]
	return cfg, ok
}

func (f *fakeBackend) AddMCPServer(name, transport, url, command string, args, env []string, headers map[string]string, authType string) error {
	cfg := backend.MCPServerConfig{
		Transport: transport,
		URL:       url,
		Command:   command,
		Args:      append([]string(nil), args...),
		Env:       append([]string(nil), env...),
		Headers:   headers,
		AuthType:  authType,
	}
	if f.mcpConfigs == nil {
		f.mcpConfigs = map[string]backend.MCPServerConfig{}
	}
	if old, ok := f.mcpConfigs[name]; ok {
		cfg.Enabled = old.Enabled
	} else {
		cfg.Enabled = true
	}
	f.mcpConfigs[name] = cfg
	f.mcpSaves = append(f.mcpSaves, fakeMCPSave{name: name, cfg: cfg})
	return nil
}

func (f *fakeBackend) RemoveMCPServer(name string) error {
	f.mcpRemoved = append(f.mcpRemoved, name)
	return f.mcpRemoveErr
}

// newTestApp 构造测试用 chatApp：状态初始化统一走 newChatApp
// （与生产 Run 同一构造路径，保证「全部 map 已初始化」的防御只此一处）。
func newTestApp(nav string) (*chatApp, *fakeBackend) {
	fake := &fakeBackend{
		pausedJobs: map[string]bool{},
		cfg: backend.ConfigInfo{
			Models:        []backend.ModelEntry{{Name: "m1"}},
			ActiveModel:   "m1",
			MemoryEnabled: true,
		},
	}
	app := newChatApp(fake)
	app.nav = nav
	app.navForPoll.Store(nav)
	app.model.models = fake.cfg.Models
	app.model.defaultModel = fake.cfg.ActiveModel
	app.model.activeModel = fake.cfg.ActiveModel
	app.workspace.current = fake.cfg.WorkDir
	app.workspace.recent = append([]string(nil), fake.recent...)
	return app, fake
}

// ---- 新增能力桩：用户命令 / 附件 / 搜索 / 主题 / 备份 ----

func (f *fakeBackend) SendQueuedNow(displays []string) ([]string, error) {
	f.queuedTakeCalls = append(f.queuedTakeCalls, append([]string(nil), displays...))
	if f.queuedTakeErr != nil {
		return nil, f.queuedTakeErr
	}
	if f.queuedTakeResult != nil {
		return append([]string(nil), f.queuedTakeResult...), nil
	}
	return append([]string(nil), displays...), nil
}

func (f *fakeBackend) SubmitWithFiles(input string, paths []string) error {
	if f.submitFilesErr != nil {
		return f.submitFilesErr
	}
	if f.submitBusy {
		return backend.ErrTurnBusy
	}
	if len(paths) > 0 {
		f.submitted = append(f.submitted, input+" [files:"+strings.Join(paths, ",")+"]")
	} else {
		f.submitted = append(f.submitted, input)
	}
	return nil
}

func (f *fakeBackend) UsageStats() backend.UsageSnapshot {
	return backend.UsageSnapshot{Models: map[string]backend.UsageBucket{}, ModelTotal: map[string]backend.UsageBucket{}, SessionModels: map[string]backend.UsageBucket{}}
}

func (f *fakeBackend) ModelHealth() []backend.ModelHealthInfo { return f.modelHealth }

func (f *fakeBackend) SessionModel() string {
	if f.cfg.SessionModel != "" {
		return f.cfg.SessionModel
	}
	return f.cfg.ActiveModel
}

func (f *fakeBackend) SetSessionModel(name string) error {
	if err := f.SetActiveModel(name); err != nil {
		return err
	}
	f.cfg.SessionModel = name
	return nil
}

func (f *fakeBackend) SearchSessions(query string) []backend.SessionSearchHit {
	q := strings.ToLower(strings.TrimSpace(query))
	out := []backend.SessionSearchHit{}
	if q == "" {
		return out
	}
	for _, s := range f.sessions {
		if strings.Contains(strings.ToLower(s.Title), q) {
			out = append(out, backend.SessionSearchHit{SessionID: s.ID, Title: s.Title, UpdatedAt: s.UpdatedAt, TurnIndex: -1, Field: "title", Snippet: s.Title})
		}
	}
	return out
}

func (f *fakeBackend) ListUserCommands() []backend.UserCommandInfo {
	return append([]backend.UserCommandInfo(nil), f.userCommandInfos...)
}
func (f *fakeBackend) GetUserCommand(name string) (backend.UserCommand, bool) {
	cmd, ok := f.userCommands[name]
	return cmd, ok
}

func (f *fakeBackend) SaveUserCommand(srcName, content string) error {
	f.userCommandSaves = append(f.userCommandSaves, srcName+"|"+content)
	return nil
}

func (f *fakeBackend) DeleteUserCommand(name string) error {
	delete(f.userCommands, name)
	return nil
}

func (f *fakeBackend) CheckUpdate() (backend.UpdateInfo, error) {
	return backend.UpdateInfo{}, nil
}
func (f *fakeBackend) SaveModelsAndRouting(models []backend.ModelEntry, active, utility, subagent string, fallbacks []string) error {
	if err := f.SaveModels(models, active); err != nil {
		return err
	}
	return f.SetModelRouting(utility, subagent, fallbacks)
}

func (f *fakeBackend) SetModelRouting(utility, subagent string, fallbacks []string) error {
	f.modelRoutingSet = [3]any{utility, subagent, fallbacks}
	return nil
}

func (f *fakeBackend) ExportUsage(path string) error {
	f.usageExportPath = path
	return nil
}
func (f *fakeBackend) TestModel(entry backend.ModelEntry) error { return f.testModelErr }
func (f *fakeBackend) FetchModelList(entry backend.ModelEntry) ([]string, error) {
	return append([]string(nil), f.fetchedModels...), nil
}

// testUserTexts 提取时间线中按顺序出现的用户输入文本，供测试断言。
func testUserTexts(tr *turnRecord) []string {
	if tr == nil {
		return nil
	}
	var out []string
	for _, it := range tr.items {
		if it.kind == backend.TurnItemKindUser {
			out = append(out, it.text)
		}
	}
	return out
}
