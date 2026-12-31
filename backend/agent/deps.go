package agent

import (
	"context"

	"desktop-agent/backend/config"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/plan"
	"desktop-agent/backend/session"
	"desktop-agent/backend/skill"

	"github.com/openai/openai-go/v3"
)

// 以下窄接口均由 Agent 这一消费方声明：只列本包真正调用的方法，
// 便于测试替换，也避免 Agent 反向依赖各子系统的完整实现。

// ConfigSource 是 Agent 读取配置的面：当前模型与工具开关。
type ConfigSource interface {
	LLMInfo() config.LLMInfo
	IsToolEnabled(name string) bool
	MemoryEnabled() bool
	ModelRoutingInfo() config.ModelRouting
	SessionModel(sessionID string) string
	DefaultSubagent() config.SubagentDef
}

// HookRunner 是 Agent 触发的 hook 生命周期面。
type HookRunner interface {
	SetSession(id string)
	TriggerSessionStart(ev hooks.SessionStartEvent) []string
	TriggerSessionEnd(ev hooks.SessionEndEvent)
	TriggerUserPromptSubmit(prompt string) hooks.UserPromptSubmitResult
	TriggerPreToolUse(tc *hooks.ToolCallCtx) string
	TriggerPostToolUse(tc *hooks.ToolCallCtx, output string) hooks.PostToolUseResult
	TriggerPreCompact(ev hooks.PreCompactEvent) hooks.PreCompactResult
	TriggerSubagentStop(ev hooks.SubagentStopEvent) string
	TriggerStop(ctx context.Context, lastAssistantMessage string, stopHookActive bool) string
}

// MemoryReader 是 Agent 对记忆系统的只读面（整份 MEMORY.md）。
type MemoryReader interface {
	Read() string
}

// SoulReader 是 Agent 对人格设定（SOUL.md）的只读面。
type SoulReader interface {
	Read() string
}

// SessionStore 是 Agent 的会话持久化与索引面。
type SessionStore interface {
	Save(id string, msgs []openai.ChatCompletionMessageParamUnion, turns []session.TurnSummary) error
	Load(id string) ([]openai.ChatCompletionMessageParamUnion, []session.TurnSummary)
	LoadIndex() []session.SessionMeta
	UpdateIndex(id, title string)
	DeleteIndex(id string) bool
	Remove(id string)
	SetTitle(id, title string) bool
	Search(query string, limit int) []session.SearchHit
}

// MCPToolbox 是 Agent 对 MCP 管理器的工具面。
type MCPToolbox interface {
	AssembleToolPool(
		builtinDefs []openai.ChatCompletionToolUnionParam,
		reserved map[string]bool,
	) ([]openai.ChatCompletionToolUnionParam, map[string]func(ctx context.Context, args map[string]any) string)
	ConnectedServers() []string
}

// SkillCatalog 是 Agent 读取技能目录 XML 的面。
type SkillCatalog interface {
	ListXML() string
}

// SkillTreeCatalog 是技能目录的可选扩展面：子代理用它注册技能工具并读取技能目录。
type SkillTreeCatalog interface {
	SkillCatalog
	ListXMLFor(allow func(name string) bool) string
	LoadSkill(name string) (*skill.Frontmatter, string, error)
	LoadResource(name, resourcePath string) ([]byte, error)
}

// SubagentMCPToolbox 是 MCP 管理器的可选扩展面：为子代理组装受限工具池。
type SubagentMCPToolbox interface {
	AssembleSubagentToolPool(
		reserved map[string]bool,
		allowServers map[string]bool,
		allowAll bool,
	) ([]openai.ChatCompletionToolUnionParam, map[string]func(ctx context.Context, args map[string]any) string)
}

// SubagentDef 是具名子代理定义（用户自定义配置或内置默认子代理）。
type SubagentDef struct {
	Type        string // 子代理类型名（自定义子代理名称或 default）
	Description string
	Tools       []string // 可用工具（支持 * 后缀通配）；空 = 不允许任何工具，未配置定义时使用默认工具集
	Model       string   // 模型覆盖；为空时跟随设置中的默认模型（见 resolveSubagentLLM）
	Prompt      string
	MaxTurns    int      // 轮次上限；0 表示使用默认值
	Skills      []string // 可用技能；nil = 全部已启用技能，非 nil 空列表 = 不允许任何技能
}

// SubagentAccess 是子代理可访问的 MCP 服务器集合。
type SubagentAccess struct {
	MCPServers    map[string]bool // 允许访问的 MCP 服务器名
	AllMCPServers bool
}

// SubagentCatalog 是具名子代理与 MCP 访问策略的来源（由用户配置适配器实现）。
// SubagentAccess 按具名子代理返回可用的 MCP 服务器；技能对所有子代理统一可见。
type SubagentCatalog interface {
	ResolveSubagent(name string) (SubagentDef, bool)
	ListSubagents() []SubagentDef
	SubagentAccess(def *SubagentDef) SubagentAccess
}

// TodoStore 是本 Agent 的计划存储面。
type TodoStore interface {
	Set(todos []plan.Todo)
	Snapshot() []plan.Todo
}
