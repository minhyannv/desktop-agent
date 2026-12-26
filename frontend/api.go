package frontend

import "desktop-agent/backend"

// 前端按领域定义后端端口（接口定义在消费方）：ChatAPI 对话回合、
// SessionAPI 会话与计划、CronAPI 定时任务、CapabilityAPI 工具/MCP/技能/记忆、
// SettingsAPI 运行时配置。backend.System 实现全部角色；测试可整体替换，
// 新页面也可只依赖所需角色接口。
type ChatAPI interface {
	StateVersion() uint64                              // 后端单调状态版本（纯内存读，用于快照一致性核对）
	Submit(input string) bool                          // 提交用户输入开始回合；忙时返回 false
	SubmitWithFiles(input string, paths []string) bool // 带本地图片附件提交回合
	Steer(input string) error                          // 向进行中的回合插入引导消息；不可插入时返回原因
	Cancel()                                           // 请求中断当前进行中的回合（幂等）
	ContextUsage() backend.ContextUsage                // 上下文占用快照（token 估算 + 压缩状态）
	UsageStats() backend.UsageSnapshot                 // token 用量统计快照
	ModelHealth() []backend.ModelHealthInfo            // 模型运行时健康状态
	HistoryTurns() []backend.TurnSummary               // 跨重启持久化的回合摘要（恢复对话展示）
	SetOnEvent(fn func(backend.AgentEvent))            // 注册事件回调（唯一事件通道）
	SetPermissionAsker(fn backend.PermissionAsker)     // 注册权限确认通道（未注册时后端安全拒绝）
	SetUserAsker(fn backend.UserAsker)                 // 注册用户提问通道（未注册时 ask_user 自动降级）
}

type SessionAPI interface {
	ListSessions() []backend.SessionMeta                             // 会话列表（按更新时间倒序）
	SessionID() string                                               // 后端当前会话 ID（会话同步的权威来源）
	NewSession() string                                              // 新建会话并切换（返回新会话 ID）
	SwitchSession(id string) bool                                    // 切换会话（重置并加载目标会话历史）
	RenameSession(id, title string) bool                             // 重命名会话标题（空标题/不存在返回 false）
	ExportSession(id, path string) error                             // 把指定会话导出为 Markdown 到用户选定路径
	DeleteSession(id string) bool                                    // 删除会话
	SearchSessions(query string) []backend.SessionSearchHit          // 会话全文搜索
	SessionModel() string                                            // 当前会话生效模型
	SetSessionModel(name string) error                               // 设置当前会话模型覆盖
	EditAndResend(turnIndex int, input string, files []string) error // 编辑历史消息并携带图片附件重新提交
	BranchSession(turnIndex int) (string, error)                     // 从指定回合创建分支会话
	ListTodos() []backend.Todo                                       // agent 计划快照（todo_write 写入，按会话隔离）
}

type CronAPI interface {
	ListCronJobs() []backend.CronJob                             // cron 任务快照
	CreateCronJob(spec backend.JobSpec) (backend.CronJob, error) // 创建定时任务
	UpdateCronJob(id string, spec backend.JobSpec) error         // 修改定时任务（保 ID；调度定义/内容）
	DeleteCronJob(id string) bool                                // 删除定时任务（不存在返回 false）
	CronRuns(jobID string) []backend.CronRunRecord               // 定时任务运行历史（新的在前；独立会话执行的落盘记录）
	CronRunning() map[string]bool                                // 正在执行的定时任务 ID 集合（运行态权威来源）
	RunCronNow(jobID string) bool                                // 手动触发一次定时任务（与到点触发同路径）
	PauseCronJob(id string, paused bool) bool                    // 停用/启用定时任务（落盘持久化）
	CancelCronRun(jobID string) bool                             // 取消任务正在执行中的运行
}

type CapabilityAPI interface {
	ListTools() []backend.ToolInfo                      // 内置工具快照
	ListMCPServers() []backend.MCPServerStatus          // MCP 服务器状态快照
	ListSkills() []backend.SkillEntry                   // 技能快照
	ListMemories() []backend.MemorySummary              // 记忆摘要快照（列表轻量加载，正文按需读取）
	GetMemory(title string) (backend.MemoryEntry, bool) // 按标题读取单条记忆（编辑用）
	WriteMemory(title, body string) error               // 新建/覆盖记忆（同标题原地覆盖）
	DeleteMemory(title string) error                    // 按标题删除记忆
	GetSoul() string                                    // 读取人格设定（SOUL.md）当前内容
	WriteSoul(content string) error                     // 保存人格设定（空内容清除文件）
	GetSkill(name string) (backend.Skill, bool)         // 读取单个技能完整内容（编辑用）
	WriteSkill(srcName, content string) error           // 写入完整 SKILL.md（校验错误返回给 UI）
	ImportSkillZip(zipPath string) (string, error)      // 从 zip 导入技能（返回技能名）
	DeleteSkill(name string) error                      // 删除技能
	ConnectMCPServer(name string) string                // 连接一个 MCP 服务器（同步；空串=成功，非空=失败原因；支持 OAuth 交互授权）
	DisconnectMCPServer(name string)                    // 断开一个 MCP 服务器连接（幂等）
	SetURLOpener(fn func(string))                       // 注册打开系统浏览器的回调（MCP OAuth 授权用）
	ListSubagents() []backend.SubagentDef               // 用户自定义具名子代理定义快照（按名称排序）
	SaveSubagent(def backend.SubagentDef) error         // 新增/覆盖自定义具名子代理并落盘
	DeleteSubagent(name string) error                   // 删除自定义具名子代理
	ListFileChanges() []backend.FileChange              // 工作区文件变更记录
	RollbackFileChange(id string) error                 // 回滚一条文件变更
	ClearFileChanges()                                  // 清空文件变更记录
	ListUserCommands() []backend.UserCommandInfo        // 用户自定义斜杠命令
	GetUserCommand(name string) (backend.UserCommand, bool)
	SaveUserCommand(srcName, content string) error
	DeleteUserCommand(name string) error
}

