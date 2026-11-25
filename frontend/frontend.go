// Package frontend 提供 desktop-agent 的原生 UI（native UI）前端。
//
// 基于 github.com/egoist/mygo 的 ui 包与 github.com/oneo-me/onevra 组件库：
// 窗口骨架用 onevra 的 shells/sidebar（Mica 材质 + 可折叠侧栏 + 主题装），
// 对话面板用 components/chat（回合折叠、工具活动卡、Composer 输入区）；
// 列表与徽标通用控件来自 components 包；界面不使用 WebView。
//
// 架构（端口-适配器）：
//   - Backend 接口是前端对后端的全部依赖（端口）；
//   - backend.System + TurnEngine 是该接口的唯一适配器；
//   - 请求-响应用 Backend 方法；过程性数据统一走 SetOnEvent 的
//     agent.AgentEvent 单一事件通道（turn/tool/text/cron/compact/memory/sub
//     全阶段可见）；
//   - 事件一经 win.Update 回到 UI 主线程；状态只在主线程读写，无并发改状态。
//
// 包内文件：
//   - frontend.go   本文件：文档、Backend 接口、chatApp 状态结构体、
//     util、newChatApp、Run、setNav/syncConfigNow/currentNav；
//   - events.go     事件处理（回合/子代理/cron/系统提示）；
//   - snapshots.go  状态快照轮询（唯一的后台拉取通道）；
//   - dialog.go     权限确认与危险操作确认对话框；
//   - view_shell.go Shell 骨架：view / noticeBar / leftNav / navSection；
//   - view_chat.go  对话页（对话流/输入区/历史抽屉）；
//   - view_cron.go  定时任务面板；
//   - view_tools.go 工具与 MCP 面板；
//   - view_skills.go 技能面板；
//   - view_memory.go 记忆面板；
//   - view_settings.go 设置页（模型/SMTP/工具开关）。
package frontend

import (
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/components/chat"
	shell "github.com/oneo-me/onevra/source/shells/sidebar"
	"github.com/oneo-me/onevra/source/theme"

	"desktop-agent/backend"
	"desktop-agent/backend/agent"
	"desktop-agent/backend/config"
	"desktop-agent/backend/cron"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/mcp"
	"desktop-agent/backend/memory"
	"desktop-agent/backend/session"
	"desktop-agent/backend/skill"
	"desktop-agent/backend/tools"
)

