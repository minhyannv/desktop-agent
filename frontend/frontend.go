// Package frontend 提供 desktop-agent 的原生 UI（native UI）前端。
//
// 基于 github.com/egoist/mygo 的 ui 包与 github.com/oneo-me/onevra 组件库：
// 窗口骨架用 onevra 的 shells/sidebar（Mica 材质 + 可折叠侧栏 + 主题安装），
// 对话面板用 components/chat（回合折叠、工具活动卡、Composer 输入区），
// 列表与徽标等通用控件来自 components 包 —— 界面不使用 WebView。
//
// 架构（端口-适配器）：
//   - Backend 接口是前端对后端的全部依赖（端口）
//   - backend.System + TurnEngine 是该接口的唯一适配器
//   - 请求-响应用 Backend 方法；过程性数据统一走 SetOnEvent 的 agent.AgentEvent
//     单一通道（turn/tool/text/error/cancel/wake/bg/cron/compact 全阶段可见）
//   - 事件一律经 win.Update 回到 UI 主线程；状态只在主线程读写，无并发改状态
//
// 界面形态（onevra Shell：左侧栏 + 右内容区）：
//   - 对话：回合流（提示词气泡 + 可折叠工具步骤 + markdown 回复），
//     流式文本按 StreamID 增量渲染、Commit 定稿；主动停止渲染为中性「已停止」；
//     工具步骤/系统行/计划随会话落盘，重启与切会话都能还原
//   - 跨回合活动就地渲染为系统提示行；cron 运行态与结果经事件即时更新，
//     开启「邮件通知」的任务在完成后把结果发到指定邮箱（不在对话流注入系统行）
//   - 定时任务面板可创建/编辑，含周期性、超时、重叠策略、邮件通知与收件人五项可选行为
//   - 设置：多模型列表（可增删，BaseURL / APIKey 每模型独立必填）/
//     SMTP 邮件配置（服务器/端口/账号/授权码/发件人，可发测试邮件）/ 工作目录，
//     保存校验写盘结果；输入框左下角的模型选择器可即时切换当前模型
//   - 权限确认、危险操作确认、历史抽屉与技能/记忆编辑均为全局浮层；
//     操作失败统一走顶部限时提示条
//
// 状态与刷新：
//   - chatApp 按职责拆分子结构（cron/toolPanel/settings/skillEdit/memEdit
//     面板与浮层、session 会话、notice 提示、model 模型选择、snapshots
//     数据快照、lists 列表呈现、toggles 开关图、perm/confirm 对话框交接），
//     顶层只留对话核心与轮询运行字段；全部 map 在 newChatApp 统一初始化
//   - 后台状态快照每 2 秒拉取一次；setNav 切页补拉、配置变更补拉、cron 事件
//     即时刷新与定时轮询共用 pollSnapshotsAsync 单一快照通道（带序号，
//     旧快照后到不会覆盖新结果；事件更新与轮询更新收敛到同一路径）
//   - 快照应用前逐项对比：未变化的状态跳过重赋值与开关图重建
package frontend

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/components/chat"
	"github.com/oneo-me/onevra/source/icons/lucide"
	shell "github.com/oneo-me/onevra/source/shells/sidebar"
	"github.com/oneo-me/onevra/source/theme"

	"desktop-agent/backend"
	"desktop-agent/backend/agent"
	"desktop-agent/backend/cron"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/mailer"
	"desktop-agent/backend/mcp"
	"desktop-agent/backend/memory"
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
	HistoryTurns() []agent.TurnSummary                                             // 跨重启持久化的回合摘要（恢复对话展示）
	ListSessions() []agent.SessionMeta                                             // 会话列表（按更新时间倒序）
	SessionID() string                                                             // 后端当前会话 ID（会话同步的权威来源）
	NewSession() string                                                            // 新建会话并切换（返回新会话 ID）
	SwitchSession(id string) bool                                                  // 切换会话（重置并加载目标会话历史）
	DeleteSession(id string) bool                                                  // 删除会话
	ListTodos() []tools.Todo                                                       // agent 计划快照（todo_write 写入，按会话隔离）
	ListCronJobs() []cron.CronJob                                                  // cron 任务快照
	CreateCronJob(expr, prompt string, opts cron.JobOptions) (cron.CronJob, error) // 创建定时任务（含可选行为）
	UpdateCronJob(id, expr, prompt string, opts cron.JobOptions) error             // 修改定时任务（保 ID；表达式/内容/可选行为）
	DeleteCronJob(id string) bool                                                  // 删除定时任务（不存在返回 false）
	CronRuns(jobID string) []agent.CronRunRecord                                   // 定时任务运行历史（新的在前；独立会话执行的落盘记录）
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
	SetSMTP(cfg mailer.Config) error                                                                        // 更新 SMTP 邮件通知配置；返回写盘错误
	TestSMTP(cfg mailer.Config, to string) error                                                            // 用给定配置发一封测试邮件（不落盘）
	SetToolEnabled(name string, enabled bool) error                                                         // 内置工具开关；返回写盘错误
	SetSkillEnabled(name string, enabled bool) error                                                        // 技能开关；返回写盘错误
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
	runs        map[string][]agent.CronRunRecord // 运行历史缓存（jobID → 最新在前）
	running     map[string]bool                  // 运行中任务（后端快照 ∪ 事件/点击乐观态）
	pending     map[string]bool                  // 已收到 fire 但尚未收到 end 的任务（乐观态来源）
	runningSeq  uint64                           // 最近一次运行态事件的快照序号；更早快照不覆盖运行态
	expanded    map[string]bool                  // 运行历史展开态（jobID → 展开）
	editing     map[string]bool                  // 编辑展开态（jobID → 展开）
	editDraft   map[string]*cronEditDraft        // 编辑草稿（jobID → 表达式/内容/选项）
	editErr     map[string]string                // 编辑就地错误（jobID → 原因；校验失败不落盘）
	createOpen  bool                             // 新建面板是否展开（默认折叠）
	draftExpr   string                           // 新建：cron 表达式
	draftPrompt string                           // 新建：触发内容
	draftOpts   cronOptionsDraft                 // 新建：可选行为草稿
	err         string                           // 创建失败原因（成功后清空）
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
	smtpDraft     mailer.Config
	smtpPortDraft string // 端口输入框绑定值（保存时校验并转 int）
	smtpTestTo    string // 「发送测试邮件」的收件人
	smtpTesting   bool   // 测试发信进行中（按钮禁用）
	smtpStatus    string
	smtpStatusOK  bool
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
	sessions        []agent.SessionMeta // 会话列表（每 2 秒刷新，更新时间倒序）
	sessionID       string              // 当前会话 ID（以后端 SessionID() 为权威来源同步）
	historyExpanded bool                // 历史抽屉打开意图
	historyOpen     bool                // DialogBase 的 open 指针（Esc / 遮罩点击自动置 false）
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
			runs:      map[string][]agent.CronRunRecord{},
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

