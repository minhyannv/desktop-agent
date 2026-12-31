package backend

import (
	"time"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/config"
	"desktop-agent/backend/cron"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/mcp"
	"desktop-agent/backend/plan"
	"desktop-agent/backend/plugin"
	"desktop-agent/backend/session"
	"desktop-agent/backend/skill"
	"desktop-agent/backend/tools"
	"desktop-agent/backend/updatecheck"
	"desktop-agent/backend/usage"
	"desktop-agent/backend/usercommand"
)

// 本文件是门面暴露的全部视图类型与协议常量。
// 字段形状与领域类型完全一致的直接别名复用，避免维护镜像字段；
// 仅形状确有差异的（CronJob/JobSpec 的指针与枚举类型、AgentEvent 的 Kind
// 字符串化、门面组装的 ConfigInfo/PermissionSettings）保留本地定义。

// ContextUsage 是一次上下文占用的只读快照。
type ContextUsage = agent.ContextUsage

// Todo 是计划面板展示的一条待办。
type Todo = plan.Todo

// TurnStep 是回合内一次工具调用的持久化摘要（重启后恢复工具卡）。
type TurnStep = session.TurnStep

// TurnItem 是回合时间线中的一项（用户输入/助手中间答复/工具步骤/系统提示）。
type TurnItem = session.TurnItem

const (
	TurnItemKindUser      = session.TurnItemKindUser
	TurnItemKindAssistant = session.TurnItemKindAssistant
	TurnItemKindTool      = session.TurnItemKindTool
	TurnItemKindNotice    = session.TurnItemKindNotice
)

// TurnSummary 是一个已完成回合的持久化摘要（UI 重启恢复对话展示）。
type TurnSummary = session.TurnSummary

// SessionMeta 是会话索引中的一项：ID、标题与最后更新时间。
type SessionMeta = session.SessionMeta

// SessionSearchHit 是会话全文搜索命中。
type SessionSearchHit = session.SearchHit

// UsageSnapshot / UsageBucket 是 token 用量统计快照。
type UsageSnapshot = usage.Snapshot
type UsageBucket = usage.Bucket

// UserCommand / UserCommandInfo 是用户自定义斜杠命令。
type UserCommand = usercommand.Command
type UserCommandInfo = usercommand.Info

// UpdateInfo 是更新检查结果。
type UpdateInfo = updatecheck.Info

// ModelHealthInfo 是模型运行时健康状态快照。
type ModelHealthInfo = config.ModelHealthInfo

// ToolInfo 是工具的只读快照（UI 展示用）。
type ToolInfo = tools.ToolInfo

// MCPServerStatus 是一个 MCP 服务器的状态快照（UI 展示用）。
type MCPServerStatus = mcp.MCPServerStatus

// MCPServerConfig 是一个 MCP 服务器的完整持久化配置（编辑表单回填用）。
type MCPServerConfig = config.MCPServerConfig

// SkillEntry 是技能的只读快照（UI 展示用，不含完整内容）。
type SkillEntry = skill.SkillEntry

// Skill 对应一个技能的元数据和内容。
type Skill = skill.Skill

// PluginInfo 是一个已安装插件（含加载错误）的只读快照（插件页展示用）。
type PluginInfo = plugin.Info

// PluginConfigInfo 是插件 userConfig 表单快照（字段声明 + 当前值 + 缺失必填项）。
type PluginConfigInfo = plugin.ConfigInfo

// PluginConfigField 是插件 userConfig 的一项字段声明。
type PluginConfigField = plugin.UserConfigField

// SlashCommandInfo 是插件提供的斜杠命令快照。
type SlashCommandInfo = plugin.SlashCommandInfo

// SubagentDef 是用户自定义具名子代理定义（前端配置页读写）。
type SubagentDef = config.SubagentDef

// MarketplaceInfo 是已添加插件市场的只读快照。
type MarketplaceInfo = plugin.MarketplaceInfo

// MarketplacePluginInfo 是市场清单中一个插件的摘要。
type MarketplacePluginInfo = plugin.MarketplacePluginInfo

// OfficialMarketplaceSource 是官方插件市场的 GitHub 仓库（owner/repo）。
const OfficialMarketplaceSource = plugin.OfficialMarketplaceSource

// MCP 认证方式（与 config 包常量保持一致，供前端表单使用）。
const (
	MCPAuthNone  = config.MCPAuthNone
	MCPAuthOAuth = config.MCPAuthOAuth
)

