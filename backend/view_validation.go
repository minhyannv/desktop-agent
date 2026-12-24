package backend

import (
	"desktop-agent/backend/config"
	"desktop-agent/backend/hooks"
)

// 这里集中转发前后端共用的纯校验/解析逻辑，前端经门面调用，
// 避免在 UI 层复制一套规则后与后端漂移。

// NormalizeModelConfig 校验并规范化单条模型配置。
func NormalizeModelConfig(m ModelEntry) (ModelEntry, error) {
	return config.NormalizeModelConfig(m)
}

// ValidAPIKind 报告 API 协议类型是否合法。
func ValidAPIKind(kind string) bool { return config.ValidAPIKind(kind) }

// ValidReasoningEffort 报告思考强度取值是否合法。
func ValidReasoningEffort(s string) bool { return config.ValidReasoningEffort(s) }

// ValidResponseFormat 报告响应格式取值是否合法。
func ValidResponseFormat(s string) bool { return config.ValidResponseFormat(s) }

// ValidToolChoice 报告工具选择取值是否合法。
func ValidToolChoice(s string) bool { return config.ValidToolChoice(s) }

// ValidSubagentName 报告子代理名称是否符合命名规则。
func ValidSubagentName(name string) bool { return config.ValidSubagentName(name) }

// ValidateMCPServerConfig 校验 MCP 服务器配置的传输类型与必填字段。
func ValidateMCPServerConfig(sc MCPServerConfig) error {
	return config.ValidateMCPServerConfig(sc)
}

// ParseMCPHeadersText 解析多行 HTTP 头文本（每行 Key: Value）。
func ParseMCPHeadersText(s string) (map[string]string, error) {
	return config.ParseMCPHeadersText(s)
}

// ParseMCPEnvText 解析多行环境变量文本（每行 KEY=VALUE）。
func ParseMCPEnvText(s string) ([]string, error) {
	return config.ParseMCPEnvText(s)
}

// NormalizeScriptHookConfig 校验并规范化单条脚本 hook 配置。
func NormalizeScriptHookConfig(cfg ScriptHookConfig) (ScriptHookConfig, error) {
	return hooks.NormalizeScriptHookConfig(cfg)
}

// NormalizeScriptEvent 把事件名规范为约定大小写；未知事件返回空串。
func NormalizeScriptEvent(event string) string { return hooks.NormalizeScriptEvent(event) }

// NormalizeScriptFailurePolicy 规范化失败策略；空值取默认 block，未知值返回空串。
func NormalizeScriptFailurePolicy(policy string) string {
	return hooks.NormalizeScriptFailurePolicy(policy)
}
