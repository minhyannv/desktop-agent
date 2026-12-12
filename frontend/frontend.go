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
//     backend.AgentEvent 单一事件通道（turn/tool/text/cron/compact/memory/sub
//     全阶段可见）；
//   - 事件一经 win.Update 回到 UI 主线程；状态只在主线程读写，无并发改状态。
//
// 包内文件：
//   - frontend.go   本文件：文档、Backend 接口、chatApp 状态结构体、
//     util、newChatApp、Run、setNav/syncConfigNow/currentNav；
//   - events.go     事件处理（回合/子代理/cron/系统提示）；
//   - snapshots.go  状态快照轮询（唯一的后台拉取通道）；
//   - dialog.go     权限确认与危险操作确认对话框；
//   - theme_content.go 内容优先主题（间距/字号/圆角/滚动条）；
//   - view_shell.go Shell 骨架：view / noticeBar / leftNav / navSection；
//   - view_chat.go  对话页（对话流/输入区/历史抽屉）；
//   - view_cron.go  定时任务面板；
//   - view_tools.go 工具面板（内置工具 / MCP 服务器）；
//   - view_skills.go 技能面板；
//   - view_memory.go 记忆面板；
//   - view_capability_shared.go 能力面板共享组件（卡片/搜索/表单浮层）；
//   - view_page.go  统一页面骨架（页头/区块/卡片，720 栅格）；
//   - view_settings.go 设置页（模型/SMTP/工具开关）。
package frontend

import (
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/components/chat"
	shell "github.com/oneo-me/onevra/source/shells/sidebar"

	"desktop-agent/backend"
	"desktop-agent/backend/safego"
	"desktop-agent/backend/textutil"
)

