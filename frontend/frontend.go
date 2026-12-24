package frontend

import (
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/components/chat"
	shell "github.com/oneo-me/onevra/source/shells/sidebar"

	"desktop-agent/backend"
	logkit "desktop-agent/backend/logger"
	"desktop-agent/backend/safego"
	"desktop-agent/backend/textutil"
)

// 前端按领域定义后端端口（接口定义在消费方）：ChatAPI 对话回合、
// SessionAPI 会话与计划、CronAPI 定时任务、CapabilityAPI 工具/MCP/技能/记忆、
// SettingsAPI 运行时配置。backend.System 实现全部角色；测试可整体替换，
// 新页面也可只依赖所需角色接口。
type ChatAPI interface {
	Submit(input string) bool                          // 提交用户输入开始回合；忙时返回 false
	SubmitWithFiles(input string, paths []string) bool // 带本地附件提交回合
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
	ListSessions() []backend.SessionMeta                    // 会话列表（按更新时间倒序）
	SessionID() string                                      // 后端当前会话 ID（会话同步的权威来源）
	NewSession() string                                     // 新建会话并切换（返回新会话 ID）
	SwitchSession(id string) bool                           // 切换会话（重置并加载目标会话历史）
	RenameSession(id, title string) bool                    // 重命名会话标题（空标题/不存在返回 false）
	ExportSession(id, path string) error                    // 把指定会话导出为 Markdown 到用户选定路径
	DeleteSession(id string) bool                           // 删除会话
	SearchSessions(query string) []backend.SessionSearchHit // 会话全文搜索
	SessionModel() string                                   // 当前会话生效模型
	SetSessionModel(name string) error                      // 设置当前会话模型覆盖
	EditAndResend(turnIndex int, input string) error        // 编辑历史消息并重新提交
	BranchSession(turnIndex int) (string, error)            // 从指定回合创建分支会话
	ListTodos() []backend.Todo                              // agent 计划快照（todo_write 写入，按会话隔离）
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
	ListTools() []backend.ToolInfo                       // 内置工具快照
	ListMCPServers() []backend.MCPServerStatus           // MCP 服务器状态快照
	ListSkills() []backend.SkillEntry                    // 技能快照
	ListMemories() []backend.MemorySummary               // 记忆摘要快照（列表轻量加载，正文按需读取）
	SearchMemories(query string) []backend.MemorySummary // 按关键词全文搜索记忆（标题+正文）
	GetMemory(title string) (backend.MemoryEntry, bool)  // 按标题读取单条记忆（编辑用）
	WriteMemory(title, body string) error                // 新建/覆盖记忆（同标题原地覆盖）
	DeleteMemory(title string) error                     // 按标题删除记忆
	GetSkill(name string) (backend.Skill, bool)          // 读取单个技能完整内容（编辑用）
	WriteSkill(srcName, content string) error            // 写入完整 SKILL.md（校验错误返回给 UI）
	ImportSkillZip(zipPath string) (string, error)       // 从 zip 导入技能（返回技能名）
	DeleteSkill(name string) error                       // 删除技能
	ConnectMCPServer(name string) string                 // 连接一个 MCP 服务器（同步；空串=成功，非空=失败原因）
	DisconnectMCPServer(name string)                     // 断开一个 MCP 服务器连接（幂等）
	ListSubagents() []backend.SubagentDef                // 用户自定义具名子代理定义快照（按名称排序）
	SaveSubagent(def backend.SubagentDef) error          // 新增/覆盖自定义具名子代理并落盘
	DeleteSubagent(name string) error                    // 删除自定义具名子代理
	ListFileChanges() []backend.FileChange               // 工作区文件变更记录
	RollbackFileChange(id string) error                  // 回滚一条文件变更
	ClearFileChanges()                                   // 清空文件变更记录
	ListUserCommands() []backend.UserCommandInfo         // 用户自定义斜杠命令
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
	ExportLogs(path string) error                                                                           // 把日志文件夹打包为 zip 写入用户选定路径
	SetActiveModel(name string) error                                                                       // 切换当前模型
	SaveModels(models []backend.ModelEntry, active string) error                                            // 整体替换模型列表
	SetSMTP(cfg backend.SMTPConfig) error                                                                   // 更新 send_email 工具使用的 SMTP 配置
	ScriptHooks() []backend.ScriptHookConfig                                                                // 用户脚本 hook 配置快照（按配置顺序）
	SetScriptHooks(list []backend.ScriptHookConfig) error                                                   // 整体替换用户脚本 hook 列表（下一次事件触发生效）
	TestSMTP(cfg backend.SMTPConfig, to string) error                                                       // 用给定配置发测试邮件（不落盘）
	SetWebSearch(cfg backend.WebSearchConfig) error                                                         // 更新联网搜索配置（web_search 工具后端/Key/结果数）
	MemoryEnabled() bool                                                                                    // 记忆功能总开关当前状态
	SetMemoryEnabled(enabled bool) error                                                                    // 更新记忆功能总开关并落盘
	SetTimezone(name string) error                                                                          // 更新时区配置（空 = 跟随系统；get_current_time 使用）
	SetToolEnabled(name string, enabled bool) error                                                         // 内置工具开关
	Permissions() backend.PermissionSettings                                                                // 工具审批配置快照（默认/越过工作区/按工具）
	SetPermissionMode(target, mode string) error                                                            // 更新审批模式（target=default/outside_workspace/工具名；工具名传空 mode = 跟随默认）
	SetSkillEnabled(name string, enabled bool) error                                                        // 技能开关
	SetSensitiveWordEnabled(enabled bool) error                                                             // 敏感词检测开关
	SetMCPServerEnabled(name string, enabled bool) error                                                    // MCP 服务器开关
	SetMCPToolEnabled(server, tool string, enabled bool) error                                              // 服务器内单个 MCP 工具开关
	GetMCPServerConfig(name string) (backend.MCPServerConfig, bool)                                         // 读取单个 MCP 服务器完整配置（编辑回填用）
	AddMCPServer(name, transport, url, command string, args, env []string, headers map[string]string) error // 新增/更新 MCP 服务器
	RemoveMCPServer(name string) error                                                                      // 删除 MCP 服务器
	SetTheme(theme string) error
	SetLanguage(lang string) error
	SetUpdateSource(url string) error
	CheckUpdate() (backend.UpdateInfo, error)
	DownloadUpdate(url, destPath, sha string) error
	ExportBackup(path string) error
	ImportBackup(path string) error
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

// convEntry 是对话流中的一项：一个回合或一条系统提示。
type convEntry struct {
	turn   *turnRecord // 非 nil 时为回合
	system string      // 非 turn 时的系统提示文案
}

// subStep 是子代理在 task 工具行内的一条进度（轮次/工具调用）。
// 事件即时追加，展开 task 行即可看到完整层级。
type subStep struct {
	id     string
	action string // 轮次/工具名
	detail string // 头部单行预览
	output string // 结果摘要/汇总输出
	status chat.Status
}

// toolCall 记录回合内的一次工具调用（活动卡）。
type toolCall struct {
	id         string // 稳定 ID（活动卡 Key 与状态归属）
	callID     string // 后端 tool_call ID（并行调用配对）
	action     string // 工具名
	detail     string // 调用目标/说明
	output     string // 完成后的输出预览（回合摘要落档用）
	fullOutput string // 本次运行内的完整输出（展开查看；重启后从落盘文件回读）
	status     chat.Status
	state      chat.ActivityState // 展开与滚动状态，按工具调用保留
	runID      string             // 子代理运行 ID（仅 task 卡；sub_* 事件据此归属）
	subs       []subStep          // 子代理进度步骤（在 task 卡下依次渲染）
}

// turnRecord 是一个用户请求对应的完整回合：提示词、工具步骤、最终回复。
type turnRecord struct {
	id                string
	prompt            string
	status            chat.Status
	tools             []toolCall
	group             chat.GroupState // 工具步骤组的展开状态
	errText           string
	final             string         // 已定稿回复（markdown；多轮工具调用可累积多段）
	thinking          string         // 已定稿思考内容（各轮以空行连接）
	stream            string         // 当前 LLM 输出的未定稿增量（重试/换轮即丢弃）
	reasoningStream   string         // 当前 LLM 输出的未定稿思考增量（重试/换轮即丢弃）
	streamID          string         // stream 归属的 LLM 输出尝试 ID（正文与思考共用）
	thinkingCollapsed bool           // 思考过程块是否收起（默认展开）
	stopNote          string         // 用户中断提示（中性文案，区别于错误）
	steers            []string       // 回合运行中插入的引导消息（按插入顺序展示与恢复）
	state             chat.TurnState // 回合折叠状态，每回合独立保留
	turnIndex         int            // 对应持久化回合下标（编辑/分支用；-1 表示未知）
	files             []string       // 提交时携带的附件路径（仅本进程回合保留，重试时恢复附件）
}

// workspaceState 是当前工作目录与切换弹窗状态（全部主线程读写）。
type workspaceState struct {
	current string   // 当前工作目录
	recent  []string // 最近使用目录（最近在前，不含当前目录）
	open    bool     // 切换弹窗是否打开（DialogBase 用）
	err     string   // 切换失败原因（就地在弹窗展示）
	busy    bool     // 后台切换进行中（防重复提交）
}

// cronPanelState：定时任务面板状态（任务快照、运行态、历史与新建/编辑草稿）。
type cronPanelState struct {
	jobs        []backend.CronJob
	runs        map[string][]backend.CronRunRecord // 运行历史缓存（jobID → 最新在前）
	running     map[string]bool                    // 运行中任务（后端快照 ∪ 事件/点击乐观态）
	pending     map[string]bool                    // 已收到 fire 但尚未收到 end 的任务（乐观态来源）
	runningSeq  uint64                             // 最近一次运行态事件的快照序号；更早快照不覆盖运行态
	jobsSeq     uint64                             // 最近一次任务定义乐观更新的快照序号；更早快照不覆盖任务状态
	expanded    map[string]bool                    // 运行历史展开态（jobID → 展开）
	editDraft   map[string]*cronEditDraft          // 编辑草稿（jobID → 草稿；nil = 未展开编辑）
	editErr     map[string]string                  // 编辑就地错误（jobID → 原因；校验失败不落盘）
	createOpen  bool                               // 新建面板是否展开（默认折叠）
	draftExpr   string                             // 新建：cron 表达式或执行时刻
	draftPrompt string                             // 新建：触发内容
	draftOpts   cronKindDraft                      // 新建：任务类型草稿
	err         string                             // 创建失败原因（成功后清空）
}

// cronEditDraft 是编辑已有任务的完整草稿：类型、表达式/时刻与内容。
type cronEditDraft struct {
	expr   string // cron 表达式（一次性任务为执行时刻）
	prompt string // 触发内容
	opts   cronKindDraft
}

// mcpServerDraft 是 MCP 服务器新增/编辑表单的一份草稿（两个表单各持一份，互不串写）。
type mcpServerDraft struct {
	name      string // 名称（仅新增表单；编辑时名称固定）
	cmd       string
	args      string // 空格分隔的参数（stdio）
	env       string // 环境变量（stdio）：每行一条 "KEY=VALUE"
	url       string // 远程服务器 URL（sse/http）
	headers   string // 附加 HTTP 头（sse/http）：每行一条 "Key: Value"
	transport string // 传输类型：stdio（默认）/ sse / http
}

// toolsPanelState：工具面板状态（子标签、MCP 连接态与新增/编辑服务器草稿）。
type toolsPanelState struct {
	tab           string            // 子标签："builtin"（内置工具）| "mcp"（MCP 服务器）
	connecting    map[string]bool   // 正在连接中的 MCP 服务器（key: 服务器名）
	connectSeq    map[string]uint64 // 每个服务器最近一次连接请求的序号：旧请求完成后不清理新请求状态
	toggleSeq     map[string]uint64 // 每个服务器最近一次开关请求的序号：旧请求完成后不回滚新状态
	togglePending map[string]bool   // 开关请求进行中（禁用重复切换，避免并发写配置）
	mcpMinSeq     map[string]uint64 // 每个服务器可采信快照的最小序号：作废旧快照覆盖乐观开关
	addOpen       bool              // 新增 MCP 服务器表单是否展开（默认折叠，避免空页面长期占用）
	draft         mcpServerDraft    // 新增表单草稿
	draftErr      string            // 新增表单校验失败原因（成功后清空）
	editing       string            // 正在编辑的 MCP 服务器名；空 = 未展开编辑表单
	editDraft     mcpServerDraft    // 编辑表单草稿
	editErr       string            // 编辑表单校验/保存失败原因（成功后清空）
}

// settingsState：设置页草稿与回执状态（模型/连接与 SMTP 各一档）。
type settingsState struct {
	// 普通弹窗状态：含未保存修改时关闭需二次确认，避免静默丢草稿。
	baseline              map[string]string   // 各设置面板已保存/已初始化草稿指纹
	tab                   int                 // 设置弹窗当前分组：0 模型 / 1 助手 / 2 服务 / 3 审批与安全 / 4 关于
	modelTest             map[uint64]string   // 模型连通性测试/拉取状态（稳定行 ID → 文本）
	modelFetch            map[uint64][]string // 拉取到的模型列表（稳定行 ID → 模型 ID）
	modelRowSeq           uint64              // 模型行稳定 ID 递增序列（不随草稿重建归零）
	modelAsyncSeq         map[uint64]uint64   // 每行异步请求序号：过期回包按 ID+序号丢弃
	usageExporting        bool
	usageExportPath       string
	usageExportErr        string
	themeDraft            string // 主题草稿：system/light/dark
	langDraft             string // 界面语言草稿：zh/en
	uiStatus              string
	uiStatusOK            bool
	updateSourceDraft     string
	updateStatus          string
	updateStatusOK        bool
	updateInfo            *backend.UpdateInfo
	updateChecking        bool
	updateDownloading     bool
	backupStatus          string
	backupStatusOK        bool
	backupBusy            bool
	loaded                bool     // 草稿已从后端配置初始化（保存/重置后置 false 重建）
	draft                 cfgDraft // 模型列表编辑草稿（BaseURL/APIKey 每模型独立必填）
	status                string   // 保存/重置结果提示
	statusOK              bool     // true = 成功（强调色），false = 失败（危险色）
	diagPath              string   // 最近一次日志导出的文件路径（设置页展示）
	diagErr               string   // 最近一次日志导出的失败原因（成功时清空）
	exporting             bool     // 日志导出进行中（按钮禁用与「导出中…」态）
	smtpDraft             backend.SMTPConfig
	smtpPortDraft         string // 端口输入框绑定值（保存时校验并转 int）
	memEnabledDraft       bool   // 记忆功能总开关草稿
	memStatus             string // 记忆设置保存回执
	memStatusOK           bool
	smtpTestTo            string // 「发送测试邮件」的收件人
	smtpTesting           bool   // 测试发信进行中（按钮禁用）
	smtpStatus            string
	smtpStatusOK          bool
	swDraft               bool   // 敏感词检测开关草稿（用户输入命中即拦截）
	swStatus              string // 敏感词开关保存回执
	swStatusOK            bool
	webSearchDraft        backend.WebSearchConfig // 联网搜索草稿（provider/两把 Key/结果数）
	webSearchResultsDraft string                  // 结果数输入框绑定值（保存时校验并转 int）
	wsStatus              string                  // 联网搜索保存回执
	wsStatusOK            bool
	timezoneDraft         string // 时区草稿（空 = 跟随系统）
	tzStatus              string // 时区保存回执
	tzStatusOK            bool
	hooksDraft            []backend.ScriptHookConfig // 脚本 hook 列表草稿（与后端快照同步）
	hooksStatus           string                     // hook 保存/删除回执
	hooksStatusOK         bool
	hookAddOpen           bool                       // 新增 hook 表单展开
	hookAdd               hookDraft                  // 新增草稿
	hookAddErr            string                     // 新增校验/保存失败原因
	hookEditing           bool                       // 行内编辑表单展开
	hookEditIdx           int                        // 正在编辑的 hook 索引（hookEditing 为 true 时有效）
	hookEdit              hookDraft                  // 编辑草稿
	hookEditErr           string                     // 编辑校验/保存失败原因
	perm                  backend.PermissionSettings // 工具审批配置快照（每 2 秒刷新；变化时重建下拉绑定）
	permSel               selectSet                  // 审批模式下拉绑定（key：default / outside_workspace / 工具名）
	permStatus            string                     // 审批模式保存回执
	permStatusOK          bool
	permCustomOpen        bool                // 按工具定制折叠区是否展开（默认只展示全局审批）
	modelAdvanced         map[uint64]bool     // 模型高级参数折叠状态（稳定行 ID → 是否展开）
	cfg                   *backend.ConfigInfo // 设置页配置快照缓存（避免每帧重建；保存/切模型后失效）
	open                  bool                // 设置弹窗是否打开（全局浮层）
}

// skillEditState：技能/命令新建/编辑对话框状态。
// 用户直接编辑完整 SKILL.md（frontmatter + 正文），不分字段填写；
// 校验由后端做（严格 agentskills.io 规范），错误文案就地展示。
type skillEditState struct {
	open       bool
	isNew      bool   // true = 新建；false = 编辑已有
	name       string // 编辑已有时的原技能名（重命名时用它删旧目录）
	body       string // 完整 SKILL.md 内容（含 frontmatter）
	err        string // 校验错误/保存失败原因
	loading    bool   // 正在读取既有内容（读取完成前禁用保存，避免覆盖/为空）
	loadFailed bool   // 读取失败：关闭重开可重试
	saving     bool   // 后台保存进行中（防重复提交）
	gen        uint64 // 对话框会话代际：过期异步回调不得改写新打开的编辑状态
}

// memEditState：记忆新建/编辑对话框状态。
type memEditState struct {
	open       bool
	isNew      bool
	target     string // 编辑已有时的目标标题（标题即标识，用于拦截过期的异步加载结果）
	title      string
	body       string
	err        string
	loading    bool   // 正在读取既有记忆正文（读取完成前禁止保存，避免覆盖为空）
	loadFailed bool   // 读取失败：关闭重开可重试，期间禁止保存
	saving     bool   // 后台保存进行中（防重复提交）
	gen        uint64 // 对话框会话代际：过期异步回调不得改写新打开的编辑状态
}

// memSearchState 是记忆页全文搜索的异步状态：query 对应的 hits 到达后展示，
// seq 拦截乱序回包，避免旧关键词结果覆盖新关键词。
type memSearchState struct {
	query string
	hits  []backend.MemorySummary
	done  bool // 当前 query 的结果是否已到达（区分「搜索中」与「没有匹配」）
	seq   uint64
}

// pluginConfigState：插件 userConfig 编辑对话框状态。
type pluginConfigState struct {
	open       bool
	plugin     string
	fields     []backend.PluginConfigField
	values     map[string]*string          // 非布尔字段输入值（sensitive 初始为空 = 保持原值）
	bools      map[string]*bool            // 布尔字段开关指针
	multi      map[string]map[string]*bool // multiple+options 字段：选项 → 勾选指针
	err        string
	loading    bool // 读取配置声明与当前值中
	loadFailed bool // 读取配置失败：禁止保存空表单覆盖原配置
	saving     bool
	gen        uint64 // 对话框会话代际：过期异步加载/保存回调不得改写新打开的配置窗口
	saveSeq    uint64 // 当前保存请求序号：同一窗口内也只采信最后一次保存的回包
}

// subagentEditState：自定义子代理新建/编辑对话框状态。
type subagentEditState struct {
	open         bool
	isNew        bool
	originalName string
	name         string
	description  string
	model        string
	tools        string // 逗号或换行分隔的工具白名单
	mcpServers   string // 逗号或换行分隔的 MCP 服务器权限
	skills       string // 逗号或换行分隔的插件技能权限
	allMCP       bool
	allSkills    bool
	prompt       string
	err          string
	saving       bool
	gen          uint64
	saveSeq      uint64
}

// marketAddState：添加插件市场对话框状态。
type marketAddState struct {
	open   bool
	source string
	err    string
}

// permDialogState：权限确认对话框状态（回合 goroutine 与主线程的交接点）。
type permDialogState struct {
	pending *backend.PermissionRequest      // 待确认的权限请求（nil = 无；回合 goroutine 经 askPermission 置位）
	open    bool                            // 对话框 open 状态（DialogBase 用）
	result  chan backend.PermissionDecision // 决策通道（asker 阻塞等待；按钮/Esc 结算）
}

// askUserDialogState：提问对话框状态（回合 goroutine 与主线程的交接点）。
type askUserDialogState struct {
	pending *backend.UserQuestion   // 待作答的提问（nil = 无）
	open    bool                    // 对话框 open 状态（DialogBase 用）
	result  chan backend.UserAnswer // 答复通道（按钮/输入框/Esc/Stop 结算）
	draft   string                  // 自由文本输入框的持久草稿
	focus   uint64                  // FocusBind 目标值；每次打开递增以请求输入框聚焦
}

// toggleState：工具/技能/MCP 开关图（applyStateSnapshots 统一重建；
// 帧内变化经 toggleSet.commit 即时提交后端）。
type toggleState struct {
	toolOn    toggleSet // 内置工具开关
	skillOn   toggleSet // 技能开关
	mcpOn     toggleSet // MCP 服务器开关
	mcpToolOn toggleSet // MCP 服务器内逐工具开关（key: 服务器|工具名）
	pluginOn  toggleSet // 插件启用开关
}

// toggleSet 是一组「名字 → 开关指针」的即时绑定状态。
// on 是渲染用的稳定指针（跨帧复用，避免每帧新建指针破坏 Switch 绑定），
// sent 是已提交值，两者差异即一次用户操作。
type toggleSet struct {
	on   map[string]*bool
	sent map[string]bool
}

// newToggleSet 用初始开关图构造，sent 与 on 一致（首帧不算变化）。
func newToggleSet(on map[string]*bool) toggleSet {
	return toggleSet{on: on, sent: ptrBoolMap(on)}
}

// ptr 返回名字对应的稳定开关指针（缺失时按默认值创建）。
func (t *toggleSet) ptr(key string, def bool) *bool {
	if t.on == nil {
		t.on = make(map[string]*bool)
	}
	if t.sent == nil {
		t.sent = make(map[string]bool)
	}
	if p, ok := t.on[key]; ok && p != nil {
		return p
	}
	v := def
	t.on[key] = &v
	t.sent[key] = def
	return &v
}

// commit 检测开关相对已提交值的变化并提交：先调用 set，成功后才更新 sent；
// 同步失败时把指针回拨到已提交值（异步路径由调用方经 rollback 回滚）。
func (t *toggleSet) commit(key string, set func(bool) error) (changed bool, err error) {
	p, ok := t.on[key]
	if !ok || p == nil {
		return false, nil
	}
	if t.sent == nil {
		t.sent = make(map[string]bool)
	}
	prev, hadSent := t.sent[key]
	if !hadSent {
		prev = false
	}
	next := *p
	if next == prev {
		return false, nil
	}
	if err := set(next); err != nil {
		*p = prev
		t.sent[key] = prev
		return true, err
	}
	// set 可能在同步路径内已回滚（例如窗口未就绪时 runAsync 同步执行），
	// 仅在指针仍停留在本次提交值时记录已提交状态。
	if *p == next {
		t.sent[key] = next
	}
	return true, nil
}

// rollback 把指定开关及其已提交值回滚到给定状态（异步提交失败时调用）。
func (t *toggleSet) rollback(key string, value bool) {
	if t.on == nil {
		t.on = make(map[string]*bool)
	}
	if t.sent == nil {
		t.sent = make(map[string]bool)
	}
	t.sent[key] = value
	if p, ok := t.on[key]; ok && p != nil {
		*p = value
		return
	}
	v := value
	t.on[key] = &v
}

// replace 用新快照整体替换开关图（on 重建、sent 同步）。
func (t *toggleSet) replace(on map[string]*bool) {
	t.on = on
	t.sent = ptrBoolMap(on)
}

// selectSet 是一组「键 → 下拉选项值」的即时绑定状态（NativeSelect 绑定稳定指针，
// 跨帧复用），与 toggleSet 同构：on 为渲染用的指针，sent 为已提交值，两者差异即一次用户操作。
type selectSet struct {
	on   map[string]*string
	sent map[string]string
}

// ptr 返回 key 对应的稳定指针（缺失时按默认值创建）。
func (s *selectSet) ptr(key, def string) *string {
	if s.on == nil {
		s.on, s.sent = make(map[string]*string), make(map[string]string)
	}
	if p, ok := s.on[key]; ok && p != nil {
		return p
	}
	v := def
	s.on[key] = &v
	s.sent[key] = def
	return &v
}

// commit 检测选项相对已提交值的变化并提交，changed 报告本次是否有变化；
// 提交失败时把指针拨回已提交值，界面不停留在未生效的选项上。
func (s *selectSet) commit(key string, set func(string) error) (changed bool, err error) {
	p, ok := s.on[key]
	if !ok || p == nil || *p == s.sent[key] {
		return false, nil
	}
	if err := set(*p); err != nil {
		*p = s.sent[key]
		return true, err
	}
	s.sent[key] = *p
	return true, nil
}

// replace 用新快照整体替换选项图（on 重建、sent 同步）。
func (s *selectSet) replace(on map[string]string) {
	s.on = make(map[string]*string, len(on))
	s.sent = make(map[string]string, len(on))
	for k, v := range on {
		v := v
		s.on[k] = &v
		s.sent[k] = v
	}
}

// sessionDraft 是单个会话尚未发送的输入区草稿：切会话时保留并恢复。
type sessionDraft struct {
	text  string
	files []string
}

// sessionState：会话状态 —— 会话列表、当前会话与历史抽屉（全部主线程
// 读写；sessionID 以后端 SessionID() 为权威来源，经快照通道对齐）。
type sessionState struct {
	sessions        []backend.SessionMeta      // 会话列表（每 2 秒刷新，更新时间倒序）
	drafts          map[string]sessionDraft    // 按会话保存未发送草稿与附件
	searchHits      []backend.SessionSearchHit // 全文搜索结果
	searchQuery     string                     // 最近一次搜索请求的查询词
	searchDone      bool                       // searchQuery 的结果是否已到达（区分「搜索中」与「无匹配」）
	searchSeq       uint64                     // 搜索请求序号
	sessionID       string                     // 当前会话 ID（以后端 SessionID() 为权威来源同步）
	historyExpanded bool                       // 历史抽屉打开意图
	historyOpen     bool                       // DialogBase 的 open 指针（Esc / 遮罩点击自动置 false）
	search          string                     // 历史抽屉搜索词（全文搜索标题与消息，忽略大小写）
	renameOpen      bool                       // 重命名浮层开关
	renameID        string                     // 待重命名会话 ID
	renameTitle     string                     // 重命名草稿
}

// noticeState：全局提示条状态（showNotice 置位、noticeBar 渲染，
// 全部主线程读写；清空只在主线程发生）。
type noticeState struct {
	notice   string
	noticeAt time.Time // 提示产生时间（超过 noticeTTL 自动消失）
	noticeOK bool      // true = 正向提示，false = 警示提示
}

// modelState：模型选择状态（全部主线程读写；models/activeModel 每轮
// 快照从 Config() 同步，选择器切换经 syncConfigNow 即时回读）。
type modelState struct {
	models      []backend.ModelEntry // 全部可切换模型（每 2 秒从 Config() 同步）
	activeModel string               // 当前选中模型名（输入框左下角选择器显示）
	modelPicker chat.PickerState     // 模型选择器 popover 状态（跨帧保留）
}

// snapshotsState：后台数据快照的落地字段（applyStateSnapshots 在主线程
// 写入，各面板渲染只读）。列表滚动与搜索过滤在 lists，开关图在 toggles。
type snapshotsState struct {
	modelHealth   []backend.ModelHealthInfo // 模型健康状态
	usage         backend.UsageSnapshot     // token 用量统计快照
	usageSet      bool
	changes       []backend.FileChange       // 工作区文件变更记录
	userCommands  []backend.UserCommandInfo  // 用户自定义斜杠命令
	todos         []backend.Todo             // agent 计划快照（每 2 秒刷新）
	tools         []backend.ToolInfo         // 内置工具快照
	mcps          []backend.MCPServerStatus  // MCP 服务器状态快照
	skills        []backend.SkillEntry       // 技能快照
	memories      []backend.MemorySummary    // 记忆摘要快照（正文经 GetMemory 按需读取）
	memoryEnabled bool                       // 记忆功能总开关状态（记忆页拟停用提示）
	plugins       []backend.PluginInfo       // 已安装插件快照（插件页）
	marketplaces  []backend.MarketplaceInfo  // 插件市场快照（插件页）
	slashCommands []backend.SlashCommandInfo // 插件斜杠命令（对话页提示与插件页展示）
	subagents     []backend.SubagentDef      // 用户自定义具名子代理定义（子代理页）
}

// confirmState：危险操作二次确认对话框状态（全局浮层；askConfirm 置位、
// resolveConfirm 结算，均主线程；字段命名对齐 permDialogState）。
type confirmState struct {
	pending *confirmRequest // 待确认的请求（nil = 无）
	open    bool            // 对话框 open 状态（DialogBase 用）
}

// listStates：各面板列表的呈现状态（全部主线程读写）——ListState 承载
// 滚动与虚拟化，搜索词驱动技能/记忆列表的过滤渲染。
type listStates struct {
	planList       components.ListState // 对话页待办条列表状态
	cronList       components.ListState // 定时任务列表状态
	cronSearch     string               // 定时任务页搜索词（按内容/调度/状态过滤）
	toolList       components.ListState // 工具列表状态
	mcpList        components.ListState // MCP 服务器列表状态（可滚动 + 虚拟化）
	subagentList   components.ListState // 子代理列表状态
	subagentSearch string               // 子代理页搜索词
	skillList      components.ListState // 技能列表状态
	memList        components.ListState // 记忆列表状态
	pluginList     components.ListState // 插件列表状态
	skillSearch    string               // 技能页搜索词（按名称/描述过滤）
	memSearch      string               // 记忆页搜索词（全文搜索标题与正文）
	toolSearch     string               // 工具页内置工具搜索词（按名称/描述过滤）
	mcpSearch      string               // 工具页 MCP 服务器搜索词（按名称/地址/工具过滤）
	pluginSearch   string               // 插件页搜索词（按名称/描述/组件过滤）
}

// chatApp 持有 UI 的全部状态，只在主线程（视图构建 / win.Update 回调）读写。
// 面板与浮层状态按子结构分组，顶层只留对话核心与轮询运行必需字段。
// 回合事件从回合 goroutine 经 win.Update 回到主线程；全部 map 在 newChatApp 初始化。
type chatApp struct {
	backend Backend
	win     *mygo.Window
	sh      *shell.Shell
	log     *slog.Logger // 未注入时回退进程默认日志器

	lang           string          // 界面语言：zh/en（i18n 文案翻译）
	pendingFiles   []string        // 待随下一条消息提交的本地附件路径
	editingTurn    int             // 正在编辑重发的历史回合下标（-1 = 未编辑）
	changeExpanded map[string]bool // 文件变更 diff 展开态
	commandEdit    skillEditState  // 用户斜杠命令编辑器状态

	nav        string       // 当前选中的面板："chat" | "cron" | "tools" | "skills" | "plugins" | "memory" | "settings"
	navForPoll atomic.Value // 后台轮询用的 nav 镜像（存 string），避免与主线程读写 nav 产生竞争
	// 快照序号：切页补拉、配置同步、定时轮询与 cron 事件即时刷新是并发
	// goroutine，各自经 win.Update 回主线程；旧快照可能后到并覆盖新值。
	// 只应用序号更大的快照。
	snapshotSeq      atomic.Uint64 // 快照发起计数（事件/快照定序用）
	snapshotFetching atomic.Bool   // 单飞：上一轮后台拉取未结束时跳过本轮
	snapshotRerun    atomic.Bool   // 拉取进行中收到新请求：完成后立即补拉一轮
	appliedSeq       uint64        // 已应用的最大序号（仅主线程读写）

	md           markdown.Options       // markdown 渲染选项（跨帧保留解析缓存）
	conv         chat.ConversationState // 对话滚动状态（回到底部/跟随）
	ctxUsage     backend.ContextUsage   // 上下文占用快照（每 2 秒刷新，压缩事件即时提示）
	todoExpanded bool                   // 对话页内嵌待办条是否展开（默认收起）
	importing    bool                   // 技能压缩包导入进行中（文件框+解包后台执行）
	pluginBusy   bool                   // 插件安装/移除进行中（防重复提交）

	entries     []convEntry // 对话流：回合与系统提示
	draft       string      // 输入框内容
	currentTurn *turnRecord // 当前活跃回合引用：回合结束才清空，失败/取消后收尾事件仍能归属
	nextTurn    int         // 回合 ID 分配器
	nextTool    int         // 工具调用 ID 分配器

	compactingNow bool // 压缩事件即时标志（不等 2 秒轮询也能显示「正在压缩」）

	session      sessionState       // 会话列表、当前会话与历史抽屉
	workspace    workspaceState     // 当前工作目录、最近目录与切换弹窗状态
	notice       noticeState        // 全局提示条
	model        modelState         // 模型选择器
	snapshots    snapshotsState     // 后台数据快照（applyStateSnapshots 落地）
	confirm      confirmState       // 危险操作二次确认
	lists        listStates         // 各面板列表滚动与搜索过滤
	perm         permDialogState    // 权限确认对话框状态
	askUser      askUserDialogState // 提问对话框状态
	cron         cronPanelState
	toolPanel    toolsPanelState
	settings     settingsState
	skillEdit    skillEditState
	memEdit      memEditState
	memSearch    memSearchState
	subagentEdit subagentEditState
	pluginConfig pluginConfigState
	marketAdd    marketAddState
	subagentBusy bool
	// 本地 mutation 代际（主线程读写）：发起于变更前的在途快照不得覆盖本地状态。
	pluginsEpoch   uint64
	subagentsEpoch uint64
	sessionEpoch   uint64
	toggles        toggleState
	desktop        desktopState    // 托盘、全局快捷键、快速提问窗口与通知
	quick          quickInputState // 快速提问草稿与焦点状态
}

// logger 返回注入的日志器（未注入时回退进程默认日志器）。
func (a *chatApp) logger() *slog.Logger { return logkit.Or(a.log) }

// 全局提示的显示时长：成功短一些，失败更长（错误需要读完）。
const (
	noticeSuccessTTL = 5 * time.Second
	noticeErrorTTL   = 9 * time.Second
)

// showNotice 设置一条全局提示（主线程调用；视图层按 TTL 自动收起）。
func (a *chatApp) showNotice(text string, ok bool) {
	a.notice.notice, a.notice.noticeAt, a.notice.noticeOK = text, time.Now(), ok
}

// noticeTTL 返回当前提示的显示时长。
func (a *chatApp) noticeTTL() time.Duration {
	if a.notice.noticeOK {
		return noticeSuccessTTL
	}
	return noticeErrorTTL
}

// clipText 按 rune 截断长文本，用于活动记录与列表预览。
func clipText(s string, max int) string {
	trimmed := textutil.TruncateStr(s, max)
	if trimmed == s {
		return s
	}
	return trimmed + "…"
}

// runAsync 把可能阻塞的 UI 操作放后台执行，完成后经 win.Update 回到主线程；
// 窗口未就绪（测试路径）时同步执行 work 与 done。
func runAsync(a *chatApp, task string, work, done func()) {
	win := a.win
	if win == nil {
		work()
		done()
		return
	}
	safego.Go(task, func() {
		work()
		win.Update(done)
	})
}

// fmtTime 统一绝对时间格式：当年省略年份，跨年带年份。
func fmtTime(t time.Time) string {
	if t.Year() == time.Now().Year() {
		return t.Format("01-02 15:04")
	}
	return t.Format("2006-01-02 15:04")
}

// fmtRelative 相对时间：7 天内用「x 前」（会话列表等场景更直观），
// 更早回退到绝对时间。
func fmtRelative(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "刚刚"
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d 小时前", int(d.Hours()))
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%d 天前", int(d.Hours()/24))
	default:
		return fmtTime(t)
	}
}