const (
	DefaultSubagentName        = config.DefaultSubagentName
	DefaultSubagentDescription = config.DefaultSubagentDescription
	DefaultSubagentPrompt      = config.DefaultSubagentPrompt
	DefaultSubagentMaxTurns    = config.DefaultSubagentMaxTurns
	MaxSubagentMaxTurns        = config.MaxSubagentMaxTurns
)

// DefaultSubagentTools 返回内置默认子代理的默认工具集副本（全部可开内置工具）。
func DefaultSubagentTools() []string { return config.DefaultSubagentTools() }

// SMTPConfig 是 send_email 工具使用的 SMTP 发信配置（设置页编辑用）。
type SMTPConfig = config.SMTPConfig

// WebSearchConfig 是联网搜索配置（设置页编辑用）。
type WebSearchConfig = config.WebSearchConfig

// ModelEntry 是设置页展示 / 编辑的一条模型配置。
// BaseURL / APIKey 必填：每个模型独占自己的连接参数。
type ModelEntry = config.ModelConfig

// CronRunRecord 单次定时任务运行记录。
type CronRunRecord = cron.CronRunRecord

// PermissionRequest 是一次需要用户决策的权限确认请求。
type PermissionRequest = hooks.PermissionRequest

// ScriptHookConfig 是一条用户脚本 hook 配置（事件/命令/参数/超时）。
type ScriptHookConfig = hooks.ScriptHookConfig

// 脚本 hook 的失败策略取值与超时上下限（设置页选项与校验复用后端常量）。
const (
	ScriptHookFailureBlock          = hooks.ScriptFailureBlock
	ScriptHookFailureAllow          = hooks.ScriptFailureAllow
	ScriptHookDefaultTimeoutSeconds = hooks.DefaultScriptTimeoutSeconds
	ScriptHookMaxTimeoutSeconds     = hooks.MaxScriptTimeoutSeconds
)

// PermissionDecision 是权限确认的显式决策语义（允许一次 / 本会话允许；拒绝为默认）。
type PermissionDecision = hooks.PermissionDecision

// PermissionAsker 是 UI 注入的权限询问通道。
type PermissionAsker = hooks.PermissionAsker

// UserQuestion 是模型向用户征询的一次提问（选项可为空；用户始终可自由输入）。
type UserQuestion = hooks.UserQuestion

// UserAnswer 是一次提问的答复；Choice/Text 互斥，Cancelled 表示关闭或中断。
type UserAnswer = hooks.UserAnswer

// UserAsker 是 UI 注入的提问通道；由回合 goroutine 阻塞调用，
// ctx 取消（Stop / Shutdown）时必须立即返回。
type UserAsker = hooks.UserAsker

// AgentEvent 是前后端交互的统一事件协议。
type AgentEvent struct {
	Kind     string // 事件类型（Event* 常量）
	Tool     string // 相关工具/对象名
	Text     string // 人类可读描述
	Detail   string // 补充细节
	Status   string // 状态标记
	StreamID string // 流式输出标识
	RunID    string // 子代理运行标识
	CallID   string // 工具调用 ID（并行调用配对）
	Version  uint64 // 事件发出时的后端单调状态版本（供前端对齐事件与快照新旧）
}

const (
	EventTurnStart       = string(agent.EventTurnStart)
	EventTurnInput       = string(agent.EventTurnInput)
	EventToolStart       = string(agent.EventToolStart)
	EventToolEnd         = string(agent.EventToolEnd)
	EventError           = string(agent.EventError)
	EventTurnEnd         = string(agent.EventTurnEnd)
	EventCronFire        = string(agent.EventCronFire)
	EventCronEnd         = string(agent.EventCronEnd)
	EventCompactStart    = string(agent.EventCompactStart)
	EventCompactEnd      = string(agent.EventCompactEnd)
	EventTextDelta       = string(agent.EventTextDelta)
	EventTextCommit      = string(agent.EventTextCommit)
	EventReasoningDelta  = string(agent.EventReasoningDelta)
	EventReasoningCommit = string(agent.EventReasoningCommit)
	EventTurnCancel      = string(agent.EventTurnCancel)
	EventSubStart        = string(agent.EventSubStart)
	EventSubTurn         = string(agent.EventSubTurn)
	EventSubToolStart    = string(agent.EventSubToolStart)
	EventSubToolEnd      = string(agent.EventSubToolEnd)
	EventSubEnd          = string(agent.EventSubEnd)
)

const (
	PermissionDeny         = hooks.PermissionDeny // 拒绝（未接入 UI 时的安全默认）
	PermissionAllowOnce    = hooks.PermissionAllowOnce
	PermissionAllowSession = hooks.PermissionAllowSession
)