// liveTurn 返回事件应归属的当前回合。
// 优先使用显式引用 currentTurn：它只在 EventTurnEnd 时清空，因此回合变成
// Failed/Cancelled 之后，收尾事件仍能正确归属。旧实现靠状态倒序查找，
// 一旦置 Failed 就再也找不到该回合，TurnEnd 的收尾分支成为死代码。
// 引用缺失时（测试直接构造 entries、或无前置卡片回合补建前）回退到倒序扫描，
// 跳过系统提示行，并把找到的回合缓存为当前引用。
func (a *chatApp) liveTurn() *turnRecord {
	if a.currentTurn != nil {
		return a.currentTurn
	}
	for i := len(a.entries) - 1; i >= 0; i-- {
		tr := a.entries[i].turn
		if tr == nil {
			continue // 系统提示行不参与回合归属
		}
		if tr.status == chat.Running || tr.status == chat.Waiting {
			a.currentTurn = tr
			return tr
		}
		return nil // 最近的回合已结束：后续事件属于尚未创建的新回合
	}
	return nil
}

// runningNow 回合是否进行中：从 currentTurn 引用派生（send/EventTurnStart
// 经 appendTurn 置引用、EventTurnEnd 清引用），不再与 bool 字段双轨同步——
// 旧实现在五处成对维护 running/currentTurn，漏一处就出现「引用已清、
// 按钮仍显示停止中」之类的错位。
func (a *chatApp) runningNow() bool { return a.currentTurn != nil }

// appendTurn 追加一个回合并设为当前活跃回合。
// send() 与唤醒回合补建共用，避免两处各自维护 ID 分配与引用。
func (a *chatApp) appendTurn(prompt string, status chat.Status) *turnRecord {
	a.nextTurn++
	tr := &turnRecord{
		id:     fmt.Sprintf("turn-%d", a.nextTurn),
		prompt: prompt,
		status: status,
	}
	a.entries = append(a.entries, convEntry{turn: tr})
	a.currentTurn = tr
	return tr
}

// handleEvent 处理一个后端事件（主线程）：按事件类型路由到
// 回合事件 / 定时任务事件 / 系统提示事件三个处理器，自身只做一次分派。
func (a *chatApp) handleEvent(ev agent.AgentEvent) {
	switch ev.Kind {
	case agent.EventTurnStart, agent.EventToolStart, agent.EventToolEnd,
		agent.EventTextDelta, agent.EventTextCommit, agent.EventError,
		agent.EventTurnCancel, agent.EventTurnEnd:
		a.handleTurnEvent(ev)
	case agent.EventCronFire, agent.EventCronEnd:
		a.handleCronEvent(ev)
	case agent.EventSubStart, agent.EventSubTurn, agent.EventSubToolStart,
		agent.EventSubToolEnd, agent.EventSubEnd:
		a.handleSubEvent(ev)
	default: // EventCompactStart / EventCompactEnd / EventMemoryStart / EventMemoryEnd
		a.handleNoticeEvent(ev)
	}
}