// newChatApp 构造带完整初始状态的 chatApp：全部 map 在此统一初始化，
// 渲染与事件路径无需 nil 检查；生产 Run 与测试共用该构造路径。
func newChatApp(bk Backend, loggers ...*slog.Logger) *chatApp {
	app := &chatApp{
		backend:        bk,
		nav:            "chat",
		pluginsEpoch:   1,
		subagentsEpoch: 1,
		sessionEpoch:   1,
		editingTurn:    -1,
		changeExpanded: map[string]bool{},
		// 代码块按行换行展示，无需横向滚动即可读全一行。
		md: markdown.Options{WrapCode: true},
		cron: cronPanelState{
			running:   map[string]bool{},
			pending:   map[string]bool{},
			runs:      map[string][]backend.CronRunRecord{},
			expanded:  map[string]bool{},
			editDraft: map[string]*cronEditDraft{},
			editErr:   map[string]string{},
			draftOpts: defaultCronKindDraft(),
		},
		session: sessionState{drafts: map[string]sessionDraft{}},
		toolPanel: toolsPanelState{
			tab:           "builtin",
			connecting:    map[string]bool{},
			togglePending: map[string]bool{},
			mcpMinSeq:     map[string]uint64{},
			draft:         mcpServerDraft{transport: "stdio"},
		},
		settings: settingsState{
			modelTest:     map[uint64]string{},
			modelFetch:    map[uint64][]string{},
			modelAdvanced: map[uint64]bool{},
			modelAsyncSeq: map[uint64]uint64{},
		},
		toggles: toggleState{
			toolOn:    newToggleSet(map[string]*bool{}),
			skillOn:   newToggleSet(map[string]*bool{}),
			mcpOn:     newToggleSet(map[string]*bool{}),
			mcpToolOn: newToggleSet(map[string]*bool{}),
			pluginOn:  newToggleSet(map[string]*bool{}),
		},
		// 默认按开启展示，首次快照回来前不闪「记忆已关闭」提示。
		snapshots: snapshotsState{memoryEnabled: true},
	}
	for _, l := range loggers {
		if l != nil {
			app.log = l
			break
		}
	}
	return app
}