// Backend 是前端依赖后端的全部入口（端口）。
// backend.System 实现该接口；测试时可替换为任意实现。
// 交互协议：请求-响应用下方方法；过程性数据统一走 SetOnEvent 的
// agent.AgentEvent 单一事件通道（全阶段、全步骤、全细节）。
type Backend interface {
	Submit(input string) bool                                                      // 提交用户输入开始回合；忙时返回 false
	Cancel()                                                                       // 请求中断当前进行中的回合（幂等）
	LastAssistantText() string                                                     // 最近一条助手文本回复
	ContextUsage() agent.ContextUsage                                              // 上下文占用快照（token 估算 + 压缩状态）
	HistoryTurns() []session.TurnSummary                                           // 跨重启持久化的回合摘要（恢复对话展示）
	ListSessions() []session.SessionMeta                                           // 会话列表（按更新时间倒序）
	SessionID() string                                                             // 后端当前会话 ID（会话同步的权威来源）
	NewSession() string                                                            // 新建会话并切换（返回新会话 ID）
	SwitchSession(id string) bool                                                  // 切换会话（重置并加载目标会话历史）
	DeleteSession(id string) bool                                                  // 删除会话
	ListTodos() []tools.Todo                                                       // agent 计划快照（todo_write 写入，按会话隔离）
	ListCronJobs() []cron.CronJob                                                  // cron 任务快照
	CreateCronJob(expr, prompt string, opts cron.JobOptions) (cron.CronJob, error) // 创建定时任务（含可选行为）
	UpdateCronJob(id, expr, prompt string, opts cron.JobOptions) error             // 修改定时任务（保 ID；表达式/内容/可选行为）
	DeleteCronJob(id string) bool                                                  // 删除定时任务（不存在返回 false）
	CronRuns(jobID string) []cron.CronRunRecord                                    // 定时任务运行历史（新的在前；独立会话执行的落盘记录）
	CronRunning() map[string]bool                                                  // 正在执行的定时任务 ID 集合（运行态权威来源）
	RunCronNow(jobID string) bool                                                  // 手动触发一次定时任务（与到点触发同路径）
	PauseCronJob(id string, paused bool) bool                                      // 停用/启用定时任务（落盘持久化）
	CancelCronRun(jobID string) bool                                               // 取消任务正在执行中的运行
	ListTools() []tools.ToolInfo                                                   // 内置工具快照
	ListMCPServers() []mcp.MCPServerStatus                                         // MCP 服务器状态快照
	ListSkills() []skill.SkillEntry                                                // 技能快照
	ListMemories() []memory.MemoryFile                                             // 记忆快照
	GetMemory(filename string) (memory.MemoryFile, bool)                           // 读取单个记忆文件（编辑用）
	WriteMemory(filename, name, description, body string) (string, error)          // 新建/覆盖记忆文件（返回文件名）
	DeleteMemory(filename string) error                                            // 删除记忆文件
	SetOnEvent(fn func(agent.AgentEvent))                                          // 注册事件回调（唯一事件通道）
	SetPermissionAsker(fn hooks.PermissionAsker)                                   // 注册权限确认通道（UI 弹窗决策；未注册时后端安全拒绝）
	Config() backend.ConfigInfo                                                    // 配置快照
	ExportLogs() string                                                            // 导出日志文件夹为 zip（仅 slog 落盘日志，返回文件路径）

	// 运行时配置修改（全部持久化到 config.json，进行中的回合不受影响）
	SetActiveModel(name string) error                                                                       // 切换当前模型（模型选择器）；返回写盘错误
	SaveModels(models []backend.ModelEntry, active string) error                                            // 整体替换模型列表（BaseURL/APIKey 必填）；返回校验或写盘错误
	SetSMTP(cfg config.SMTPConfig) error                                                                    // 更新 SMTP 邮件通知配置；返回写盘错误
	TestSMTP(cfg config.SMTPConfig, to string) error                                                        // 用给定配置发一封测试邮件（不落盘）
	SetToolEnabled(name string, enabled bool) error                                                         // 内置工具开关；返回写盘错误
	SetSkillEnabled(name string, enabled bool) error                                                        // 技能开关；返回写盘错误
	SetSensitiveWordEnabled(enabled bool) error                                                             // 敏感词检测开关（用户输入命中即拦截）；返回写盘错误
	GetSkill(name string) (skill.Skill, bool)                                                               // 读取单个技能完整内容（编辑用）
	WriteSkill(srcName, content string) error                                                               // 写入完整 SKILL.md（校验错误返回给 UI；srcName 非空表示编辑/改名）
	ImportSkillZip(zipPath string) (string, error)                                                          // 从 zip 导入技能（返回技能名）
	DeleteSkill(name string) error                                                                          // 删除技能
	SetMCPServerEnabled(name string, enabled bool) error                                                    // MCP 服务器开关（禁用时断开连接）；返回写盘错误
	ConnectMCPServer(name string) string                                                                    // 连接一个 MCP 服务器（同步；返回连接结果/失败原因）
	DisconnectMCPServer(name string)                                                                        // 断开一个 MCP 服务器连接（幂等）
	SetMCPToolEnabled(server, tool string, enabled bool) error                                              // 服务器内单个 MCP 工具开关；返回写盘错误
	AddMCPServer(name, transport, url, command string, args, env []string, headers map[string]string) error // 新增/更新 MCP 服务器；返回校验或写盘错误
	RemoveMCPServer(name string) error                                                                      // 删除 MCP 服务器；返回错误
}

// convEntry 是对话流中的一项：一个回合或一条系统提示。
type convEntry struct {
	turn   *turnRecord // 非 nil 时为回合
	system string      // 非 turn 时的系统提示文案
}

