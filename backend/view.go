package backend

import (
	"context"
	"time"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/skill"
)

// 本文件定义 UI 门面的视图类型。frontend 只依赖 backend 包，
// 不直接引用领域包（agent/cron/mcp/...）的内部结构；
// 领域的演进通过本文件的显式转换对 UI 屏蔽。

// ContextUsage 是一次上下文占用的只读快照。
// 直接复用领域类型，避免在每个字段上维护一份镜像结构。
type ContextUsage = agent.ContextUsage

// Todo 是计划面板展示的一条待办。
type Todo struct {
	Content string
	Status  string
}

// TurnStep 是回合内一次工具调用的持久化摘要（重启后恢复工具卡）。
type TurnStep struct {
	Action string
	Detail string
	Output string
	Status string
}

// TurnSummary 是一个已完成回合的持久化摘要（UI 重启恢复对话展示）。
type TurnSummary struct {
	Prompt  string
	Final   string
	Result  string
	Error   string
	Steps   []TurnStep
	Notices []string
	Todos   []Todo
}

// SessionMeta 是会话索引中的一项：ID、标题与最后更新时间。
type SessionMeta struct {
	ID        string
	Title     string
	UpdatedAt int64
}

// AgentEvent 是前后端交互的统一事件协议。
type AgentEvent struct {
	Kind     string // 事件类型（Event* 常量）
	Tool     string // 相关工具/对象名
	Text     string // 人类可读描述
	Detail   string // 补充细节
	Status   string // 状态标记
	StreamID string // 流式输出标识
	RunID    string // 子代理运行标识
}

const (
	EventTurnStart    = "turn_start"
	EventToolStart    = "tool_start"
	EventToolEnd      = "tool_end"
	EventError        = "error"
	EventTurnEnd      = "turn_end"
	EventCronFire     = "cron_fire"
	EventCronEnd      = "cron_end"
	EventCompactStart = "compact_start"
	EventCompactEnd   = "compact_end"
	EventMemoryStart  = "memory_start"
	EventMemoryEnd    = "memory_end"
	EventTextDelta    = "text_delta"
	EventTextCommit   = "text_commit"
	EventTurnCancel   = "turn_cancel"
	EventSubStart     = "sub_start"
	EventSubTurn      = "sub_turn"
	EventSubToolStart = "sub_tool_start"
	EventSubToolEnd   = "sub_tool_end"
	EventSubEnd       = "sub_end"
)

// PermissionRequest 是一次需要用户决策的权限确认请求。
type PermissionRequest struct {
	Tool           string
	Reason         string
	Scope          string
	Input          map[string]any
	Ctx            context.Context
	SessionAllowed bool // 是否提供「本会话允许」选项（仅会话级审批的闸门存在时为 true）
}

// PermissionDecision 是权限确认的显式决策语义（允许一次 / 本会话允许；拒绝为默认）。
type PermissionDecision uint8

const (
	PermissionDeny         PermissionDecision = iota // 拒绝（未接入 UI 时的安全默认）
	PermissionAllowOnce                              // 仅允许本次调用
	PermissionAllowSession                           // 本会话内同一审批对象不再询问
)

// Allowed 报告决策是否放行本次调用。
func (d PermissionDecision) Allowed() bool { return d >= PermissionAllowOnce }

// PermissionAsker 是 UI 注入的权限询问通道。
type PermissionAsker func(ctx context.Context, req PermissionRequest) PermissionDecision

// UserQuestion 是模型向用户征询的一次选择题（2~4 个选项，无自由文本）。
type UserQuestion struct {
	Question string
	Options  []string
}

// UserAnswer 是选择题的答复；Cancelled 表示用户关闭弹窗或回合被中断。
type UserAnswer struct {
	Choice    string
	Cancelled bool
}