// Run 启动原生 UI 主循环，阻塞直到窗口关闭。
// 窗口骨架由 onevra 的 sidebar.Shell 提供（Mica 材质、可折叠侧栏、主题）。
func Run(bk Backend) error {
	app := newChatApp(bk)
	cfg := bk.Config()
	applyThemeSource(cfg.Theme)
	app.lang = cfg.Language
	app.model.models, app.model.activeModel = cfg.Models, cfg.ActiveModel
	if cfg.SessionModel != "" {
		app.model.activeModel = cfg.SessionModel
	}
	app.workspace.current = cfg.WorkDir
	if app.workspace.recent = bk.RecentWorkspaces(); app.workspace.recent == nil {
		app.workspace.recent = []string{}
	}
	app.restoreHistory()
	app.navForPoll.Store("chat")
	if len(cfg.Models) == 0 {
		// 未配置模型：启动直接打开设置弹窗补齐连接信息（OpenAI API 兼容格式）。
		app.openSettings()
	}

	// 二实例启动转交到此进程：唤起主窗口（即使已隐藏到托盘）。
	mygo.App.OnSecondInstance(func([]string, string) { app.handleSecondInstance() })

	mygo.App.WhenReady(func() {
		app.sh = shell.NewShell(shell.ShellOptions{
			Title:    "Desktop Agent",
			Width:    1080,
			Height:   740,
			StateKey: "desktop-agent-main",
			Left:     app.leftNav,
			Content:  app.view,
			Theme:    contentTheme,
		})
		app.win = app.sh.Window()
		// 订阅回合事件：回合 goroutine → win.Update → 主线程状态。
		bk.SetOnEvent(func(ev backend.AgentEvent) {
			app.win.Update(func() { app.handleEvent(ev) })
		})
		// 权限确认走 UI 弹窗：回合 goroutine 阻塞等待用户决策（见 askPermission）。
		bk.SetPermissionAsker(app.askPermission)
		bk.SetUserAsker(app.askUserQuestion)
		app.setupDesktopIntegration()
		safego.Go("ui.poller", func() { app.statePoller() })
		app.pollSnapshotsAsync() // 启动即拉一次首屏快照，不等第一个 2 秒 tick
	})
	return mygo.App.Run()
}