// subStep 是子代理在 task 卡下的一条进度行（轮次/工具调用）。
// 步骤随事件即时追加，运行中不展开也能从头部看到进度。
type subStep struct {
	id     string
	action string // 轮次/工具名
	detail string // 头部单行预览
	output string // 展开内容
	status chat.Status
	state  chat.ActivityState
}

// toolCall 记录回合内的一次工具调用（活动卡）。
type toolCall struct {
	id     string // 稳定 ID（活动卡 Key 与状态归属）
	action string // 工具名
	detail string // 调用目标/说明
	output string // 完成后的输出（可展开）
	status chat.Status
	state  chat.ActivityState // 展开与滚动状态，按工具调用保留
	runID  string             // 子代理运行 ID（仅 task 卡；sub_* 事件据此归属）
	subs   []subStep          // 子代理进度步骤（在 task 卡下依次渲染）
}

// turnRecord 是一个用户请求对应的完整回合：提示词、工具步骤、最终回复。
type turnRecord struct {
	id       string
	prompt   string
	status   chat.Status
	tools    []toolCall
	group    chat.GroupState // 工具步骤组的展开状态
	subGroup chat.GroupState // 子代理进度步骤组的展开状态（独立于工具组，完成后仍可点开）
	errText  string
	final    string         // 已定稿回复（markdown；多轮工具调用可累积多段）
	stream   string         // 当前 LLM 输出的未定稿增量（重试/换轮即丢弃）
	streamID string         // stream 归属的 LLM 输出尝试 ID
	stopNote string         // 用户中断提示（中性文案，区别于错误）
	state    chat.TurnState // 回合折叠状态，每回合独立保留
}

// cronPanelState：定时任务面板状态（任务快照、运行态、历史与新建/编辑草稿）。
type cronPanelState struct {
	jobs        []cron.CronJob
	runs        map[string][]cron.CronRunRecord // 运行历史缓存（jobID → 最新在前）
	running     map[string]bool                 // 运行中任务（后端快照 ∪ 事件/点击乐观态）
	pending     map[string]bool                 // 已收到 fire 但尚未收到 end 的任务（乐观态来源）
	runningSeq  uint64                          // 最近一次运行态事件的快照序号；更早快照不覆盖运行态
	expanded    map[string]bool                 // 运行历史展开态（jobID → 展开）
	editing     map[string]bool                 // 编辑展开态（jobID → 展开）
	editDraft   map[string]*cronEditDraft       // 编辑草稿（jobID → 表达式/内容/选项）
	editErr     map[string]string               // 编辑就地错误（jobID → 原因；校验失败不落盘）
	createOpen  bool                            // 新建面板是否展开（默认折叠）
	draftExpr   string                          // 新建：cron 表达式
	draftPrompt string                          // 新建：触发内容
	draftOpts   cronOptionsDraft                // 新建：可选行为草稿
	err         string                          // 创建失败原因（成功后清空）
}

// cronEditDraft 是编辑已有任务的完整草稿：表达式、内容与可选行为。
type cronEditDraft struct {
	expr   string // cron 表达式（一次性任务允许时刻输入，保存时规范化）
	prompt string // 触发内容
	opts   cronOptionsDraft
}

// toolsPanelState：工具面板状态（子标签、MCP 连接态与新增服务器草稿）。
type toolsPanelState struct {
	tab        string          // 子标签："builtin"（内置工具）| "mcp"（MCP 服务器）
	connecting map[string]bool // 正在连接中的 MCP 服务器（key: 服务器名）

	// 新增 MCP 服务器表单草稿
	draftName      string
	draftCmd       string
	draftArgs      string // 空格分隔的参数（stdio）
	draftURL       string // 远程服务器 URL（sse/http）
	draftHeaders   string // 附加 HTTP 头（sse/http）：每行一条 "Key: Value"
	draftTransport string // 传输类型：stdio（默认）/ sse / http
	draftErr       string // 新增表单校验失败原因（成功后清空）
}