// handleTurnEvent 处理主对话回合事件：回合状态、工具步骤、流式文本与收尾。
func (a *chatApp) handleTurnEvent(ev agent.AgentEvent) {
	switch ev.Kind {
	case agent.EventTurnStart:
		if tr := a.liveTurn(); tr != nil && (tr.status == chat.Waiting || tr.status == chat.Running) {
			tr.status = chat.Running
		} else {
			// 无前置卡片的回合（测试直接注入事件等场景）按事件输入补建，
			// 否则工具步骤与最终回复均无处归属。
			// appendTurn 内部无条件重设 currentTurn，无需先清旧引用。
			a.appendTurn(ev.Text, chat.Running)
		}
	case agent.EventToolStart:
		if tr := a.liveTurn(); tr != nil {
			a.nextTool++
			tr.tools = append(tr.tools, toolCall{
				id:     fmt.Sprintf("tool-%d", a.nextTool),
				action: ev.Tool,
				detail: ev.Detail, // 后端 ToolStart 把参数预览放 Detail（协议注释语义）
				status: chat.Running,
			})
		}
	case agent.EventToolEnd:
		if tr := a.liveTurn(); tr != nil {
			// 从后往前找同名且仍在运行的工具调用（同一工具可多次调用）
			for i := len(tr.tools) - 1; i >= 0; i-- {
				if tr.tools[i].action == ev.Tool && tr.tools[i].status == chat.Running {
					tr.tools[i].status = toolEndStatus(ev.Status)
					tr.tools[i].output = ev.Text // 后端 ToolEnd 把输出预览放 Text（协议注释语义）
					break
				}
			}
		}
		// todo_write 一完成就刷新计划：不等 2 秒轮询，避免「工具已完成、
		// 待办条仍显示旧状态」的错位。
		if ev.Tool == "todo_write" {
			a.snapshots.todos = a.backend.ListTodos()
		}
	case agent.EventTextDelta:
		if tr := a.liveTurn(); tr != nil {
			if tr.streamID != ev.StreamID {
				// 新一次 LLM 输出尝试：丢弃上一轮（可能是失败重试）的半截文本
				tr.stream = ""
				tr.streamID = ev.StreamID
			}
			tr.stream += ev.Text
		}
	case agent.EventTextCommit:
		if tr := a.liveTurn(); tr != nil {
			if tr.final != "" {
				tr.final += "\n\n"
			}
			tr.final += ev.Text
			tr.stream = ""
			tr.streamID = ""
		}
	case agent.EventError:
		// LLM 客户端可能把用户停止包装成 "context canceled" 错误上报。
		// 后端已让取消优先走 EventTurnCancel；这里兜底把这类文本
		// 归一化为中性取消渲染，而不是红色失败。
		if isCancelError(ev.Text) {
			a.cancelLiveTurn("回合已被用户中断")
			return
		}
		if tr := a.liveTurn(); tr != nil {
			tr.status = chat.Failed
			tr.errText = ev.Text
		}
	case agent.EventTurnCancel:
		// 用户主动停止：中性「已停止」，不是红色失败；引用仍在，TurnEnd 可正常收尾
		a.cancelLiveTurn(ev.Text)
	case agent.EventTurnEnd:
		a.finishTurn()
	}
}

// handleSubEvent 把子代理进度事件归到父 task 工具卡下（主线程）。
// sub_start 到达时父 task 卡已由 tool_start 创建：绑定最近一张尚未归属的
// 运行中 task 卡；后续事件按 RunID 定位，避免同回合多次 task 串号。
func (a *chatApp) handleSubEvent(ev agent.AgentEvent) {
	tr := a.liveTurn()
	if tr == nil {
		return
	}
	card := func() *toolCall {
		for i := range tr.tools {
			if tr.tools[i].runID == ev.RunID {
				return &tr.tools[i]
			}
		}
		return nil
	}
	switch ev.Kind {
	case agent.EventSubStart:
		// 同一回合可顺序多次 task：取最后一张未绑定且仍在运行的 task 卡。
		for i := len(tr.tools) - 1; i >= 0; i-- {
			tc := &tr.tools[i]
			if tc.action == "task" && tc.runID == "" && tc.status == chat.Running {
				tc.runID = ev.RunID
				tc.subs = append(tc.subs, subStep{
					id: ev.RunID + "-start", action: "子代理",
					detail: ev.Text, status: chat.Running,
				})
				return
			}
		}
	case agent.EventSubTurn:
		if tc := card(); tc != nil {
			tc.subs = append(tc.subs, subStep{
				id:     fmt.Sprintf("%s-turn-%d", ev.RunID, len(tc.subs)),
				action: "轮次", detail: ev.Detail + " " + ev.Text,
				status: chat.Completed,
			})
		}
	case agent.EventSubToolStart:
		if tc := card(); tc != nil {
			tc.subs = append(tc.subs, subStep{
				id:     fmt.Sprintf("%s-tool-%d", ev.RunID, len(tc.subs)),
				action: "工具", detail: ev.Detail, status: chat.Running,
			})
		}
	case agent.EventSubToolEnd:
		if tc := card(); tc != nil {
			// 子代理工具串行执行：从后往前找最近一条仍在运行的工具行收敛。
			for i := len(tc.subs) - 1; i >= 0; i-- {
				if tc.subs[i].action == "工具" && tc.subs[i].status == chat.Running {
					tc.subs[i].status = subEndStatus(ev.Status)
					tc.subs[i].output = ev.Text
					break
				}
			}
		}
	case agent.EventSubEnd:
		if tc := card(); tc != nil {
			// 收敛起始行：子代理整体状态即 task 卡下的汇总状态。
			for i := range tc.subs {
				if tc.subs[i].action == "子代理" {
					tc.subs[i].status = subEndStatus(ev.Status)
					tc.subs[i].output = ev.Text
					break
				}
			}
		}
	}
}