// 工具审批模式（与 config.json 的 permissions 段取值一致）。
const (
	PermissionModeAsk     = config.PermissionAsk     // 每次审批
	PermissionModeSession = config.PermissionSession // 本会话审批一次
	PermissionModeAllow   = config.PermissionAllow   // 无需审批
)

// 审批配置的全局对象键（SetPermissionMode 的 target 取值；其余 target 为工具名）。
const (
	PermissionTargetDefault          = config.PermissionTargetDefault
	PermissionTargetOutsideWorkspace = config.PermissionTargetOutsideWorkspace
)

// PermissionSettings 是工具审批配置快照（设置页权限面板用）。
type PermissionSettings struct {
	Default          string            // 默认审批模式
	OutsideWorkspace string            // 越过工作区的审批模式
	Tools            map[string]string // 显式配置了审批模式的工具（未列出的跟随默认）
	ToolNames        []string          // 可单独配置审批的工具名（内置 + 工具池内的 MCP 工具，排序）
}

// CronJob 定时任务视图。
type CronJob struct {
	ID       string
	Kind     string    // once | recurring
	Cron     string    // 周期任务的 cron 表达式
	OnceAt   time.Time // 一次性任务的绝对执行时刻
	Prompt   string
	Model    string // 可选：任务指定模型（空=跟随当前模型）
	State    string // active | paused | completed | missed
	LastRun  time.Time
	RunCount int
	NextRun  time.Time
}

// 定时任务调度类型与生命周期状态（供 UI 判定）。
const (
	CronKindOnce      = string(cron.KindOnce)
	CronKindRecurring = string(cron.KindRecurring)

	CronStateActive    = string(cron.StateActive)
	CronStatePaused    = string(cron.StatePaused)
	CronStateCompleted = string(cron.StateCompleted)
	CronStateMissed    = string(cron.StateMissed)

	CronStatusCompleted = cron.CronStatusCompleted
)

// JobSpec 是创建/编辑定时任务的输入。
type JobSpec struct {
	Kind   string    // once | recurring
	Cron   string    // Kind=recurring 时的 cron 表达式
	OnceAt time.Time // Kind=once 时的绝对执行时刻
	Prompt string
	Model  string // 可选：任务指定模型（空=跟随当前模型）
}

// ParseSkillMD 解析 SKILL.md，返回技能视图（指令正文在 Instructions 字段）。
func ParseSkillMD(content []byte) (Skill, error) {
	fm, body, err := skill.ParseSKILLMD(content)
	if err != nil {
		return Skill{}, err
	}
	return Skill{
		Frontmatter:  *fm,
		Content:      string(content),
		Instructions: body,
	}, nil
}

// ConfigInfo 是 UI 设置页与输入框模型选择器共用的配置快照。
type ConfigInfo struct {
	Models               []ModelEntry // 全部可切换模型
	ActiveModel          string       // 当前选中模型名
	Version              string       // 应用版本（构建时注入，缺省 dev）
	GoVersion            string       // Go 运行时版本
	WorkDir              string
	ConfigPath           string          // 配置文件路径
	SensitiveWordPath    string          // 自定义敏感词库路径（真实绝对路径）
	SMTP                 SMTPConfig      // send_email 工具使用的 SMTP 配置（密码原样回显供设置页编辑，界面掩码显示）
	SensitiveWordEnabled bool            // 敏感词检测开关（用户输入命中即拦截）
	MemoryEnabled        bool            // 记忆功能总开关（关闭后读写与自动注入全部停用）
	WebSearch            WebSearchConfig // 联网搜索配置（web_search 工具后端/Key/结果数）
	Timezone             string          // 时区配置（空 = 跟随系统本地时区）
	TimezoneOptions      []string        // 常用 IANA 时区选项（不含「跟随系统」）
	// LoadDegraded 表示启动加载配置时读取/解析失败：当前展示的是默认配置，
	// 所有保存被阻止。UI 顶部提示用户修复原文件后重启，避免误以为设置已生效。
	LoadDegraded   bool
	DegradedReason string
	Theme          string   // 界面主题：system/light/dark
	Language       string   // 界面语言：zh/en
	UpdateSource   string   // 更新检查源地址
	KeychainKind   string   // 模型密钥存储类型：system / file
	UtilityModel   string   // 辅助/压缩模型（空=当前模型）
	SubagentModel  string   // 默认子代理模型（空=当前模型）
	FallbackModels []string // 失败回退模型链
	SessionModel   string   // 当前会话生效模型（含会话覆盖）
}