// settingsState：设置页草稿与回执状态（模型/连接与 SMTP 各一档）。
type settingsState struct {
	loaded        bool     // 草稿已从后端配置初始化（保存/重置后置 false 重建）
	draft         cfgDraft // 模型列表编辑草稿（BaseURL/APIKey 每模型独立必填）
	status        string   // 保存/重置结果提示
	statusOK      bool     // true = 成功（强调色），false = 失败（危险色）
	diagPath      string   // 最近一次日志导出的文件路径（设置页展示）
	exporting     bool     // 日志导出进行中（按钮禁用与「导出中…」态）
	smtpDraft     config.SMTPConfig
	smtpPortDraft string // 端口输入框绑定值（保存时校验并转 int）
	smtpTestTo    string // 「发送测试邮件」的收件人
	smtpTesting   bool   // 测试发信进行中（按钮禁用）
	smtpStatus    string
	smtpStatusOK  bool
	swDraft       bool   // 敏感词检测开关草稿（用户输入命中即拦截）
	swStatus      string // 敏感词开关保存回执
	swStatusOK    bool
	cfg           *backend.ConfigInfo // 设置页配置快照缓存（避免每帧重建；保存/切模型后失效）
}

// skillEditState：技能新建/编辑对话框状态。
// 用户直接编辑完整 SKILL.md（frontmatter + 正文），不分字段填写；
// 校验由后端做（严格 agentskills.io 规范），错误文案就地展示。
type skillEditState struct {
	open  bool
	isNew bool   // true = 新建，false = 编辑既有
	name  string // 编辑既有时的原技能名（改名时后端删旧目录）
	body  string // 完整 SKILL.md 内容（含 frontmatter）
	err   string // 后端校验/保存失败原因
}

// memEditState：记忆新建/编辑对话框状态。
type memEditState struct {
	open  bool
	isNew bool
	file  string // 编辑既有时的原文件名
	name  string
	desc  string
	body  string
	err   string
}

// permDialogState：权限确认对话框状态（回合 goroutine 与主线程的交接点）。
type permDialogState struct {
	pending *hooks.PermissionRequest      // 待确认的权限请求（nil = 无；回合 goroutine 经 askPermission 置位）
	open    bool                          // 对话框 open 状态（DialogBase 用）
	result  chan hooks.PermissionDecision // 决策通道（asker 阻塞等待；按钮/Esc 结算）
}

// toggleState：工具/技能/MCP 开关图（applyStateSnapshots 统一重建；
// 帧内变化经 commitToggle 即时提交后端）。
type toggleState struct {
	toolOn        map[string]*bool // 内置工具开关
	toolOnSent    map[string]bool  // 已提交值（帧间变化检测）
	skillOn       map[string]*bool // 技能开关
	skillOnSent   map[string]bool
	mcpOn         map[string]*bool // MCP 服务器开关
	mcpOnSent     map[string]bool
	mcpToolOn     map[string]*bool // MCP 服务器内逐工具开关（key: 服务器|工具名）
	mcpToolOnSent map[string]bool
}

// sessionState：会话状态 —— 会话列表、当前会话与历史抽屉（全部主线程
// 读写；sessionID 以后端 SessionID() 为权威来源，经快照通道对齐）。
type sessionState struct {
	sessions        []session.SessionMeta // 会话列表（每 2 秒刷新，更新时间倒序）
	sessionID       string                // 当前会话 ID（以后端 SessionID() 为权威来源同步）
	historyExpanded bool                  // 历史抽屉打开意图
	historyOpen     bool                  // DialogBase 的 open 指针（Esc / 遮罩点击自动置 false）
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
	todos    []tools.Todo          // agent 计划快照（每 2 秒刷新）
	tools    []tools.ToolInfo      // 内置工具快照
	mcps     []mcp.MCPServerStatus // MCP 服务器状态快照
	skills   []skill.SkillEntry    // 技能快照
	memories []memory.MemoryFile   // 记忆快照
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
	planList    components.ListState // 对话页待办条列表状态
	cronList    components.ListState // 定时任务列表状态
	toolList    components.ListState // 工具列表状态
	mcpList     components.ListState // MCP 服务器列表状态（可滚动 + 虚拟化）
	skillList   components.ListState // 技能列表状态
	memList     components.ListState // 记忆列表状态
	skillSearch string               // 技能页搜索词（按名称/描述过滤）
	memSearch   string               // 记忆页搜索词（按名称/描述过滤）
}