// subEndStatus 把子代理结束状态映射到 chat.Status（max_turns 视作失败）。
func subEndStatus(s string) chat.Status {
	switch s {
	case "cancelled":
		return chat.Cancelled
	case "error", "max_turns":
		return chat.Failed
	default: // completed / denied 等
		return chat.Completed
	}
}

// isCancelError 判断错误文本是否为上下文取消（用户停止的另一种到达路径）。
func isCancelError(text string) bool {
	return strings.Contains(text, "context canceled")
}

// cancelLiveTurn 把当前回合渲染为用户中断：中性状态、清空未定稿流式文本。
func (a *chatApp) cancelLiveTurn(note string) {
	tr := a.liveTurn()
	if tr == nil {
		return
	}
	tr.status = chat.Cancelled
	tr.stopNote = note
	if tr.stopNote == "" {
		tr.stopNote = "回合已被用户中断"
	}
	tr.stream = ""
	tr.streamID = ""
}

// finishTurn 收尾当前回合：兜底收敛漏发 ToolEnd 的工具卡、补齐空回复、
// 清空活跃引用。压缩标志一并复位（回合结束不可能仍在压缩）。
func (a *chatApp) finishTurn() {
	if tr := a.liveTurn(); tr != nil {
		// 兜底：后端任何漏发的 ToolEnd 都不能让工具卡永久停在「运行中」
		for i := range tr.tools {
			if tr.tools[i].status == chat.Running {
				tr.tools[i].status = chat.Cancelled
				tr.tools[i].output = "回合已结束，工具未返回结果"
			}
			// 子步骤同样收敛：Stop/异常结束时不能让进度行永久转圈。
			for j := range tr.tools[i].subs {
				if tr.tools[i].subs[j].status == chat.Running {
					tr.tools[i].subs[j].status = chat.Cancelled
				}
			}
		}
		if tr.status == chat.Running || tr.status == chat.Waiting {
			tr.status = chat.Completed
			// 只有成功回合才回退到 LastAssistantText；失败/取消回合不再
			// 借用上一条助手文本，避免把上一回合的回复显示成当前回复
			if tr.final == "" {
				tr.final = a.backend.LastAssistantText()
			}
		}
		tr.stream = ""
		tr.streamID = ""
		a.currentTurn = nil
	}
	a.compactingNow = false
}

// handleCronEvent 处理定时任务事件（主线程）：只更新纯内存运行态，
// 运行历史、任务列表与熔断状态经统一快照通道后台刷新（pollSnapshotsAsync），
// 不在 UI 主线程做磁盘 IO；事件更新与轮询更新收敛到同一路径。
func (a *chatApp) handleCronEvent(ev agent.AgentEvent) {
	switch ev.Kind {
	case agent.EventCronFire:
		// 触发即置运行态：快任务可能整个「运行中」阶段都落在两次轮询之间。
		// 记入 pending，后续旧快照也不能把乐观态抹掉。
		a.cron.pending[ev.Tool] = true
		a.cron.running[ev.Tool] = true
		a.cron.runningSeq = a.snapshotSeq.Load()
		a.pollSnapshotsAsync()
	case agent.EventCronEnd:
		// skipped 只代表本次重叠触发被跳过，任务本体可能仍在运行，
		// 绝不能清运行态；其余结束状态才结算本次 running。
		if ev.Status != agent.CronStatusSkipped {
			delete(a.cron.pending, ev.Tool)
			delete(a.cron.running, ev.Tool)
			a.cron.runningSeq = a.snapshotSeq.Load()
		}
		// 结果即时落地：运行历史、运行次数与熔断状态经快照通道刷新
		a.pollSnapshotsAsync()
	}
}

// handleNoticeEvent 处理对话流中的系统提示事件：上下文压缩与记忆提取。
// 两者都是回合内静默的 LLM 调用，落系统行让用户知道「正在转圈」的原因。
func (a *chatApp) handleNoticeEvent(ev agent.AgentEvent) {
	switch ev.Kind {
	case agent.EventCompactStart:
		a.compactingNow = true
		a.entries = append(a.entries, convEntry{system: "正在压缩上下文…"})
	case agent.EventCompactEnd:
		a.compactingNow = false
		a.entries = append(a.entries, convEntry{system: "上下文已压缩"})
	case agent.EventMemoryStart:
		a.entries = append(a.entries, convEntry{system: "正在提取记忆…"})
	case agent.EventMemoryEnd:
		a.entries = append(a.entries, convEntry{system: "记忆已更新"})
	}
}

