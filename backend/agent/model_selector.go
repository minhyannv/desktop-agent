package agent

import (
	"fmt"
	"sync"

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
	streamDisabled map[string]bool
	streamCfgKeys  map[string]string // 模型名 → 判定不支持流式时的连接配置指纹
}

// modelStreamKey 生成影响「端点是否支持流式」的连接配置指纹；
// 配置修正（地址/协议/代理/流式开关等）后应重新尝试流式。
func modelStreamKey(c config.ModelConfig) string {
	return fmt.Sprintf("%s|%s|%s|%s|%s|%s|%d|%t|%d",
		c.Name, c.BaseURL, c.APIKey, c.APIKind, c.APIVersion, c.ProxyURL,
		c.TimeoutSeconds, c.StreamEnabled(), c.MaxConcurrency)
}

func newModelSelector(info config.LLMInfo) ModelSelector {
	return ModelSelector{
		client:         NewModelClient(info.Active),
		model:          info.Model,
		streamDisabled: make(map[string]bool),
		streamCfgKeys:  map[string]string{info.Active.Name: modelStreamKey(info.Active)},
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
	m.client = NewModelClient(info.Active)
	m.model = info.Model
	m.sysCtx = deriveContext()
	if m.streamDisabled == nil {
		m.streamDisabled = make(map[string]bool)
	}
	if m.streamCfgKeys == nil {
		m.streamCfgKeys = make(map[string]string)
	}
	// 逐个核对配置中的全部模型（含非激活的回退/子代理/会话覆盖模型），
	// 任一模型端点连接配置变化都重置它的「不支持流式」判定。
	models := info.Models
	if info.Active.Name != "" {
		found := false
		for _, mc := range models {
			if mc.Name == info.Active.Name {
				found = true
				break
			}
		}
		if !found {
			models = append(append([]config.ModelConfig(nil), models...), info.Active)
		}
	}
	seen := make(map[string]bool, len(models))
	for _, mc := range models {
		if mc.Name == "" {
			continue
		}
		seen[mc.Name] = true
		key := modelStreamKey(mc)
		if old, ok := m.streamCfgKeys[mc.Name]; !ok || old != key {
			delete(m.streamDisabled, mc.Name)
		}
		m.streamCfgKeys[mc.Name] = key
	}
	// 已从配置移除的模型同步清理流式状态，避免同名重建时继承旧判定。
	for name := range m.streamCfgKeys {
		if !seen[name] {
			delete(m.streamCfgKeys, name)
			delete(m.streamDisabled, name)
		}
	}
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