// chatApp 持有 UI 的全部状态。
// 状态只在主线程（视图构建 / win.Update 回调）中读写；
// agent 回合事件从回合 goroutine 经 win.Update 回到主线程。
// 面板与浮层状态按子结构分组（cron/toolPanel/settings/skillEdit/memEdit/
// perm/confirm/session/notice/model/snapshots/lists/toggles），
// 顶层只留对话核心（对话流/回合/输入区/渲染状态）与轮询运行必需字段；
// 全部 map 在 newChatApp 统一初始化。
type chatApp struct {
	backend Backend
	win     *mygo.Window
	sh      *shell.Shell

	nav        string       // 当前选中的面板："chat" | "cron" | "tools" | "skills" | "memory" | "settings"
	navForPoll atomic.Value // 后台轮询用的 nav 镜像（存 string），避免与主线程读写 nav 产生竞争
	// 快照序号：切页补拉、配置同步、定时轮询与 cron 事件即时刷新是并发
	// goroutine，各自经 win.Update 回主线程；旧快照可能后到并覆盖新值。
	// 只应用序号更大的快照。
	snapshotSeq atomic.Uint64
	appliedSeq  uint64 // 已应用的最大序号（仅主线程读写）

	md           markdown.Options       // markdown 渲染选项（跨帧保留解析缓存）
	conv         chat.ConversationState // 对话滚动状态（回到底部/跟随）
	ctxUsage     agent.ContextUsage     // 上下文占用快照（每 2 秒刷新，压缩事件即时提示）
	todoExpanded bool                   // 对话页内嵌待办条是否展开（默认收起）
	importing    bool                   // 技能压缩包导入进行中（文件框+解包后台执行）

	entries     []convEntry // 对话流：回合与系统提示
	draft       string      // 输入框内容
	currentTurn *turnRecord // 当前活跃回合引用：回合结束才清空，失败/取消后收尾事件仍能归属
	nextTurn    int         // 回合 ID 分配器
	nextTool    int         // 工具调用 ID 分配器

	compactingNow bool // 压缩事件即时标志（不等 2 秒轮询也能显示「正在压缩」）

	session   sessionState    // 会话列表、当前会话与历史抽屉
	notice    noticeState     // 全局提示条
	model     modelState      // 模型选择器
	snapshots snapshotsState  // 后台数据快照（applyStateSnapshots 落地）
	confirm   confirmState    // 危险操作二次确认
	lists     listStates      // 各面板列表滚动与搜索过滤
	perm      permDialogState // 权限确认对话框状态
	cron      cronPanelState
	toolPanel toolsPanelState
	settings  settingsState
	skillEdit skillEditState
	memEdit   memEditState
	toggles   toggleState
}

// cfgDraft 是设置页「模型列表」的编辑草稿。
// 所有字段都是「所见即所得」：草稿初始化时带入当前值（含密钥，界面用掩码输入），
// 提交时空值就是最终值，不再有「留空＝保持不变」的隐式语义。
type cfgDraft struct {
	models []modelDraftRow
}

// modelDraftRow 是一行模型编辑草稿。current 标记哪一行是当前选中模型，
// 跟着行走：即使把当前模型改名，保存时也能用新名字作为 active。
type modelDraftRow struct {
	name    string
	baseURL string
	apiKey  string
	current bool
}

// initCfgDraft 从后端配置快照重建设置页草稿。
func (a *chatApp) initCfgDraft(cfg backend.ConfigInfo) {
	rows := make([]modelDraftRow, 0, len(cfg.Models))
	for _, m := range cfg.Models {
		rows = append(rows, modelDraftRow{
			name: m.Name, baseURL: m.BaseURL, apiKey: m.APIKey,
			current: m.Name == cfg.ActiveModel,
		})
	}
	if len(rows) == 0 { // 防御：配置被手工改坏时至少给一行可编辑
		rows = append(rows, modelDraftRow{name: cfg.ActiveModel, current: true})
	}
	if !hasCurrentRow(rows) {
		rows[0].current = true
	}
	a.settings.draft = cfgDraft{models: rows}
	a.settings.smtpDraft = cfg.SMTP
	a.settings.smtpPortDraft = fmt.Sprint(cfg.SMTP.Port)
	a.settings.swDraft = cfg.SensitiveWordEnabled
	a.settings.loaded = true
}