// toolEndStatus 把后端 tool_end 的结果状态映射为活动卡状态。
// 参数解析失败与权限拒绝不是「成功完成」；取消也不是失败。
func toolEndStatus(s string) chat.Status {
	switch s {
	case "denied", "error":
		return chat.Failed
	case "cancelled":
		return chat.Cancelled
	default:
		return chat.Completed
	}
}

// view 是 Shell 的内容区视图：MyGo 每帧在主线程调用。
// 顶部留出 Shell 浮动标题栏的高度；全局快捷键在此注册。
func (a *chatApp) view(c *ui.Context) {
	// 全局快捷键：Ctrl/Cmd+N 新建会话（自动切回对话页）、Ctrl/Cmd+, 打开设置。
	c.OnShortcut(ui.Cmd, ui.KeyN, func() {
		a.newSessionAction(true)
	})
	c.OnShortcut(ui.Cmd, ui.KeyComma, func() { a.setNav("settings") })

	ui.Column(c).Fill().Padding(shell.HeaderHeight(c), 0, 0, 0).Children(func() {
		a.noticeBar(c)
		switch a.nav {
		case "cron":
			a.cronView(c)
		case "tools":
			a.toolsView(c)
		case "skills":
			a.skillsView(c)
		case "memory":
			a.memoryView(c)
		case "settings":
			a.settingsView(c)
		default:
			a.chatView(c)
		}
	})
	// 全局浮层在所有导航页之上渲染：权限确认、危险操作确认与技能/记忆编辑
	a.permissionDialog(c)
	a.confirmDialog(c)
	a.skillDialog(c)
	a.memDialog(c)
}

// noticeBar 在内容区顶部显示一条限时提示（成功/失败反馈）。
// 无提示或已过期时不占任何空间；清空只在主线程发生。
func (a *chatApp) noticeBar(c *ui.Context) {
	if a.notice.notice == "" {
		return
	}
	if time.Since(a.notice.noticeAt) > a.noticeTTL() {
		a.notice.notice = ""
		return
	}
	t := c.Theme()
	color := t.Danger
	if a.notice.noticeOK {
		color = t.Accent
	}
	ui.Box(c).FillWidth().Padding(8, 12).Radius(8).Background(t.Surface).Children(func() {
		components.Text(c, a.notice.notice).FontSize(12).TextColor(color).Selectable()
	})
}

// askPermission 处理一次权限确认请求（回合 goroutine 调用，阻塞直至用户决策）。
// 状态置位经 win.Update 切到主线程渲染对话框，随后等待 perm.result 的决策；
// 已有未决请求时直接拒绝（回合内工具串行执行，此处仅防御并发路径）。
func (a *chatApp) askPermission(ctx context.Context, req hooks.PermissionRequest) hooks.PermissionDecision {
	ch := make(chan hooks.PermissionDecision, 1)
	a.win.Update(func() {
		if a.perm.pending != nil {
			ch <- hooks.PermissionDeny
			return
		}
		a.perm.pending = &req
		a.perm.result = ch
		a.perm.open = true
	})
	select {
	case dec := <-ch:
		return dec
	case <-ctx.Done():
		// Stop/Shutdown：撤回弹窗并唤醒回合 goroutine，绝不让它悬挂在 channel 上。
		// 清 state 前比对通道身份，避免误撤后来新回合的弹窗。
		if a.win != nil {
			a.win.Update(func() {
				if a.perm.result == ch {
					a.perm.pending = nil
					a.perm.result = nil
					a.perm.open = false
				}
			})
		}
		return hooks.PermissionDeny
	}
}

// resolvePermission 结算当前权限确认（主线程）：
// 清理待决状态并唤醒阻塞的回合 goroutine（决策经 perm.result 通道回传）。
func (a *chatApp) resolvePermission(dec hooks.PermissionDecision) {
	req := a.perm.pending
	ch := a.perm.result
	if req == nil || ch == nil {
		return
	}
	a.perm.pending = nil
	a.perm.result = nil
	a.perm.open = false

	ch <- dec
}

// confirmRequest 是一次危险操作的二次确认请求。
type confirmRequest struct {
	title     string
	body      string
	action    string
	onConfirm func()
}

// askConfirm 弹出二次确认（主线程调用）。取消 / Esc / 遮罩点击均不执行操作。
func (a *chatApp) askConfirm(title, body, action string, onConfirm func()) {
	a.confirm.pending = &confirmRequest{title: title, body: body, action: action, onConfirm: onConfirm}
	a.confirm.open = true
}

// resolveConfirm 结算一次确认（主线程）：清状态，approve 时才执行回调。
func (a *chatApp) resolveConfirm(approve bool) {
	req := a.confirm.pending
	if req == nil {
		return
	}
	a.confirm.pending = nil
	a.confirm.open = false
	if approve && req.onConfirm != nil {
		req.onConfirm()
	}
}

