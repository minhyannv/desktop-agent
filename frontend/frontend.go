package frontend

import (
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/components/chat"
	shell "github.com/oneo-me/onevra/source/shells/sidebar"

	"desktop-agent/backend"
)

// convEntry 是对话流中的一项：一个回合或一条系统提示。
type convEntry struct {
	turn   *turnRecord // 非 nil 时为回合
	system string      // 非 turn 时的系统提示文案
}

// subStepKind 是子代理进度步骤的稳定类型标识：状态收敛等逻辑一律比较 kind，
// 不比较翻译后的展示文案（英文界面下文案会变）。
const (
	subStepKindSub  = "sub"  // 子代理开始/汇总行
	subStepKindTurn = "turn" // 模型轮次
	subStepKindTool = "tool" // 子工具调用
)

// subStep 是子代理在 task 工具行内的一条进度（轮次/工具调用）。
// 事件即时追加，展开 task 行即可看到完整层级。
type subStep struct {
	id     string
	kind   string // 稳定类型标识（subStepKind*）
	action string // 展示文案（创建时按界面语言翻译）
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

// turnItem 是前端回合时间线的一项：用户输入、思考过程、助手中间答复、工具调用或系统提示。
// 工具项通过 toolIndex 指向 turnRecord.tools 中的稳定切片下标。
type turnItem struct {
	kind      string // user / assistant / thinking / tool / notice
	text      string
	toolIndex int
	collapsed bool // 思考过程块是否收起（默认展开，按块独立保存）
}

// turnSegmentState 保存一段工具组的折叠偏好；未手动操作时跟随回合运行态。
type turnSegmentState struct {
	chosen bool
	open   bool
}

// turnRecord 是一个用户请求对应的完整回合：有序时间线、工具步骤与最终回复。
type turnRecord struct {
	id                string
	items             []turnItem // 按实际发生/生效顺序排列的用户输入、思考、助手答复、工具与系统提示
	queued            []string   // 已接受但尚未写入时间线的补充输入（灰态排队中）
	status            chat.Status
	tools             []toolCall
	segStates         []turnSegmentState // 每段工具组独立的折叠状态
	errText           string
	final             string         // 已定稿回复（markdown；多轮工具调用可累积多段）
	stream            string         // 当前 LLM 输出的未定稿增量（重试/换轮即丢弃）
	reasoningStream   string         // 当前 LLM 输出的未定稿思考增量（重试/换轮即丢弃）
	streamID          string         // stream 归属的 LLM 输出尝试 ID（正文与思考共用）
	thinkingCollapsed bool           // 当前流式思考块的折叠状态（默认展开）
	stopNote          string         // 用户中断提示（中性文案，区别于错误）
	state             chat.TurnState // 最终回复区折叠状态，每回合独立保留
	files             []string       // 首次用户输入的图片附件原始路径（实时与历史恢复均填充，供展示与重试恢复）
}

// chatView 是单个会话的前端实时视图状态：每个会话各有一份，
// 后台事件按 SessionID 写入对应视图，切换会话只是切换当前展示的视图。
type chatView struct {
	sessionID     string
	entries       []convEntry             // 对话流：回合与系统提示
	currentTurn   *turnRecord             // 当前活跃回合引用
	handoffTurn   *turnRecord             // 排队消息“立即发送”的新回合
	nextTurn      int                     // 回合 ID 分配器
	nextTool      int                     // 工具调用 ID 分配器
	conv          conversationScrollState // 对话滚动状态
	ctxUsage      backend.ContextUsage    // 上下文占用快照
	ctxMeter      chat.MeterState         // 上下文占用环弹层开关
	todoExpanded  bool                    // 待办条是否展开
	todos         []backend.Todo          // 计划快照
	compactingNow bool                    // 压缩事件即时标志
	loaded        bool                    // 是否已经从后端加载过历史
}

// newChatView 构造一个空的会话视图。
func newChatView(id string) *chatView { return &chatView{sessionID: id} }

// workspaceState 是工作区管理弹窗与新建任务弹窗状态（全部主线程读写）。
type workspaceState struct {
	list           []backend.Workspace // 全部注册工作区
	collapsed      bool                // 侧栏工作区列表是否折叠
	collapsedTasks map[string]bool     // 各工作区下的任务列表是否折叠（工作区 ID → 折叠）
	busy           bool                // 后台增删进行中

	taskOpen    bool   // 新建任务弹窗是否打开
	taskWS      string // 新建任务所属工作区 ID
	taskIsolate bool   // 是否创建 worktree 隔离执行
	taskErr     string // 新建任务失败原因
	taskBusy    bool   // 创建任务进行中

	diffOpen      bool   // worktree 差异弹窗开关
	diffSessionID string // 查看差异的会话 ID
	diffTitle     string // 差异弹窗标题
	diffText      string // git status + diff 文本
	diffErr       string // 差异读取失败原因
	diffBusy      bool   // 差异/合并执行中
}

// cronPanelState：定时任务面板状态（任务快照、运行态、历史与新建/编辑草稿）。
type cronPanelState struct {
	jobs        []backend.CronJob
	runs        map[string][]backend.CronRunRecord // 运行历史缓存（jobID → 最新在前）
	running     map[string]bool                    // 运行中任务（后端快照与事件/点击即时更新，按服务端版本水印协调）
	expanded    map[string]bool                    // 运行历史展开态（jobID → 展开）
	runView     cronRunDialogState                 // 执行记录详情弹窗（展示单次运行的完整输出/错误）
	createOpen  bool                               // 新建弹窗开关
	draftExpr   string                             // 新建：cron 表达式或执行时刻
	draftPrompt string                             // 新建：触发内容
	draftOpts   cronKindDraft                      // 新建：任务类型草稿
	err         string                             // 创建失败原因（成功后清空）
	editOpen    bool                               // 编辑弹窗开关
	editID      string                             // 编辑中的任务 ID
	editDraft   *cronEditDraft                     // 编辑草稿（单弹窗，同一时刻仅编辑一个任务）
	editErr     string                             // 编辑错误（校验失败/保存失败不落盘）
}

// cronRunDialogState 是执行记录详情弹窗状态：记录打开状态、任务内容与单次运行记录。
type cronRunDialogState struct {
	open      bool
	jobPrompt string
	run       backend.CronRunRecord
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
	authType  string // 远程认证方式：none（默认）/ oauth
}

// mcpRuntime 是单个 MCP 服务器的运行时并发状态：连接中、请求代际与
// 快照采信下界集中持有，避免多张并行的 map 各自初始化与清理。
type mcpRuntime struct {
	connecting    bool             // 正在连接中
	connectSeq    requestSeq       // 最近一次连接请求代际：旧请求完成后不清理新请求状态
	toggleSeq     requestSeq       // 最近一次开关请求代际：旧请求完成后不回滚新状态
	togglePending bool             // 开关请求进行中（禁用重复切换，避免并发写配置）
	watermark     versionWatermark // 该服务器开关的服务端版本水印
}

// toolsPanelState：工具面板状态（子标签、MCP 运行时态与新增/编辑服务器草稿）。
type toolsPanelState struct {
	tab       string                 // 子标签："builtin"（内置工具）| "mcp"（MCP 服务器）
	mcp       map[string]*mcpRuntime // 每个 MCP 服务器的运行时状态（按需创建）
	addOpen   bool                   // 新增 MCP 服务器弹窗是否打开
	draft     mcpServerDraft         // 新增弹窗草稿（关闭弹窗后保留，便于续填）
	draftErr  string                 // 新增弹窗校验失败原因（成功后清空）
	editing   string                 // 正在编辑的 MCP 服务器名；空 = 无编辑目标
	editOpen  bool                   // 编辑 MCP 服务器弹窗是否打开（与 editing 同步置位/清理）
	editDraft mcpServerDraft         // 编辑弹窗草稿
	editErr   string                 // 编辑弹窗校验/保存失败原因（成功后清空）
}

// runtime 返回指定服务器的运行时状态（缺失时创建）。
func (p *toolsPanelState) runtime(name string) *mcpRuntime {
	if p.mcp == nil {
		p.mcp = make(map[string]*mcpRuntime)
	}
	rt := p.mcp[name]
	if rt == nil {
		rt = &mcpRuntime{}
		p.mcp[name] = rt
	}
	return rt
}

// mcpConnecting 报告指定服务器是否正在连接。
func (p *toolsPanelState) mcpConnecting(name string) bool {
	rt := p.mcp[name]
	return rt != nil && rt.connecting
}

// mcpTogglePending 报告指定服务器是否有开关请求进行中。
func (p *toolsPanelState) mcpTogglePending(name string) bool {
	rt := p.mcp[name]
	return rt != nil && rt.togglePending
}

// mcpSnapshotAllows 报告服务端版本为 version 的快照是否可覆盖指定服务器的开关值。
func (p *toolsPanelState) mcpSnapshotAllows(name string, version uint64) bool {
	rt := p.mcp[name]
	return rt == nil || (!rt.togglePending && rt.watermark.allows(version))
}

// settingsBaseline 记录各设置面板已保存/已初始化的草稿副本；修改草稿不会
// 影响基线，dirty 检测按字段逐面板比较。
type settingsBaseline struct {
	recorded      map[string]bool
	models        cfgDraft
	smtp          backend.SMTPConfig
	smtpPort      string
	sensitiveWord bool
	memory        bool
	webSearch     backend.WebSearchConfig
	webSearchMax  string
	timezone      string
	theme         string
	language      string
	hooks         []backend.ScriptHookConfig
	hookAdd       hookDraft
	hookEdit      hookDraft
}

// settingsState：设置页草稿与回执状态（模型/连接与 SMTP 各一档）。
type settingsState struct {
	// 普通弹窗状态：含未保存修改时关闭需二次确认，避免静默丢草稿。
	baseline              settingsBaseline     // 各设置面板已保存/已初始化草稿快照
	tab                   int                  // 设置弹窗当前分组：0 模型 / 1 工具与服务 / 2 安全与隐私 / 3 界面与偏好 / 4 系统与维护
	permSaving            bool                 // 审批模式下拉后台保存进行中
	modelSaving           bool                 // 模型配置后台保存进行中
	instantSaving         map[string]bool      // 即时偏好后台保存进行中（按 key 防重入）
	modelTest             map[uint64]string    // 模型连通性测试/拉取状态（稳定行 ID → 文本）
	modelFetch            map[uint64][]string  // 拉取到的模型列表（稳定行 ID → 模型 ID）
	modelRowSeq           uint64               // 模型行稳定 ID 递增序列（不随草稿重建归零）
	modelActions          requestGuard[uint64] // 每行异步请求代际：过期回包按 ID+代际丢弃
	themeDraft            string               // 主题草稿：system/light/dark
	languageDraft         string               // 界面语言草稿：zh/en
	uiStatus              string
	uiStatusOK            bool
	updateStatus          string
	updateStatusOK        bool
	updateInfo            *backend.UpdateInfo
	updateChecking        bool
	updateInstalling      bool
	backupStatus          string
	backupStatusOK        bool
	backupBusy            bool
	loaded                bool     // 草稿已从后端配置初始化（保存后按面板重建）
	draft                 cfgDraft // 模型列表编辑草稿（BaseURL/APIKey 每模型独立必填）
	status                string   // 保存结果提示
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
	perm                  backend.PermissionSettings // 工具审批配置快照（按需刷新；变化时重建下拉绑定）
	permSel               selectSet                  // 审批模式下拉绑定（key：default / outside_workspace / 工具名）
	permStatus            string                     // 审批模式保存回执
	permStatusOK          bool
	permCustomOpen        bool                // 按工具定制折叠区是否展开（默认只展示全局审批）
	modelAdvanced         map[uint64]bool     // 模型高级参数折叠状态（稳定行 ID → 是否展开）
	providerAdvanced      map[string]bool     // Provider 高级连接折叠状态（Provider id → 是否展开）
	newProviderKind       string              // 「添加 Provider」下拉当前选中的模板
	cfg                   *backend.ConfigInfo // 设置页配置快照缓存（避免每帧重建；保存/切模型后失效）
	open                  bool                // 设置弹窗是否打开（全局浮层）
}

// skillEditState：技能/命令新建/编辑对话框状态。
// 用户直接编辑完整 SKILL.md（frontmatter + 正文），不分字段填写；
// 校验由后端做（严格 agentskills.io 规范），错误文案就地展示。
type skillEditState struct {
	open       bool
	isNew      bool       // true = 新建；false = 编辑已有
	name       string     // 编辑已有时的原技能名（重命名时用它删旧目录）
	body       string     // 完整 SKILL.md 内容（含 frontmatter）
	err        string     // 校验错误/保存失败原因
	loading    bool       // 正在读取既有内容（读取完成前禁用保存，避免覆盖/为空）
	loadFailed bool       // 读取失败：关闭重开可重试
	saving     bool       // 后台保存进行中（防重复提交）
	gen        requestSeq // 对话框会话代际：过期异步回调不得改写新打开的编辑状态
}

// memoryState：记忆设定（MEMORY.md）页面状态，与 soulState 对称。
type memoryState struct {
	loaded  bool   // 是否已从后端载入当前保存内容
	content string // 最近一次同步到的已保存内容
	draft   string // 页面编辑草稿
	saving  bool   // 后台保存进行中（防重复提交）
}

// soulState：人格设定（SOUL.md）页面状态。
type soulState struct {
	loaded  bool   // 是否已从后端载入当前保存内容
	content string // 最近一次同步到的已保存内容
	draft   string // 页面编辑草稿
	saving  bool   // 后台保存进行中（防重复提交）
}

// subagentChoice 是子代理对话框中的一个可勾选项（工具 / MCP 服务器）。
// Configured 为 false 表示保存过的引用已失效（对应资源已删除或未配置），界面标注「未配置」。
type subagentChoice struct {
	Name       string
	On         bool
	Configured bool
	Disabled   bool // 全局已停用但子代理仍选中：只读展示，不能重新勾选
}

// subagentEditState：自定义子代理新建/编辑对话框状态。
type subagentEditState struct {
	open         bool
	isNew        bool
	isDefault    bool // 编辑内置默认子代理：名称固定 default，不提供删除
	originalName string
	name         string
	description  string
	model        string
	maxTurns     string           // 轮次上限（文本输入，留空使用默认值）
	tools        []subagentChoice // 可用工具候选项（内置工具）
	mcpServers   []subagentChoice // MCP 服务器候选项
	skills       []subagentChoice // 可用技能候选项
	choiceSig    string           // 构建候选项时的快照签名，快照变化时重建并保留勾选
	prompt       string
	err          string
	saving       bool
	gen          requestSeq
	saveSeq      requestSeq
}

// marketAddState：添加插件市场对话框状态。
type marketAddState struct {
	open   bool
	source string
	err    string
}

// pendingPermission 是一次阻塞在用户决策上的权限请求（按会话归属）。
type pendingPermission struct {
	req    backend.PermissionRequest
	result chan backend.PermissionDecision
}

// pendingAsk 是一次阻塞在用户作答上的模型提问（按会话归属）。
type pendingAsk struct {
	q      backend.UserQuestion
	result chan backend.UserAnswer
	draft  string // 自由文本输入框的持久草稿
	focus  uint64 // FocusBind 目标值；每次打开递增以请求输入框聚焦
}

// permDialogState：当前会话权限确认对话框的 open 状态（DialogBase 用）。
type permDialogState struct {
	open bool
}

// askUserDialogState：当前会话提问对话框的 open 状态（DialogBase 用）。
type askUserDialogState struct {
	open bool
}

// sessionDraft 是单个会话尚未发送的输入区草稿：切会话时保留并恢复。
type sessionDraft struct {
	text  string
	files []string
}

// sessionState：会话状态 —— 会话列表、当前选中的会话与按会话草稿（全部主线程
// 读写；sessionID 是前端当前查看的会话，后端并行执行不依赖它）。
type sessionState struct {
	sessions  []backend.SessionMeta   // 会话列表（按需刷新，更新时间倒序）
	drafts    map[string]sessionDraft // 按会话保存未发送草稿与附件
	sessionID string                  // 当前查看的会话 ID
	running   map[string]bool         // 运行中会话（事件与提交即时更新）
	unread    map[string]bool         // 后台会话完成后的未读提示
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
	models        []backend.ModelEntry // 全部可切换模型（配置变更时从 Config() 同步）
	defaultModel  string               // 全局默认模型名（设置页「默认模型」，新会话使用）
	activeModel   string               // 当前会话生效模型名（输入框左下角选择器显示）
	subagentModel string               // 默认子代理模型（子代理页默认子代理配置）
	modelPicker   chat.PickerState     // 模型选择器 popover 状态（跨帧保留）
}

// snapshotsState：后台数据快照的落地字段（applyStateSnapshots 在主线程
// 写入，各面板渲染只读）。列表滚动与搜索过滤在 lists，开关图在 toggles。
type snapshotsState struct {
	modelHealth     []backend.ModelHealthInfo  // 模型健康状态
	userCommands    []backend.UserCommandInfo  // 用户自定义斜杠命令
	tools           []backend.ToolInfo         // 内置工具快照
	mcps            []backend.MCPServerStatus  // MCP 服务器状态快照
	skills          []backend.SkillEntry       // 技能快照
	memoryEnabled   bool                       // 记忆功能总开关状态（记忆页停用提示）
	plugins         []backend.PluginInfo       // 已安装插件快照（插件页）
	marketplaces    []backend.MarketplaceInfo  // 插件市场快照（插件页）
	slashCommands   []backend.SlashCommandInfo // 用户自定义斜杠命令（对话页提示）
	subagents       []backend.SubagentDef      // 用户自定义具名子代理定义（子代理页）
	defaultSubagent backend.SubagentDef        // 内置默认子代理配置快照（子代理页）
	subagentTools   []string                   // 子代理可用的内置工具名快照（后端注册表为准，子代理页）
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
	toolList       components.ListState // 工具列表状态
	mcpList        components.ListState // MCP 服务器列表状态（可滚动 + 虚拟化）
	subagentList   components.ListState // 子代理列表状态
	subagentSearch string               // 子代理页搜索词
	skillList      components.ListState // 技能列表状态
	pluginList     components.ListState // 插件列表状态
	commandList    components.ListState // 指令列表状态
	skillSearch    string               // 技能页搜索词（按名称/描述过滤）
	toolSearch     string               // 工具页内置工具搜索词（按名称/描述过滤）
	mcpSearch      string               // 工具页 MCP 服务器搜索词（按名称/地址/工具过滤）
	pluginSearch   string               // 插件页搜索词（按名称/市场/版本/描述/技能过滤）
	marketSearch   string               // 插件市场页搜索词（按市场/插件名称/描述过滤）
	pluginTab      string               // 插件页子标签："installed"（已安装）| "market"（插件市场）
}

// chatApp 持有 UI 的全部状态，只在主线程（视图构建 / win.Update 回调）读写。
// 面板与浮层状态按子结构分组，顶层只留对话核心与快照/事件运行必需字段。
// 回合事件从回合 goroutine 经 win.Update 回到主线程；全部 map 在 newChatApp 初始化。
type chatApp struct {
	backend Backend
	win     *mygo.Window
	sh      *shell.Shell
	log     *slog.Logger // 未注入时回退进程默认日志器

	pendingFiles []string       // 待随下一条消息提交的本地附件路径
	submitting   bool           // 带图片附件的后台读图/编码提交进行中（防连点重复提交）
	commandEdit  skillEditState // 用户斜杠命令编辑器状态
	soul         soulState      // 人格设定（SOUL.md）页面状态

	nav string // 当前选中的面板："chat" | "cron" | "tools" | "skills" | "subagents" | "plugins" | "soul" | "memory" | "commands" | "settings"
	// 已应用快照的最大服务端版本号：服务端版本更小的旧快照直接丢弃（采信与并发关系由服务端版本表达）。
	appliedVersion   uint64
	snapshotFetching atomic.Bool // 单飞：上一轮后台拉取未结束时跳过本轮
	snapshotRerun    atomic.Bool // 拉取进行中收到新请求：完成后立即补拉一轮

	md           markdown.Options     // markdown 渲染选项（跨帧保留解析缓存）
	chat         *chatView            // 当前查看会话的视图（事件处理期间临时指向目标会话）
	chats        map[string]*chatView // 全部会话的前端实时视图（按会话 ID）
	importing    bool                 // 技能压缩包导入进行中（文件框+解包后台执行）
	pluginBusy   bool                 // 插件/市场操作进行中（防重复提交）
	pluginErrors map[string]string    // 插件/市场条目操作失败信息（按条目 key 展示在卡片内）

	draft string // 当前会话输入框内容

	session      sessionState                  // 会话列表、当前查看会话与历史抽屉
	workspace    workspaceState                // 工作区列表与管理/新建任务弹窗
	notice       noticeState                   // 全局提示条
	model        modelState                    // 模型选择器
	snapshots    snapshotsState                // 后台数据快照（applyStateSnapshots 落地）
	confirm      confirmState                  // 危险操作二次确认
	lists        listStates                    // 各面板列表滚动与搜索过滤
	perm         permDialogState               // 当前会话权限确认对话框 open 状态
	askUser      askUserDialogState            // 当前会话提问对话框 open 状态
	permPending  map[string]*pendingPermission // 按会话待确认权限请求
	askPending   map[string]*pendingAsk        // 按会话待作答题问
	cron         cronPanelState
	toolPanel    toolsPanelState
	settings     settingsState
	skillEdit    skillEditState
	memory       memoryState
	subagentEdit subagentEditState
	marketAdd    marketAddState
	subagentBusy bool
	// 各领域乐观变更的服务端版本水印（主线程读写）：版本不足的快照不覆盖本地乐观态。
	domains domainVersions
	toggles toggleState
	desktop desktopState    // 托盘、全局快捷键、快速提问窗口与通知
	quick   quickInputState // 快速提问草稿与焦点状态
}

// newChatApp 构造带完整初始状态的 chatApp：全部 map 在此统一初始化，
// 渲染与事件路径无需 nil 检查；生产 Run 与测试共用该构造路径。
func newChatApp(bk Backend, loggers ...*slog.Logger) *chatApp {
	app := &chatApp{
		backend:      bk,
		nav:          "chat",
		pluginErrors: map[string]string{},
		chats:        map[string]*chatView{},
		permPending:  map[string]*pendingPermission{},
		askPending:   map[string]*pendingAsk{},
		// 代码块按行换行展示，无需横向滚动即可读全一行。
		md: markdown.Options{WrapCode: true},
		cron: cronPanelState{
			running:   map[string]bool{},
			runs:      map[string][]backend.CronRunRecord{},
			expanded:  map[string]bool{},
			draftOpts: defaultCronKindDraft(),
		},
		session: sessionState{
			drafts:  map[string]sessionDraft{},
			running: map[string]bool{},
			unread:  map[string]bool{},
		},
		toolPanel: toolsPanelState{
			tab:   "builtin",
			mcp:   map[string]*mcpRuntime{},
			draft: mcpServerDraft{transport: "stdio", authType: backend.MCPAuthNone},
		},
		settings: settingsState{
			tab:              0, // 默认打开「模型」分组
			modelTest:        map[uint64]string{},
			modelFetch:       map[uint64][]string{},
			modelAdvanced:    map[uint64]bool{},
			providerAdvanced: map[string]bool{},
		},
		toggles: toggleState{
			toolOn:    newToggleSet(map[string]*bool{}),
			skillOn:   newToggleSet(map[string]*bool{}),
			mcpOn:     newToggleSet(map[string]*bool{}),
			mcpToolOn: newToggleSet(map[string]*bool{}),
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
	app.chat = newChatView("")
	return app
}

// Run 启动原生 UI 主循环，阻塞直到窗口关闭。
// 窗口骨架由 onevra 的 sidebar.Shell 提供（Mica 材质、可折叠侧栏、主题）。
func Run(bk Backend) error {
	app := newChatApp(bk)
	cfg := bk.Config()
	applyThemeSource(cfg.Theme)
	setUILang(cfg.Language)
	app.model.models, app.model.defaultModel = cfg.Models, cfg.ActiveModel
	app.model.subagentModel = cfg.SubagentModel
	app.model.activeModel = cfg.ActiveModel
	app.initFromBackend()

	// 二实例启动转交到此进程：唤起主窗口（即使已隐藏到托盘）。
	mygo.App.OnSecondInstance(func([]string, string) { app.handleSecondInstance() })

	mygo.App.WhenReady(func() {
		app.sh = shell.NewShell(shell.ShellOptions{
			Title:        "Desktop Agent",
			Width:        1080,
			Height:       740,
			StateKey:     "desktop-agent-main",
			LeftWidth:    260,
			LeftMinWidth: 220,
			Left:         app.leftNav,
			Content:      app.view,
			Theme:        contentTheme,
		})
		app.win = app.sh.Window()
		// 订阅回合事件：回合 goroutine → win.Update → 主线程状态。
		bk.SetOnEvent(func(ev backend.AgentEvent) {
			app.win.Update(func() { app.handleEvent(ev) })
		})
		// 权限确认走 UI 弹窗：回合 goroutine 阻塞等待用户决策（见 askPermission）。
		bk.SetPermissionAsker(app.askPermission)
		bk.SetUserAsker(app.askUserQuestion)
		// MCP OAuth 授权在后台连接 goroutine 中请求打开系统浏览器；
		// mygo 内部会切回主线程执行，可在任意 goroutine 调用。
		bk.SetURLOpener(func(url string) {
			if err := mygo.Shell.OpenExternal(url); err != nil {
				app.logger().Warn("mcp.oauth: failed to open external browser", "error", err)
			}
		})
		app.setupDesktopIntegration()
		app.pollSnapshotsAsync() // 启动拉一次首屏快照
	})
	return mygo.App.Run()
}

// setNav 切换面板并立即按新页面拉一次快照，避免切页后内容滞后。只在 UI 主线程调用。
func (a *chatApp) setNav(id string) {
	a.nav = id
	a.pollSnapshotsAsync()
}

// syncConfigNow 配置变更后立即同步模型列表与选中项，并用一次带新序号的
// 补拉压过在途的旧快照（否则刚切换的那一下可能被旧值闪回）。
// 仅在 UI 主线程调用；窗口未就绪时跳过补拉，同步部分仍然生效。
func (a *chatApp) syncConfigNow() {
	cfg := a.backend.Config()
	setUILang(cfg.Language) // 跟随配置中的界面语言（zh/en）；syncConfigNow 也覆盖语言切换后的同步
	a.model.models, a.model.defaultModel = cfg.Models, cfg.ActiveModel
	a.model.subagentModel = cfg.SubagentModel
	a.applySessionModel(cfg.ActiveModel)
	a.settings.cfg = nil // 设置页快照缓存失效（「当前模型」行要反映新值）
	a.refreshSessionUsage(a.session.sessionID)
	a.pollSnapshotsAsync()
}

// currentNav 返回当前面板（只在 UI 主线程调用）。
func (a *chatApp) currentNav() string {
	if a.nav == "" {
		return "chat"
	}
	return a.nav
}