func hasCurrentRow(rows []modelDraftRow) bool {
	for _, r := range rows {
		if r.current {
			return true
		}
	}
	return false
}

// currentDraftName 返回草稿里被标记为当前的模型名（保存时的 active）。
func (a *chatApp) currentDraftName() string {
	for _, r := range a.settings.draft.models {
		if r.current {
			return r.name
		}
	}
	if len(a.settings.draft.models) > 0 {
		return a.settings.draft.models[0].name
	}
	return ""
}

// addModelRow 追加一行空模型草稿（名称由用户填写）。
func (a *chatApp) addModelRow() {
	a.settings.draft.models = append(a.settings.draft.models, modelDraftRow{})
}

// removeModelRow 删除一行；删掉当前行时把「当前」标记移到第一行。
func (a *chatApp) removeModelRow(i int) {
	if i < 0 || i >= len(a.settings.draft.models) {
		return
	}
	wasCurrent := a.settings.draft.models[i].current
	a.settings.draft.models = append(a.settings.draft.models[:i], a.settings.draft.models[i+1:]...)
	if wasCurrent && len(a.settings.draft.models) > 0 {
		a.settings.draft.models[0].current = true
	}
}

// setCurrentRow 把「当前」标记移到指定行。
// 名称未填的行不能作为当前模型：保存校验会拦，但标记先行会让用户
// 误以为设置成功（「● 当前模型」亮了），这里提前不给点。
func (a *chatApp) setCurrentRow(i int) {
	if i < 0 || i >= len(a.settings.draft.models) {
		return
	}
	if strings.TrimSpace(a.settings.draft.models[i].name) == "" {
		return
	}
	for j := range a.settings.draft.models {
		a.settings.draft.models[j].current = j == i
	}
}

// noticeTTL 是全局提示的显示时长：成功短一些，失败更长（错误需要读完）。
const (
	noticeTTLok  = 5 * time.Second
	noticeTTLerr = 9 * time.Second
)

// showNotice 设置一条全局提示（主线程调用；视图层按 TTL 自动收起）。
func (a *chatApp) showNotice(text string, ok bool) {
	a.notice.notice, a.notice.noticeAt, a.notice.noticeOK = text, time.Now(), ok
}

// noticeTTL 返回当前提示的剩余显示时长。
func (a *chatApp) noticeTTL() time.Duration {
	if a.notice.noticeOK {
		return noticeTTLok
	}
	return noticeTTLerr
}