// setNav 切换面板：同步更新后台轮询镜像，并立即补拉一次该页快照，
// 避免切页后最多等 2 秒才看到内容。只在 UI 主线程调用。
func (a *chatApp) setNav(id string) {
	a.nav = id
	a.navForPoll.Store(id)
	if id == "memory" {
		// 输入框文本可能已在别处被清空/改写：进入记忆页时按当前关键词补跑一次搜索。
		q := strings.TrimSpace(a.lists.memSearch)
		if q != "" && (a.memSearch.query != q || !a.memSearch.done) {
			a.ensureMemorySearch(q)
		}
	}
	a.pollSnapshotsAsync()
}

// syncConfigNow 配置变更后立即同步模型列表与选中项，并用一次带新序号的
// 补拉压过在途的旧轮询快照（否则刚切换的那一下可能被旧值闪回）。
// 仅在 UI 主线程调用；窗口未就绪时跳过补拉，同步部分仍然生效。
func (a *chatApp) syncConfigNow() {
	cfg := a.backend.Config()
	a.lang = cfg.Language
	a.model.models, a.model.activeModel = cfg.Models, cfg.ActiveModel
	if cfg.SessionModel != "" {
		a.model.activeModel = cfg.SessionModel
	}
	a.settings.cfg = nil // 设置页快照缓存失效（「当前模型」行要反映新值）
	a.pollSnapshotsAsync()
}

// currentNav 返回后台轮询可读的当前面板（无数据竞争）。
func (a *chatApp) currentNav() string {
	if v, ok := a.navForPoll.Load().(string); ok {
		return v
	}
	return "chat"
}
