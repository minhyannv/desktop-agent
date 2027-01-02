package frontend

import "desktop-agent/backend"

// 前端按领域定义后端端口（接口定义在消费方）：ChatAPI 对话回合、
// SessionAPI 会话与计划、CronAPI 定时任务、CapabilityAPI 工具/MCP/技能/记忆、
// SettingsAPI 运行时配置。backend.System 实现全部角色；测试可整体替换，
// 新页面也可只依赖所需角色接口。
type ChatAPI interface {
	StateVersion() uint64                // 后端单调状态版本（纯内存读，用于快照一致性核对）
	Submit(sessionID, input string) bool // 提交用户输入开始回合；会话忙时返回 false
	// SendQueuedNow 把指定会话当前回合排队中的插话立即作为下一回合发送。
	SendQueuedNow(sessionID string, displays []string) ([]string, error)
	// 带本地图片附件提交指定会话回合（阻塞读图/编码，调用方应放在后台线程）。
	// nil=已受理；error=可直接展示的失败原因（附件校验失败或 backend.ErrTurnBusy）。
	SubmitWithFiles(sessionID, input string, paths []string) error
	Steer(sessionID, input string) error                 // 向指定会话进行中的回合插入引导消息；不可插入时返回原因
	Cancel(sessionID string)                             // 请求中断指定会话当前进行中的回合（幂等）
	ContextUsage(sessionID string) backend.ContextUsage  // 指定会话上下文占用快照（token 估算 + 压缩状态）
	ModelHealth() []backend.ModelHealthInfo              // 模型运行时健康状态
	HistoryTurns(sessionID string) []backend.TurnSummary // 跨重启持久化的回合摘要（恢复对话展示）
	SetOnEvent(fn func(backend.AgentEvent))              // 注册事件回调（唯一事件通道）
	SetPermissionAsker(fn backend.PermissionAsker)       // 注册权限确认通道（未注册时后端安全拒绝）
	SetUserAsker(fn backend.UserAsker)                   // 注册用户提问通道（未注册时 ask_user 自动降级）
}

type SessionAPI interface {
	ListSessions() []backend.SessionMeta                                      // 全部会话列表（按更新时间倒序）
	NewSession(workspaceID string, isolate bool) (backend.SessionMeta, error) // 在工作区新建会话；isolate 时创建 git worktree
	DeleteSession(id string, force bool) error                                // 删除会话（运行中拒绝；worktree 有未提交改动时需 force）
	SessionModel(sessionID string) string                                     // 指定会话生效模型
	SetSessionModel(sessionID, name string) error                             // 设置指定会话模型覆盖
	ListTodos(sessionID string) []backend.Todo                                // 指定会话 agent 计划快照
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
	ListTools() []backend.ToolInfo                     // 内置工具快照
	ListMCPServers() []backend.MCPServerStatus         // MCP 服务器状态快照
	ListSkills() []backend.SkillEntry                  // 技能快照
	ListSubagentTools() []string                       // 子代理可用的内置工具名快照（后端注册表为准）
	GetMemory() string                                 // 读取整份记忆（MEMORY.md 纯文本）
	WriteMemory(content string) error                  // 覆盖整份记忆（空内容清除）
	GetSoul() string                                   // 读取人格设定（SOUL.md）当前内容
	WriteSoul(content string) error                    // 保存人格设定（空内容清除文件）
	GetSkill(name string) (backend.Skill, bool)        // 读取单个技能完整内容（编辑用）
	WriteSkill(srcName, content string) error          // 写入完整 SKILL.md（校验错误返回给 UI）
	ImportSkillZip(zipPath string) (string, error)     // 从 zip 导入技能（返回技能名）
	DeleteSkill(name string) error                     // 删除技能
	ConnectMCPServer(name string) string               // 连接一个 MCP 服务器（同步；空串=成功，非空=失败原因；支持 OAuth 交互授权）
	DisconnectMCPServer(name string)                   // 断开一个 MCP 服务器连接（幂等）
	SetURLOpener(fn func(string))                      // 注册打开系统浏览器的回调（MCP OAuth 授权用）
	ListSubagents() []backend.SubagentDef              // 用户自定义具名子代理定义快照（按名称排序）
	DefaultSubagent() backend.SubagentDef              // 内置默认子代理配置快照（不可删除）
	SaveSubagent(def backend.SubagentDef) error        // 新增/覆盖自定义具名子代理并落盘
	SaveDefaultSubagent(def backend.SubagentDef) error // 保存内置默认子代理配置（名称固定 default）
	DeleteSubagent(name string) error                  // 删除自定义具名子代理
	ListUserCommands() []backend.UserCommandInfo       // 用户自定义斜杠命令
	GetUserCommand(name string) (backend.UserCommand, bool)
	SaveUserCommand(srcName, content string) error
	DeleteUserCommand(name string) error
}

type SettingsAPI interface {
	Config() backend.ConfigInfo // 配置快照
	// 工作区注册表（全局工作区列表、添加/移除；重名/重叠由后端校验）。
	Workspaces() []backend.Workspace
	CreateWorkspace(dir string) (backend.Workspace, error)
	WorkspaceIsGit(id string) bool // 实时检测工作区当前是否为 Git 仓库
	RemoveWorkspace(id string) error
	// Git worktree 任务：查看隔离目录相对基准的差异、合并前状态、合并回工作区仓库。
	WorktreeDiff(sessionID string) (string, error)
	WorktreeStatus(sessionID string) (backend.WorktreeStatus, error)
	MergeWorktree(sessionID string) error
	ExportLogs(path string) error                                                                                            // 把日志文件夹打包为 zip 写入用户选定路径
	SaveModelsAndSubagentModel(models []backend.ModelEntry, active, subagent string) error                                   // 原子保存模型与默认子代理模型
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
	CheckUpdate() (backend.UpdateInfo, error)
	InstallUpdate() error
	ExportBackup(path string) error
	ImportBackup(path string) (*backend.BackupImportSummary, error)
	TestModel(entry backend.ModelEntry) error
	FetchModelList(entry backend.ModelEntry) ([]string, error)
}

type PluginAPI interface {
	ListPlugins() []backend.PluginInfo // 已安装技能插件快照（含加载失败条目）
	RemovePlugin(name string) error    // 卸载插件并移除其提供的技能
	// 用户自定义斜杠命令列表（输入展开由后端提交链路完成）。
	ListSlashCommands() []backend.SlashCommandInfo
	// 插件市场：列表、添加、移除、刷新与从市场安装/更新技能插件。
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