// clipText 按 rune 截断长文本，用于活动记录与列表预览。
func clipText(s string, max int) string {
	if r := []rune(s); len(r) > max {
		return string(r[:max]) + "…"
	}
	return s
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

// sameDay 判断两个时刻是否同一天（自然日，非 24 小时窗口）。
func sameDay(a, b time.Time) bool {
	return a.Year() == b.Year() && a.Month() == b.Month() && a.Day() == b.Day()
}

// fmtNextRun 格式化下次触发时刻（定时任务卡片次行）：
// 今天/明天用相对说法，7 天内带星期，更远回退绝对时间。
// 零值（停用/熔断）返回空串，由调用方决定占位文案。
func fmtNextRun(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	now := time.Now()
	switch {
	case sameDay(t, now):
		return "今天 " + t.Format("15:04")
	case sameDay(t, now.AddDate(0, 0, 1)):
		return "明天 " + t.Format("15:04")
	case t.Sub(now) < 7*24*time.Hour:
		weekdays := []rune("日一二三四五六")
		return "周" + string(weekdays[int(t.Weekday())]) + " " + t.Format("15:04")
	default:
		return fmtTime(t)
	}
}

// parseOnceTime 解析一次性任务的时刻输入：
// 完整格式「2026-11-25 22:00」直接解析；短格式「11-25 22:00」补当前年份。
func parseOnceTime(s string) (time.Time, bool) {
	e := strings.TrimSpace(s)
	if t, err := time.ParseInLocation("2006-01-02 15:04", e, time.Local); err == nil {
		return t, true
	}
	if t, err := time.ParseInLocation("01-02 15:04", e, time.Local); err == nil {
		return t.AddDate(time.Now().Year(), 0, 0), true
	}
	return time.Time{}, false
}

// parseOnceExpr 把一次性任务的时刻输入规范化为 cron 表达式：
// 「2026-11-25 22:00」直接转 5 字段（秒位留空即不重复触发），
// 「11-25 22:00」补当前年份；其余原样返回（已是 cron 表达式或 @descriptor）。
// 只在一次性任务保存时调用：周期性任务误敲时刻不应被静默转换。
func parseOnceExpr(s string) string {
	if t, ok := parseOnceTime(s); ok {
		return fmt.Sprintf("%d %d %d %d *", t.Minute(), t.Hour(), t.Day(), int(t.Month()))
	}
	return strings.TrimSpace(s)
}

// newCronEditDraft 按当前任务构造编辑草稿。
func newCronEditDraft(j cron.CronJob) *cronEditDraft {
	return &cronEditDraft{
		expr:   j.Cron,
		prompt: j.Prompt,
		opts:   *newCronOptionsDraft(j),
	}
}

// updateJobLocal 乐观更新本地任务快照行（启停/编辑即时生效，
// 轮询以后端快照为准覆盖）。任务已不在列表时静默跳过。
func (a *chatApp) updateJobLocal(id string, fn func(*cron.CronJob)) {
	for i := range a.cron.jobs {
		if a.cron.jobs[i].ID == id {
			fn(&a.cron.jobs[i])
			return
		}
	}
}

// cronOptionsDraft 是定时任务可选行为的 UI 草稿（新建与编辑共用）。
// 下拉用字符串，超时用文本（提交时校验），开关绑定 *bool。
type cronOptionsDraft struct {
	recurring   string // "recurring" | "once"
	overlap     string // "skip" | "wait"
	timeout     string // 单次超时秒数（"0" 或空 = 默认 600 秒）
	notify      *bool  // 完成后是否发送邮件通知
	notifyEmail string // 邮件通知收件人
}

// newCronOptionsDraft 按当前任务配置构造编辑草稿。
func newCronOptionsDraft(j cron.CronJob) *cronOptionsDraft {
	recurring, overlap := "recurring", "skip"
	if !j.Recurring {
		recurring = "once"
	}
	if j.WaitRunning {
		overlap = "wait"
	}
	v := j.Notify
	return &cronOptionsDraft{
		recurring:   recurring,
		overlap:     overlap,
		timeout:     fmt.Sprint(j.TimeoutSec),
		notify:      &v,
		notifyEmail: j.NotifyEmail,
	}
}

// timeoutSeconds 解析超时草稿：空或 "0" = 默认（后端按 600 秒处理）。
// 非法值（非数字 / 负数）返回错误就地反馈并阻止提交，不再静默回退默认值；
// strconv.Atoi 对「12abc」这类前缀数字串同样报错，比 Sscanf 的宽松截断更严格。
func (d cronOptionsDraft) timeoutSeconds() (int, error) {
	s := strings.TrimSpace(d.timeout)
	if s == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("超时必须是 0 或正整数秒数，当前为 %q", d.timeout)
	}
	return n, nil
}

// toJobOptions 把草稿转换为后端选项；超时非法时返回错误（由调用方就地反馈）。
func (d cronOptionsDraft) toJobOptions() (cron.JobOptions, error) {
	seconds, err := d.timeoutSeconds()
	if err != nil {
		return cron.JobOptions{}, err
	}
	notify := d.notify != nil && *d.notify
	return cron.JobOptions{
		Recurring:   d.recurring != "once",
		TimeoutSec:  seconds,
		WaitRunning: d.overlap == "wait",
		Notify:      notify,
		NotifyEmail: strings.TrimSpace(d.notifyEmail),
	}, nil
}

