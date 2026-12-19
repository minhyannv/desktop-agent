package agent

import (
	"sync"
	"sync/atomic"

	"desktop-agent/backend/config"

	"github.com/openai/openai-go/v3"
)

// ModelSelector 持有当前生效的 LLM 连接参数、模型名、系统提示上下文快照与
// 流式能力标记。配置热切换与回合内读取都经它的方法进出，字段由内部互斥锁保护。
type ModelSelector struct {
	mu             sync.Mutex
	client         openai.Client
	model          string
	sysCtx         map[string]any
	streamDisabled atomic.Bool
}

func newModelSelector(info config.LLMInfo) ModelSelector {
	return ModelSelector{
		client: NewLLMClient(info.BaseURL, info.APIKey),
		model:  info.Model,
	}
}

// Snapshot 返回当前客户端与模型名的安全快照（子代理/压缩等辅助调用用）。
func (m *ModelSelector) Snapshot() (openai.Client, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.client, m.model
}

// Switch 热切换到新配置：重建客户端、更新模型与系统提示上下文，并重新尝试流式
// （旧端点的「不支持流式」判定不能带到新配置）。
func (m *ModelSelector) Switch(info config.LLMInfo, deriveContext func() map[string]any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.client = NewLLMClient(info.BaseURL, info.APIKey)
	m.model = info.Model
	m.sysCtx = deriveContext()
	m.streamDisabled.Store(false)
}

// RefreshContext 重新派生系统提示上下文（工具/技能/MCP 开关变化后调用）。
func (m *ModelSelector) RefreshContext(deriveContext func() map[string]any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sysCtx = deriveContext()
}

// SystemPrompt 按当前系统提示上下文现场组装系统提示（无缓存，保证跨 Agent 隔离）。
func (m *ModelSelector) SystemPrompt() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return assembleSystemPrompt(m.sysCtx)
}

// StreamDisabled 报告端点是否已被判定为不支持流式。
func (m *ModelSelector) StreamDisabled() bool {
	return m.streamDisabled.Load()
}

// DisableStreaming 标记端点不支持流式：本回合降级非流式，后续直接走非流式。
func (m *ModelSelector) DisableStreaming() {
	m.streamDisabled.Store(true)
}