// frameDialog 渲染标准模态浮层：半透明遮罩 + 居中面板（宽度参数化），
// 正文经 body 回调注入；Esc / 遮罩点击由 DialogBase 置 open=false。
// confirmDialog / permissionDialog / formDialog 共用，样式收敛到一处。
func frameDialog(c *ui.Context, open *bool, width float32, body func()) {
	t := c.Theme()
	ui.DialogBase(c, open, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.4))
		panel.Background(t.Background).Radius(12).Border(1, t.Border).
			Shadow(0, 8, 30, 0, ui.RGBA(0, 0, 0, 0.2)).Padding(18, 22).Width(width)
		panel.Children(body)
	})
}

// dangerButton 渲染破坏性操作的主按钮（红色填充，区别于常规主操作）。
func dangerButton(c *ui.Context, label string) ui.Element {
	return components.Button(c, label, components.ButtonPrimary).
		Background(c.Theme().Danger)
}

// confirmDialog 渲染危险操作确认对话框（全局浮层，位于所有导航页之上）。
func (a *chatApp) confirmDialog(c *ui.Context) {
	req := a.confirm.pending
	if req == nil {
		return
	}
	frameDialog(c, &a.confirm.open, 420, func() {
		ui.Column(c).FillWidth().Gap(12).Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				components.Icon(c, lucide.CircleAlert).Size(16, 16).TextColor(c.Theme().Warning)
				components.Text(c, req.title).FontSize(15).Bold()
			})
			components.Text(c, req.body).FontSize(13).TextColor(c.Theme().Text).Selectable()
			ui.Row(c).FillWidth().Justify(ui.End).Gap(8).Children(func() {
				if components.Button(c, "取消", components.ButtonOutline).Clicked() {
					a.resolveConfirm(false)
				}
				if dangerButton(c, req.action).Clicked() {
					a.resolveConfirm(true)
				}
			})
		})
	})
	// Esc / 背景点击：DialogBase 置 open=false，按取消处理
	if !a.confirm.open && a.confirm.pending != nil {
		a.resolveConfirm(false)
	}
}

// permissionDialog 渲染权限确认对话框（全局浮层）。
// Esc / 点击背景关闭（perm.open 被置 false）视为拒绝，避免回合 goroutine 悬挂。
// 决策三档：允许一次 / 本回合总是（同 Scope 不再询问）/ 永久允许（落盘 config）。
func (a *chatApp) permissionDialog(c *ui.Context) {
	req := a.perm.pending
	if req == nil {
		return
	}
	t := c.Theme()
	frameDialog(c, &a.perm.open, 440, func() {
		ui.Column(c).FillWidth().Gap(12).Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				components.Icon(c, lucide.CircleAlert).Size(16, 16).TextColor(t.Warning)
				components.Text(c, "权限确认").FontSize(15).Bold()
			})
			components.Text(c, "工具 "+req.Tool+"："+req.Reason).
				FontSize(13).TextColor(t.Text).Selectable()
			if detail := permInputDetail(req); detail != "" {
				ui.Box(c).FillWidth().Padding(10, 12).Radius(8).
					Background(t.Background.Mix(t.Text, .06)).Children(func() {
					components.Text(c, detail).FontSize(12).Selectable()
				})
			}
			if components.Button(c, "拒绝", components.ButtonOutline).Clicked() {
				a.resolvePermission(hooks.PermissionDeny)
			}
			ui.Row(c).FillWidth().Justify(ui.End).Gap(8).Children(func() {
				if components.Button(c, "允许一次", components.ButtonSecondary).Clicked() {
					a.resolvePermission(hooks.PermissionAllowOnce)
				}
				if components.Button(c, "本回合总是", components.ButtonSecondary).Clicked() {
					a.resolvePermission(hooks.PermissionAllowSession)
				}
				if components.Button(c, "永久允许", components.ButtonPrimary).Clicked() {
					a.resolvePermission(hooks.PermissionAllowAlways)
				}
			})
			components.Text(c, "「本回合总是」仅当前回合内同类别不再询问；「永久允许」写入配置，重启后仍生效。").
				FontSize(12).TextColor(t.TextMuted)
		})
	})
	// Esc / 背景点击关闭：按拒绝结算（回合 goroutine 不能悬挂等待）
	if !a.perm.open && a.perm.pending != nil {
		a.resolvePermission(hooks.PermissionDeny)
	}
}