// Backend 是 chatApp 依赖的全部后端端口，按领域分四组：对话/会话、
// 定时任务、能力（工具/MCP/技能/记忆）、运行时配置。backend.System
// 实现该接口；测试时可替换为任意实现。
// 接口定义在消费方；不拆成无独立消费者的子接口（分组用注释表达）。
type Backend interface {
	// ---- 对话与会话 ----
	Submit(input string) bool                      // 提交用户输入开始回合；忙时返回 false
	Cancel()                                       // 请求中断当前进行中的回合（幂等）
	LastAssistantText() string                     // 最近一条助手文本回复
	ContextUsage() backend.ContextUsage            // 上下文占用快照（token 估算 + 压缩状态）
	HistoryTurns() []backend.TurnSummary           // 跨重启持久化的回合摘要（恢复对话展示）
	ListSessions() []backend.SessionMeta           // 会话列表（按更新时间倒序）
	SessionID() string                             // 后端当前会话 ID（会话同步的权威来源）
	NewSession() string                            // 新建会话并切换（返回新会话 ID）
	SwitchSession(id string) bool                  // 切换会话（重置并加载目标会话历史）
	DeleteSession(id string) bool                  // 删除会话
	ListTodos() []backend.Todo                     // agent 计划快照（todo_write 写入，按会话隔离）
	SetOnEvent(fn func(backend.AgentEvent))        // 注册事件回调（唯一事件通道）
	SetPermissionAsker(fn backend.PermissionAsker) // 注册权限确认通道（未注册时后端安全拒绝）
	SetUserAsker(fn backend.UserAsker)             // 注册选择题询问通道（未注册时 ask_user 自动降级）

	// ---- 定时任务 ----
	ListCronJobs() []backend.CronJob                             // cron 任务快照
	CreateCronJob(spec backend.JobSpec) (backend.CronJob, error) // 创建定时任务
	UpdateCronJob(id string, spec backend.JobSpec) error         // 修改定时任务（保 ID；调度定义/内容）
	DeleteCronJob(id string) bool                                // 删除定时任务（不存在返回 false）
	CronRuns(jobID string) []backend.CronRunRecord               // 定时任务运行历史（新的在前；独立会话执行的落盘记录）
	CronRunning() map[string]bool                                // 正在执行的定时任务 ID 集合（运行态权威来源）
	RunCronNow(jobID string) bool                                // 手动触发一次定时任务（与到点触发同路径）
	PauseCronJob(id string, paused bool) bool                    // 停用/启用定时任务（落盘持久化）
	CancelCronRun(jobID string) bool                             // 取消任务正在执行中的运行

	// ---- 能力：工具 / MCP / 技能 / 记忆 ----
	ListTools() []backend.ToolInfo                      // 内置工具快照
	ListMCPServers() []backend.MCPServerStatus          // MCP 服务器状态快照
	ListSkills() []backend.SkillEntry                   // 技能快照
	ListMemories() []backend.MemoryEntry                // 记忆快照
	GetMemory(title string) (backend.MemoryEntry, bool) // 按标题读取单条记忆（编辑用）
	WriteMemory(title, body string) error               // 新建/覆盖记忆（同标题原地覆盖）
	DeleteMemory(title string) error                    // 按标题删除记忆
	GetSkill(name string) (backend.Skill, bool)         // 读取单个技能完整内容（编辑用）
	WriteSkill(srcName, content string) error           // 写入完整 SKILL.md（校验错误返回给 UI）
	ImportSkillZip(zipPath string) (string, error)      // 从 zip 导入技能（返回技能名）
	DeleteSkill(name string) error                      // 删除技能
	ConnectMCPServer(name string) string                // 连接一个 MCP 服务器（同步；返回结果/失败原因）
	DisconnectMCPServer(name string)                    // 断开一个 MCP 服务器连接（幂等）

	// ---- 运行时配置（全部持久化到 config.json）----
	Config() backend.ConfigInfo                                                                             // 配置快照
	ExportLogs() string                                                                                     // 导出日志文件夹为 zip
	SetActiveModel(name string) error                                                                       // 切换当前模型
	SaveModels(models []backend.ModelEntry, active string) error                                            // 整体替换模型列表
	SetSMTP(cfg backend.SMTPConfig) error                                                                   // 更新 SMTP 邮件通知配置
	TestSMTP(cfg backend.SMTPConfig, to string) error                                                       // 用给定配置发测试邮件（不落盘）
	SetWebSearch(cfg backend.WebSearchConfig) error                                                         // 更新联网搜索配置（web_search 工具后端/Key/结果数）
	SetToolEnabled(name string, enabled bool) error                                                         // 内置工具开关
	Permissions() backend.PermissionSettings                                                                // 工具审批配置快照（默认/越过工作区/按工具）
	SetPermissionMode(target, mode string) error                                                            // 更新审批模式（target=default/outside_workspace/工具名；工具名传空 mode = 跟随默认）
	SetSkillEnabled(name string, enabled bool) error                                                        // 技能开关
	SetSensitiveWordEnabled(enabled bool) error                                                             // 敏感词检测开关
	SetMCPServerEnabled(name string, enabled bool) error                                                    // MCP 服务器开关
	SetMCPToolEnabled(server, tool string, enabled bool) error                                              // 服务器内单个 MCP 工具开关
	AddMCPServer(name, transport, url, command string, args, env []string, headers map[string]string) error // 新增/更新 MCP 服务器
	RemoveMCPServer(name string) error                                                                      // 删除 MCP 服务器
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
	id       string
	prompt   string
	status   chat.Status
	tools    []toolCall
	group    chat.GroupState // 工具步骤组的展开状态
	errText  string
	final    string         // 已定稿回复（markdown；多轮工具调用可累积多段）
	stream   string         // 当前 LLM 输出的未定稿增量（重试/换轮即丢弃）
	streamID string         // stream 归属的 LLM 输出尝试 ID
	stopNote string         // 用户中断提示（中性文案，区别于错误）
	state    chat.TurnState // 回合折叠状态，每回合独立保留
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

// toolsPanelState：工具面板状态（子标签、MCP 连接态与新增服务器草稿）。
type toolsPanelState struct {
	tab        string          // 子标签："builtin"（内置工具）| "mcp"（MCP 服务器）
	connecting map[string]bool // 正在连接中的 MCP 服务器（key: 服务器名）

	// 新增 MCP 服务器表单草稿
	draftName      string
	draftCmd       string
	draftArgs      string // 空格分隔的参数（stdio）
	draftEnv       string // 环境变量（stdio）：每行一条 "KEY=VALUE"
	draftURL       string // 远程服务器 URL（sse/http）
	draftHeaders   string // 附加 HTTP 头（sse/http）：每行一条 "Key: Value"
	draftTransport string // 传输类型：stdio（默认）/ sse / http
	draftErr       string // 新增表单校验失败原因（成功后清空）
}

// settingsState：设置页草稿与回执状态（模型/连接与 SMTP 各一档）。
type settingsState struct {
	loaded                bool     // 草稿已从后端配置初始化（保存/重置后置 false 重建）
	draft                 cfgDraft // 模型列表编辑草稿（BaseURL/APIKey 每模型独立必填）
	status                string   // 保存/重置结果提示
	statusOK              bool     // true = 成功（强调色），false = 失败（危险色）
	diagPath              string   // 最近一次日志导出的文件路径（设置页展示）
	exporting             bool     // 日志导出进行中（按钮禁用与「导出中…」态）
	smtpDraft             backend.SMTPConfig
	smtpPortDraft         string // 端口输入框绑定值（保存时校验并转 int）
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
	perm                  backend.PermissionSettings // 工具审批配置快照（每 2 秒刷新；变化时重建下拉绑定）
	permSel               selectSet                  // 审批模式下拉绑定（key：default / outside_workspace / 工具名）
	permStatus            string                     // 审批模式保存回执
	permStatusOK          bool
	cfg                   *backend.ConfigInfo // 设置页配置快照缓存（避免每帧重建；保存/切模型后失效）
	open                  bool                // 设置弹窗是否打开（全局浮层）
}

// skillEditState：技能新建/编辑对话框状态。
// 用户直接编辑完整 SKILL.md（frontmatter + 正文），不分字段填写；
// 校验由后端做（严格 agentskills.io 规范），错误文案就地展示。
type skillEditState struct {
	open   bool
	isNew  bool   // true = 新建；false = 编辑已有
	name   string // 编辑已有时的原技能名（重命名时用它删旧目录）
	body   string // 完整 SKILL.md 内容（含 frontmatter）
	err    string // 校验错误/保存失败原因
	saving bool   // 后台保存进行中（防重复提交）
}

// memEditState：记忆新建/编辑对话框状态。
type memEditState struct {
	open   bool
	isNew  bool
	target string // 编辑已有时的目标标题（标题即标识，用于拦截过期的异步加载结果）
	title  string
	body   string
	err    string
	saving bool // 后台保存进行中（防重复提交）
}

// permDialogState：权限确认对话框状态（回合 goroutine 与主线程的交接点）。
type permDialogState struct {
	pending *backend.PermissionRequest      // 待确认的权限请求（nil = 无；回合 goroutine 经 askPermission 置位）
	open    bool                            // 对话框 open 状态（DialogBase 用）
	result  chan backend.PermissionDecision // 决策通道（asker 阻塞等待；按钮/Esc 结算）
}

// askUserDialogState：选择题对话框状态（回合 goroutine 与主线程的交接点）。
type askUserDialogState struct {
	pending *backend.UserQuestion   // 待作答的选择题（nil = 无）
	open    bool                    // 对话框 open 状态（DialogBase 用）
	result  chan backend.UserAnswer // 答复通道（按钮/Esc/Stop 结算）
}

// toggleState：工具/技能/MCP 开关图（applyStateSnapshots 统一重建；
// 帧内变化经 toggleSet.commit 即时提交后端）。
type toggleState struct {
	toolOn    toggleSet // 内置工具开关
	skillOn   toggleSet // 技能开关
	mcpOn     toggleSet // MCP 服务器开关
	mcpToolOn toggleSet // MCP 服务器内逐工具开关（key: 服务器|工具名）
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
	if p, ok := t.on[key]; ok && p != nil {
		return p
	}
	// 零值 toggleSet 的 on 为 nil：写入前必须初始化，否则赋值触发 panic。
	if t.on == nil {
		t.on = make(map[string]*bool)
	}
	v := def
	t.on[key] = &v
	return &v
}

// commit 检测开关相对已提交值的变化并提交，成功后更新 sent。
func (t *toggleSet) commit(key string, set func(bool)) {
	if p, ok := t.on[key]; ok && p != nil && *p != t.sent[key] {
		t.sent[key] = *p
		set(*p)
	}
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

// sessionState：会话状态 —— 会话列表、当前会话与历史抽屉（全部主线程
// 读写；sessionID 以后端 SessionID() 为权威来源，经快照通道对齐）。
type sessionState struct {
	sessions        []backend.SessionMeta // 会话列表（每 2 秒刷新，更新时间倒序）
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
	todos    []backend.Todo            // agent 计划快照（每 2 秒刷新）
	tools    []backend.ToolInfo        // 内置工具快照
	mcps     []backend.MCPServerStatus // MCP 服务器状态快照
	skills   []backend.SkillEntry      // 技能快照
	memories []backend.MemoryEntry     // 记忆快照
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
	snapshotSeq      atomic.Uint64 // 快照发起计数（事件/快照定序用）
	snapshotFetching atomic.Bool   // 单飞：上一轮后台拉取未结束时跳过本轮
	appliedSeq       uint64        // 已应用的最大序号（仅主线程读写）

	md           markdown.Options       // markdown 渲染选项（跨帧保留解析缓存）
	conv         chat.ConversationState // 对话滚动状态（回到底部/跟随）
	ctxUsage     backend.ContextUsage   // 上下文占用快照（每 2 秒刷新，压缩事件即时提示）
	todoExpanded bool                   // 对话页内嵌待办条是否展开（默认收起）
	importing    bool                   // 技能压缩包导入进行中（文件框+解包后台执行）

	entries     []convEntry // 对话流：回合与系统提示
	draft       string      // 输入框内容
	currentTurn *turnRecord // 当前活跃回合引用：回合结束才清空，失败/取消后收尾事件仍能归属
	nextTurn    int         // 回合 ID 分配器
	nextTool    int         // 工具调用 ID 分配器

	compactingNow bool // 压缩事件即时标志（不等 2 秒轮询也能显示「正在压缩」）

	session   sessionState       // 会话列表、当前会话与历史抽屉
	notice    noticeState        // 全局提示条
	model     modelState         // 模型选择器
	snapshots snapshotsState     // 后台数据快照（applyStateSnapshots 落地）
	confirm   confirmState       // 危险操作二次确认
	lists     listStates         // 各面板列表滚动与搜索过滤
	perm      permDialogState    // 权限确认对话框状态
	askUser   askUserDialogState // 选择题对话框状态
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
// panels 为空 = 全量重建（首次打开 / 用户点重置）；否则只重建指定面板，
// 保存一个面板时不能把其它面板尚未保存的编辑内容一起冲掉。
func (a *chatApp) initCfgDraft(cfg backend.ConfigInfo, panels ...string) {
	want := func(p string) bool {
		if len(panels) == 0 {
			return true
		}
		for _, x := range panels {
			if x == p {
				return true
			}
		}
		return false
	}
	if want("models") {
		a.initModelDraft(cfg)
	}
	if want("smtp") {
		a.settings.smtpDraft = cfg.SMTP
		a.settings.smtpPortDraft = fmt.Sprint(cfg.SMTP.Port)
	}
	if want("sensitiveWord") {
		a.settings.swDraft = cfg.SensitiveWordEnabled
	}
	if want("webSearch") {
		a.settings.webSearchDraft = cfg.WebSearch
		a.settings.webSearchResultsDraft = fmt.Sprint(cfg.WebSearch.MaxResults)
	}
	a.settings.loaded = true
}

// refreshCfgPanel 保存成功后只回显该面板的规范化值，保留其它面板的草稿。
func (a *chatApp) refreshCfgPanel(panel string) {
	cfg := a.backend.Config()
	a.settings.cfg = &cfg
	a.initCfgDraft(cfg, panel)
}

// initModelDraft 从配置快照重建模型列表草稿（initCfgDraft 的 models 面板）。
func (a *chatApp) initModelDraft(cfg backend.ConfigInfo) {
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
// 渲染与事件路径不再散落 nil 检查；生产 Run 与测试共用同一构造路径，
// 保证初始化防御只此一处。
func newChatApp(bk Backend) *chatApp {
	return &chatApp{
		backend: bk,
		nav:     "chat",
		// 代码块按行换行展示，不再需要横向滚动才能读全一行。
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
		toolPanel: toolsPanelState{
			tab:        "builtin",
			connecting: map[string]bool{},
		},
		toggles: toggleState{
			toolOn:    newToggleSet(map[string]*bool{}),
			skillOn:   newToggleSet(map[string]*bool{}),
			mcpOn:     newToggleSet(map[string]*bool{}),
			mcpToolOn: newToggleSet(map[string]*bool{}),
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
		// 未配置模型：启动直接打开设置弹窗补齐连接信息（OpenAI API 兼容格式）
		app.openSettings()
	}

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
		// 订阅回合事件：回合 goroutine → win.Update → 主线程状态
		bk.SetOnEvent(func(ev backend.AgentEvent) {
			app.win.Update(func() { app.handleEvent(ev) })
		})
		// 权限确认走 UI 弹窗：回合 goroutine 阻塞等待用户决策（见 askPermission）
		bk.SetPermissionAsker(app.askPermission)
		bk.SetUserAsker(app.askUserQuestion)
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