// defaultCronOptionsDraft 是新建表单的默认选项。
func defaultCronOptionsDraft() cronOptionsDraft {
	notify := false
	return cronOptionsDraft{recurring: "recurring", overlap: "skip", timeout: "0", notify: &notify, notifyEmail: ""}
}

// newChatApp 构造带完整初始状态的 chatApp：全部 map 在此统一初始化，
// 渲染与事件路径不再散落 nil 检查；生产 Run 与测试共用同一构造路径，
// 保证初始化防御只此一处。
func newChatApp(bk Backend) *chatApp {
	return &chatApp{
		backend: bk,
		nav:     "chat",
		cron: cronPanelState{
			running:   map[string]bool{},
			pending:   map[string]bool{},
			runs:      map[string][]cron.CronRunRecord{},
			expanded:  map[string]bool{},
			editing:   map[string]bool{},
			editDraft: map[string]*cronEditDraft{},
			editErr:   map[string]string{},
			draftOpts: defaultCronOptionsDraft(),
		},
		toolPanel: toolsPanelState{
			tab:        "builtin",
			connecting: map[string]bool{},
		},
		toggles: toggleState{
			toolOn:        map[string]*bool{},
			toolOnSent:    map[string]bool{},
			skillOn:       map[string]*bool{},
			skillOnSent:   map[string]bool{},
			mcpOn:         map[string]*bool{},
			mcpOnSent:     map[string]bool{},
			mcpToolOn:     map[string]*bool{},
			mcpToolOnSent: map[string]bool{},
		},
	}
}

// Run 启动原生 UI 主循环，阻塞直到窗口关闭。
// 窗口骨架由 onevra 的 sidebar.Shell 提供（Mica 材质、可折叠侧栏、主题）。
func Run(bk Backend) error {
	app := newChatApp(bk)
	cfg := bk.Config()
	app.model.models, app.model.activeModel = cfg.Models, cfg.ActiveModel
	app.restoreHistory()
	app.navForPoll.Store("chat")
	if len(cfg.Models) == 0 {
		// 未配置模型：启动直达设置页补齐连接信息（OpenAI API 兼容格式）
		app.nav = "settings"
		app.navForPoll.Store("settings")
	}

	mygo.App.WhenReady(func() {
		app.sh = shell.NewShell(shell.ShellOptions{
			Title:    "Desktop Agent",
			Width:    1080,
			Height:   740,
			StateKey: "desktop-agent-main",
			Left:     app.leftNav,
			Content:  app.view,
			Theme:    theme.Onevra,
		})
		app.win = app.sh.Window()
		// 订阅回合事件：回合 goroutine → win.Update → 主线程状态
		bk.SetOnEvent(func(ev agent.AgentEvent) {
			app.win.Update(func() { app.handleEvent(ev) })
		})
		// 权限确认走 UI 弹窗：回合 goroutine 阻塞等待用户决策（见 askPermission）
		bk.SetPermissionAsker(app.askPermission)
		go app.statePoller()
		app.pollSnapshotsAsync() // 启动即拉一次首屏快照，不等第一个 2 秒 tick
	})
	return mygo.App.Run()
}

// setNav 切换面板：同步更新后台轮询镜像，并立即补拉一次该页快照，
// 避免切页后最多等 2 秒才看到内容。只在 UI 主线程调用。
func (a *chatApp) setNav(id string) {
	a.nav = id
	a.navForPoll.Store(id)
	a.pollSnapshotsAsync()
}

// syncConfigNow 配置变更后立即同步模型列表与选中项，并用一次带新序号的
// 补拉压过在途的旧轮询快照（否则刚切换的那一下可能被旧值闪回）。
// 仅在 UI 主线程调用；窗口未就绪时跳过补拉，同步部分仍然生效。
func (a *chatApp) syncConfigNow() {
	cfg := a.backend.Config()
	a.model.models, a.model.activeModel = cfg.Models, cfg.ActiveModel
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