type SettingsAPI interface {
	Config() backend.ConfigInfo // 配置快照（含当前工作目录）
	// SwitchWorkspace 切换当前工作目录（校验存在、排除数据目录、回合/任务运行中拒绝）
	SwitchWorkspace(dir string) error
	// RecentWorkspaces 返回最近使用过的工作目录（最近在前，不含当前目录）
	RecentWorkspaces() []string
	ExportLogs(path string) error                                                                                            // 把日志文件夹打包为 zip 写入用户选定路径
	SetActiveModel(name string) error                                                                                        // 切换当前模型
	SaveModels(models []backend.ModelEntry, active string) error                                                             // 整体替换模型列表
	SaveModelsAndRouting(models []backend.ModelEntry, active, utility, subagent string, fallbacks []string) error            // 原子保存模型与路由
	SetSMTP(cfg backend.SMTPConfig) error                                                                                    // 更新 send_email 工具使用的 SMTP 配置
	ScriptHooks() []backend.ScriptHookConfig                                                                                 // 用户脚本 hook 配置快照（按配置顺序）
	SetScriptHooks(list []backend.ScriptHookConfig) error                                                                    // 整体替换用户脚本 hook 列表（下一次事件触发生效）
	TestSMTP(cfg backend.SMTPConfig, to string) error                                                                        // 用给定配置发测试邮件（不落盘）
	SetWebSearch(cfg backend.WebSearchConfig) error                                                                          // 更新联网搜索配置（web_search 工具后端/Key/结果数）
	MemoryEnabled() bool                                                                                                     // 记忆功能总开关当前状态
	SetMemoryEnabled(enabled bool) error                                                                                     // 更新记忆功能总开关并落盘
	SetTimezone(name string) error                                                                                           // 更新时区配置（空 = 跟随系统；get_current_time 使用）
	SetToolEnabled(name string, enabled bool) error                                                                          // 内置工具开关
	Permissions() backend.PermissionSettings                                                                                 // 工具审批配置快照（默认/越过工作区/按工具）
	SetPermissionMode(target, mode string) error                                                                             // 更新审批模式（target=default/outside_workspace/工具名；工具名传空 mode = 跟随默认）
	SetSkillEnabled(name string, enabled bool) error                                                                         // 技能开关
	SetSensitiveWordEnabled(enabled bool) error                                                                              // 敏感词检测开关
	SetMCPServerEnabled(name string, enabled bool) error                                                                     // MCP 服务器开关
	SetMCPToolEnabled(server, tool string, enabled bool) error                                                               // 服务器内单个 MCP 工具开关
	GetMCPServerConfig(name string) (backend.MCPServerConfig, bool)                                                          // 读取单个 MCP 服务器完整配置（编辑回填用）
	AddMCPServer(name, transport, url, command string, args, env []string, headers map[string]string, authType string) error // 新增/更新 MCP 服务器
	RemoveMCPServer(name string) error                                                                                       // 删除 MCP 服务器
	SetTheme(theme string) error
	SetLanguage(lang string) error
	SetUpdateSource(url string) error
	CheckUpdate() (backend.UpdateInfo, error)
	DownloadUpdate(url, destPath, sha string) error
	ExportBackup(path string) error
	ImportBackup(path string) (*backend.BackupImportSummary, error)
	SetModelRouting(utility, subagent string, fallbacks []string) error
	ExportUsage(path string) error
	TestModel(entry backend.ModelEntry) error
	FetchModelList(entry backend.ModelEntry) ([]string, error)
}

type PluginAPI interface {
	ListPlugins() []backend.PluginInfo                // 已安装插件快照（含加载失败条目）
	InstallPluginDir(path string) (string, error)     // 安装本地插件目录（不自动启用）
	ImportPluginZip(zipPath string) (string, error)   // 导入插件 zip（不自动启用）
	SetPluginEnabled(name string, enabled bool) error // 启用/停用插件（技能/MCP/hooks 随之挂载或卸载）
	RemovePlugin(name string) error                   // 移除插件（启用中的先停用）
	// 斜杠命令：已启用插件提供的命令列表与输入展开。
	ListSlashCommands() []backend.SlashCommandInfo
	ExpandSlashCommand(input string) (string, bool)
	// 插件 userConfig 配置表单读写。
	GetPluginConfig(name string) (backend.PluginConfigInfo, error)
	SetPluginConfig(name string, values map[string]any) error
	// 插件市场：列表、添加、移除、刷新与从市场安装插件。
	ListMarketplaces() []backend.MarketplaceInfo
	AddMarketplace(source string) (string, error)
	RemoveMarketplace(name string) error
	RefreshMarketplace(name string) error
	InstallMarketplacePlugin(market, pluginName string) (string, error)
	UpdateMarketplacePlugin(market, pluginName string) (string, error)
}

// Backend 是 chatApp 依赖的完整后端能力组合。
type Backend interface {
	ChatAPI
	SessionAPI
	CronAPI
	CapabilityAPI
	PluginAPI
	SettingsAPI
}