// permInputDetail 提取权限请求的关键参数用于展示：
// 优先 command/path/url 字段，否则压缩 JSON 全量（截断 500 字符）。
func permInputDetail(req *hooks.PermissionRequest) string {
	for _, k := range []string{"command", "path", "url"} {
		if s, ok := req.Input[k].(string); ok && s != "" {
			return s
		}
	}
	if len(req.Input) == 0 {
		return ""
	}
	data, err := json.Marshal(req.Input)
	if err != nil {
		return ""
	}
	return clipText(string(data), 500)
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

// pollSnapshotsAsync 分配新快照序号、后台拉取当前面板快照并回主线程应用：
// setNav 切页补拉、syncConfigNow 配置同步、statePoller 定时轮询与
// cron 事件的即时刷新共用这一条快照通道（此前三处复制粘贴同一模式）。
// 在途旧快照因序号更小在 applyStateSnapshots 被丢弃。
// 只在 UI 主线程调用；窗口未就绪（测试路径）时静默跳过。
func (a *chatApp) pollSnapshotsAsync() {
	win := a.win
	if win == nil {
		return
	}
	go func() {
		seq := a.snapshotSeq.Add(1)
		sn := a.fetchStateSnapshots(a.currentNav())
		sn.seq = seq
		win.Update(func() { a.applyStateSnapshots(sn) })
	}()
}

// leftNav 渲染左侧导航（onevra Sidebar）：工作区（对话 / 定时任务 / 设置）
// 与能力（工具 / 技能 / 记忆）。选中项图标与文字变强调色并加粗，
// 悬停显示快捷键提示；任务数以徽标展示；活动即对话流本身，
// 不设独立的活动导航项。
func (a *chatApp) leftNav(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).Fill().Padding(shell.HeaderHeight(c), 0, 0, 0).
		// 极浅暖灰：侧栏与白色内容区拉开层次
		Background(t.Background.Mix(t.Text, .03)).
		Children(func() {
			components.Sidebar(c).Children(func() {
				item := func(id, label, tip string, icon *ui.SVG, count int) {
					selected := a.nav == id
					el := components.SidebarItemWithContent(c, label, selected,
						func(c *ui.Context, size float32) {
							// 图标随选中态变色：当前页强调色、其余弱化
							color := t.TextMuted
							if selected {
								color = t.Accent
							}
							components.Icon(c, icon).Size(size, size).TextColor(color)
						},
						func(c *ui.Context) ui.Element {
							// 文字随选中态变色加粗，与图标一起标识当前页
							text := components.Text(c, label).SingleLine()
							if selected {
								text.TextColor(t.Accent).Bold()
							}
							return text
						},
						func(c *ui.Context, size float32) {
							if count > 0 {
								components.Badge(c, fmt.Sprint(count), components.BadgeOptions{})
							}
						})
					if tip != "" {
						el = el.Tooltip(tip)
					}
					el.OnClick(func() { a.setNav(id) })
				}
				a.navSection(c, "工作区", func() {
					item("chat", "对话", "Ctrl+N 新建会话", lucide.MessageCircle(), 0)
					item("cron", "定时任务", "", lucide.AlarmClock(), len(a.cron.jobs))
					item("settings", "设置", "Ctrl+, 打开设置", lucide.Settings(), 0)
				})
				a.navSection(c, "能力", func() {
					item("tools", "工具", "", lucide.Wrench(), len(a.snapshots.tools))
					item("skills", "技能", "", lucide.BookOpen(), len(a.snapshots.skills))
					item("memory", "记忆", "", lucide.Brain(), len(a.snapshots.memories))
				})
			})
		})
}

// navSection 渲染导航分组：小号弱化标签 + 组内条目。
// 不复用组件库 SidebarSection：分组标签字号更小一档（0.75rem），
// 与可点条目拉开视觉层级。
func (a *chatApp) navSection(c *ui.Context, label string, fn func()) {
	t := c.Theme()
	ui.Column(c).FillWidth().MinWidth(0).Gap(t.Space(1)).Children(func() {
		components.Text(c, label).FontSize(t.Rem(.75)).Bold().TextColor(t.TextMuted).
			Padding(t.Space(1), t.Space(2), t.Space(1), t.Space(2))
		fn()
	})
}

// ---------------------------------------------------------------------------
// 后台轮询
// ---------------------------------------------------------------------------

// statePoller 每 2 秒刷新一次状态快照（后台只读拉取，写回 UI 状态
// 统一经 win.Update 回到主线程）。
func (a *chatApp) statePoller() {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for range t.C {
		a.pollSnapshotsAsync()
	}
}

// stateSnapshots 一次轮询拉取的全量状态快照。
type stateSnapshots struct {
	seq         uint64 // 发起序号：旧快照后到时不覆盖新快照
	todos       []tools.Todo
	jobs        []cron.CronJob
	cronRuns    map[string][]agent.CronRunRecord // nil = 本次未拉取，沿用缓存
	cronRunning map[string]bool
	tools       []tools.ToolInfo
	mcps        []mcp.MCPServerStatus
	skills      []skill.SkillEntry
	memories    []memory.MemoryFile
	ctxUsage    agent.ContextUsage
	sessions    []agent.SessionMeta
	sessionID   string
	models      []backend.ModelEntry // 可切换模型列表（来自 Config()）
	activeModel string               // 当前选中模型名（来自 Config()）
}

