package agent

import (
	"context"

	"desktop-agent/backend/config"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/plan"
	"desktop-agent/backend/session"

	"github.com/openai/openai-go/v3"
)

// 以下窄接口均由 Agent 这一消费方声明：只列本包真正调用的方法，
// 便于测试替换，也避免 Agent 反向依赖各子系统的完整实现。

// ConfigSource 是 Agent 读取配置的面：当前模型与工具开关。
type ConfigSource interface {
	LLMInfo() config.LLMInfo
	IsToolEnabled(name string) bool
}

// HookRunner 是 Agent 触发的 hook 生命周期面。
type HookRunner interface {
	SetSession(id string)
	TriggerSessionStart(ev hooks.SessionStartEvent) []string
	TriggerSessionEnd(ev hooks.SessionEndEvent)
	TriggerUserPromptSubmit(prompt string) string
	TriggerUserPromptSubmitResult(prompt string) hooks.UserPromptSubmitResult
	TriggerPreToolUse(tc *hooks.ToolCallCtx) string
	TriggerPostToolUseResult(tc *hooks.ToolCallCtx, output string) hooks.PostToolUseResult
	TriggerPreCompact(ev hooks.PreCompactEvent) hooks.PreCompactResult
	TriggerSubagentStop(ev hooks.SubagentStopEvent) string
	TriggerStopWithState(lastAssistantMessage string, stopHookActive bool) string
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

// TodoStore 是本 Agent 的计划存储面。
type TodoStore interface {
	Set(todos []plan.Todo)
	Snapshot() []plan.Todo
}