// UserAsker 是 UI 注入的选择题询问通道；由回合 goroutine 阻塞调用，
// ctx 取消（Stop / Shutdown）时必须立即返回。
type UserAsker func(ctx context.Context, q UserQuestion) UserAnswer

// 工具审批模式（与 config.json 的 permissions 段取值一致）。
const (
	PermissionModeAsk     = "ask"     // 每次审批
	PermissionModeSession = "session" // 本会话审批一次
	PermissionModeAllow   = "allow"   // 无需审批
)

// 审批配置的全局对象键（SetPermissionMode 的 target 取值；其余 target 为工具名）。
const (
	PermissionTargetDefault          = "default"
	PermissionTargetOutsideWorkspace = "outside_workspace"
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
	State    string // active | paused | completed | missed
	LastRun  time.Time
	RunCount int
	NextRun  time.Time
}

// 定时任务调度类型与生命周期状态（镜像 cron 包常量，供 UI 判定）。
const (
	CronKindOnce      = "once"
	CronKindRecurring = "recurring"

	CronStateActive    = "active"
	CronStatePaused    = "paused"
	CronStateCompleted = "completed"
	CronStateMissed    = "missed"
)

// 定时任务运行结束状态。
const (
	CronStatusCompleted = "completed"
	CronStatusFailed    = "failed"
	CronStatusTimeout   = "timeout"
	CronStatusCancelled = "cancelled"
)

// JobSpec 是创建/编辑定时任务的输入。
type JobSpec struct {
	Kind   string    // once | recurring
	Cron   string    // Kind=recurring 时的 cron 表达式
	OnceAt time.Time // Kind=once 时的绝对执行时刻
	Prompt string
}

// CronRunRecord 单次定时任务运行记录。
type CronRunRecord struct {
	JobID     string
	StartedAt time.Time
	Duration  time.Duration
	Status    string
	Output    string
	Error     string
}

// ToolInfo 是工具的只读快照（UI 展示用）。
type ToolInfo struct {
	Name        string
	Description string
	Enabled     bool
}

// MCPServerStatus 是一个 MCP 服务器的状态快照（UI 展示用）。
type MCPServerStatus struct {
	Name      string
	Transport string
	Endpoint  string
	Enabled   bool
	Connected bool
	ToolCount int
	ToolNames []string
	ToolDis   map[string]bool
	LastError string
}

// SkillEntry 是技能的只读快照（UI 展示用，不含完整内容）。
type SkillEntry struct {
	Name        string
	Description string
	Enabled     bool
}

// Skill 对应一个技能的元数据和内容。
type Skill struct {
	Name         string
	Description  string
	Content      string
	Instructions string
}

// ParseSkillMD 解析 SKILL.md，返回技能视图（指令正文在 Instructions 字段）。
func ParseSkillMD(content []byte) (Skill, error) {
	fm, body, err := skill.ParseSKILLMD(content)
	if err != nil {
		return Skill{}, err
	}
	return Skill{
		Name:         fm.Name,
		Description:  fm.Description,
		Content:      string(content),
		Instructions: body,
	}, nil
}

// MemoryFile 对应一个记忆文件的元数据和内容。
type MemoryFile struct {
	Filename    string
	Name        string
	Description string
	Body        string
}

// SMTPConfig 是 SMTP 发信配置（设置页编辑用）。
type SMTPConfig struct {
	Enabled  bool
	Host     string
	Port     int
	User     string
	Password string
	From     string
	NotifyTo string // 定时任务通知收件人（留空回退发件人）
}

// WebSearchConfig 是联网搜索配置（设置页编辑用）。
// 全字段为标量，保证该快照整体可用 == 比对（保存后回读校验）。
type WebSearchConfig struct {
	Provider     string // 后端：duckduckgo（默认）/ brave / tavily
	BraveAPIKey  string // Brave Search 的 X-Subscription-Token
	TavilyAPIKey string // Tavily 的 API Key
	MaxResults   int    // 单次返回结果数（默认 5，上限 10）
}
