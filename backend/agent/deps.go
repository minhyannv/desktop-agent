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
	IsModelUnavailable(name string) bool
	RecordModelSuccess(name string)
	RecordModelFailure(name, errText string)
}

// HookRunner 是 Agent 触发的 hook 生命周期面。
type HookRunner interface {
	SetSession(id string)
	TriggerSessionStart(ev hooks.SessionStartEvent) []string
	TriggerSessionEnd(ev hooks.SessionEndEvent)
	TriggerUserPromptSubmitResult(prompt string) hooks.UserPromptSubmitResult
	TriggerPreToolUse(tc *hooks.ToolCallCtx) string
	TriggerPostToolUseResult(tc *hooks.ToolCallCtx, output string) hooks.PostToolUseResult
	TriggerPreCompact(ev hooks.PreCompactEvent) hooks.PreCompactResult
	TriggerSubagentStop(ev hooks.SubagentStopEvent) string
	TriggerStopWithStateContext(ctx context.Context, lastAssistantMessage string, stopHookActive bool) string
}

// MemoryReader 是 Agent 对记忆系统的只读面。
type MemoryReader interface {
	LoadMemories(messages []openai.ChatCompletionMessageParamUnion) string
	ReadIndex() string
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

// SkillTreeCatalog 是技能目录的可选扩展面：子代理需要过滤插件技能并使用技能工具。
type SkillTreeCatalog interface {
	SkillCatalog
	LoadSkill(name string) (*skill.Frontmatter, string, error)
	LoadResource(name, resourcePath string) ([]byte, error)
	IsExternal(name string) bool
	ListXMLFiltered(allowExternal func(string) bool) string
}

// SubagentMCPToolbox 是 MCP 管理器的可选扩展面：为子代理组装受限工具池。
type SubagentMCPToolbox interface {
	AssembleSubagentToolPool(
		reserved map[string]bool,
		allowServers map[string]bool,
		allowAll bool,
	) ([]openai.ChatCompletionToolUnionParam, map[string]func(ctx context.Context, args map[string]any) string)
}

// SubagentDef 是具名子代理定义（插件 agents/*.md 或用户自定义配置）。
type SubagentDef struct {
	Type        string // 限定名 plugin:agent
	Description string
	Tools       []string // 可选工具白名单（支持 * 后缀通配）
	Model       string   // 可选模型覆盖；为空时沿用当前主模型
	Prompt      string
}

// SubagentAccess 是已启用插件向子代理开放的能力集合。
type SubagentAccess struct {
	MCPServers    map[string]bool // 允许访问的 MCP 服务器限定名（plugin__server）
	Skills        map[string]bool // 允许访问的插件技能限定名（plugin:skill）
	AllMCPServers bool
	AllSkills     bool
}

// SubagentCatalog 是具名子代理与子代理访问策略的来源（由插件适配器实现）。
// SubagentAccess 按具名子代理隔离其所属插件的访问策略；默认子代理（nil）不授予插件能力。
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