// fetchStateSnapshots 拉取后端状态（不触碰 UI 状态，可在任意 goroutine 调用）。
// 运行历史是唯一「每个任务读一次文件」的重操作，只在定时任务页或有任务
// 正在运行时拉取；切换面板由 setNav 立即补拉一次，用户无需等下一轮轮询。
func (a *chatApp) fetchStateSnapshots(nav string) stateSnapshots {
	jobs := a.backend.ListCronJobs()
	cronRunning := a.backend.CronRunning()
	cfg := a.backend.Config()
	sn := stateSnapshots{
		todos:       a.backend.ListTodos(),
		jobs:        jobs,
		cronRunning: cronRunning,
		tools:       a.backend.ListTools(),
		mcps:        a.backend.ListMCPServers(),
		skills:      a.backend.ListSkills(),
		memories:    a.backend.ListMemories(),
		ctxUsage:    a.backend.ContextUsage(),
		sessions:    a.backend.ListSessions(),
		sessionID:   a.backend.SessionID(),
		models:      cfg.Models,
		activeModel: cfg.ActiveModel,
	}
	if nav == "cron" || len(cronRunning) > 0 {
		cronRuns := make(map[string][]agent.CronRunRecord, len(jobs))
		for _, j := range jobs {
			cronRuns[j.ID] = a.backend.CronRuns(j.ID)
		}
		sn.cronRuns = cronRuns
	}
	return sn
}

// applyStateSnapshots 把快照写入 UI 状态（含开关图重建），
// 只能在 UI 主线程调用；开关提交是即时的，此处覆盖不会丢用户操作。
// 序号小于已应用快照的直接丢弃，防止旧一轮轮询覆盖切页补拉的新结果。
// 与当前状态逐项对比（reflect.DeepEqual）：未变化的部分跳过重赋值与
// 开关图重建——开关图每 2 秒重建会制造全新 *bool 指针，破坏 Switch
// 跨帧绑定的指针稳定性，也让帧间变化检测多出伪差异。
func (a *chatApp) applyStateSnapshots(sn stateSnapshots) {
	if sn.seq < a.appliedSeq {
		return
	}
	a.appliedSeq = sn.seq
	if !reflect.DeepEqual(a.snapshots.todos, sn.todos) {
		a.snapshots.todos = sn.todos
	}
	if !reflect.DeepEqual(a.cron.jobs, sn.jobs) {
		a.cron.jobs = sn.jobs
	}
	if sn.cronRuns != nil { // nil 表示本轮未拉取，沿用缓存
		a.cron.runs = sn.cronRuns
	}
	if sn.cronRunning != nil && sn.seq > a.cron.runningSeq {
		// 只采信晚于最近一次运行态事件的快照；在途旧快照不得把
		// 刚结束的任务写回「运行中」。已发 fire 未发 end 的乐观态始终保留。
		merged := make(map[string]bool, len(sn.cronRunning)+len(a.cron.pending))
		for id := range sn.cronRunning {
			merged[id] = true
		}
		for id := range a.cron.pending {
			merged[id] = true
		}
		a.cron.running = merged
	}
	if !reflect.DeepEqual(a.snapshots.tools, sn.tools) {
		a.snapshots.tools = sn.tools
		a.rebuildToolToggles(sn.tools)
	}
	if !reflect.DeepEqual(a.snapshots.mcps, sn.mcps) {
		a.snapshots.mcps = sn.mcps
		a.rebuildMCPToggles(sn.mcps)
	}
	if !reflect.DeepEqual(a.snapshots.skills, sn.skills) {
		a.snapshots.skills = sn.skills
		a.rebuildSkillToggles(sn.skills)
	}
	if !reflect.DeepEqual(a.snapshots.memories, sn.memories) {
		a.snapshots.memories = sn.memories
	}
	a.ctxUsage = sn.ctxUsage
	if !reflect.DeepEqual(a.model.models, sn.models) {
		a.model.models = sn.models
	}
	if sn.activeModel != "" {
		a.model.activeModel = sn.activeModel
	}
	a.applySessions(sn.sessions)
	a.syncSessionID(sn.sessionID)
}

// rebuildToolToggles 重建内置工具开关图（tools 快照变化时）。
func (a *chatApp) rebuildToolToggles(list []tools.ToolInfo) {
	on := make(map[string]*bool, len(list))
	for _, t := range list {
		v := t.Enabled
		on[t.Name] = &v
	}
	a.toggles.toolOn = on
	a.toggles.toolOnSent = ptrBoolMap(on)
}

// rebuildMCPToggles 重建 MCP 服务器级与逐工具开关图（mcps 快照变化时）。
func (a *chatApp) rebuildMCPToggles(servers []mcp.MCPServerStatus) {
	on, toolOn := buildMCPToggles(servers)
	a.toggles.mcpOn, a.toggles.mcpOnSent = on, ptrBoolMap(on)
	a.toggles.mcpToolOn, a.toggles.mcpToolOnSent = toolOn, ptrBoolMap(toolOn)
}

// rebuildSkillToggles 重建技能开关图（skills 快照变化时）。
func (a *chatApp) rebuildSkillToggles(list []skill.SkillEntry) {
	on := make(map[string]*bool, len(list))
	for _, s := range list {
		v := s.Enabled
		on[s.Name] = &v
	}
	a.toggles.skillOn = on
	a.toggles.skillOnSent = ptrBoolMap(on)
}
