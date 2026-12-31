package config

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"
)

// loadSectionFailure 记录配置文件中某一个顶层段 JSON 类型解析失败的信息。
// secret 为 true 表示该段含密钥/凭据（模型 Key、SMTP 密码、MCP env/headers、联网搜索 Key、
// 插件 userConfig），解析失败时必须禁止本进程写盘，避免用空默认值覆盖磁盘上的密钥。
type loadSectionFailure struct {
	section string
	err     error
	secret  bool
}

// decodeSection 把单个顶层段解码到局部临时变量再赋给 dst：
// 避免 json.Unmarshal 报错前已把部分数组元素写进目标造成半更新污染。
func decodeSection[T any](raw map[string]json.RawMessage, key string, secret bool, dst *T) *loadSectionFailure {
	rawVal, ok := raw[key]
	if !ok {
		return nil
	}
	var tmp T
	if err := json.Unmarshal(rawVal, &tmp); err != nil {
		return &loadSectionFailure{section: key, err: err, secret: secret}
	}
	*dst = tmp
	return nil
}

// decodeFileConfigSections 以顶层 JSON 对象为单位按段隔离解码配置。
// 整份不是合法 JSON 对象时返回顶层错误（走原有的 .corrupt + 全局禁写保护）；
// 单个顶层段类型错误只记入 failures 并保持该段在 defaults 中的默认值。
func decodeFileConfigSections(data []byte, defaults fileConfig) (fileConfig, []loadSectionFailure, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return defaults, nil, err
	}
	if raw == nil {
		return defaults, nil, fmt.Errorf("配置文件顶层必须是 JSON 对象")
	}
	f := defaults
	var failures []loadSectionFailure
	record := func(fail *loadSectionFailure) {
		if fail != nil {
			failures = append(failures, *fail)
		}
	}

	// 含凭据的段：类型解析失败时全局禁写保护（由调用方处理 failures 中 secret=true 项）。
	record(decodeSection(raw, "model", true, &f.Model))
	record(decodeSection(raw, "smtp", true, &f.SMTP))
	record(decodeSection(raw, "mcpServers", true, &f.MCPServers))
	record(decodeSection(raw, "webSearch", true, &f.WebSearch))
	record(decodeSection(raw, "pluginUserConfig", true, &f.PluginUserConfig))

	// 权限段：字段值非法按最严格收敛，整段类型错误或缺失也回退最严格 ask（不用宽松默认表）。
	var perm PermissionsConfig
	if rawPerm, ok := raw["permissions"]; ok {
		if err := json.Unmarshal(rawPerm, &perm); err != nil {
			failures = append(failures, loadSectionFailure{section: "permissions", err: err})
			perm = PermissionsConfig{}
		}
	}
	f.Permissions = normalizePermissions(perm)

	// 非敏感段：类型错误只重置该段为安全零值，不拖垮整份配置的保存能力。
	record(decodeSection(raw, "disabledTools", false, &f.DisabledTools))
	record(decodeSection(raw, "disabledSkills", false, &f.DisabledSkills))
	record(decodeSection(raw, "sensitiveWord", false, &f.SensitiveWord))
	record(decodeSection(raw, "timezone", false, &f.Timezone))
	record(decodeSection(raw, "hooks", false, &f.Hooks))
	record(decodeSection(raw, "enabledPlugins", false, &f.EnabledPlugins))
	record(decodeSection(raw, "marketplaces", false, &f.Marketplaces))
	record(decodeSection(raw, "subagents", false, &f.Subagents))
	record(decodeSection(raw, "defaultSubagent", false, &f.DefaultSubagent))
	record(decodeSection(raw, "theme", false, &f.Theme))
	record(decodeSection(raw, "language", false, &f.Language))
	record(decodeSection(raw, "updateSource", false, &f.UpdateSource))
	record(decodeSection(raw, "memoryEnabled", false, &f.MemoryEnabled))
	record(decodeSection(raw, "utilityModel", false, &f.UtilityModel))
	record(decodeSection(raw, "subagentModel", false, &f.SubagentModel))
	record(decodeSection(raw, "fallbackModels", false, &f.FallbackModels))
	record(decodeSection(raw, "sessionModels", false, &f.SessionModels))
	return f, failures, nil
}

// normalizeLoadedModels 加载磁盘模型列表：与 SetModels 共用 NormalizeModelConfig 规范化，
// 单条语义非法或重名时跳过并告警；active 缺失时回退到首个有效模型。
func normalizeLoadedModels(disk modelFileConfig, log *slog.Logger) (models []ModelConfig, active string, fixedActive bool) {
	seen := make(map[string]bool, len(disk.Models))
	for _, m := range disk.Models {
		norm, err := NormalizeModelConfig(m)
		if err != nil {
			log.Warn("config: skip invalid model entry", "name", m.Name, "error", err)
			continue
		}
		if seen[norm.Name] {
			log.Warn("config: skip duplicate model name", "name", norm.Name)
			continue
		}
		seen[norm.Name] = true
		models = append(models, norm)
	}
	active = strings.TrimSpace(disk.Active)
	if len(models) == 0 {
		return nil, "", false
	}
	if !hasModel(models, active) {
		return models, models[0].Name, true
	}
	return models, active, false
}

// normalizeLoadedMCPServers 加载 MCP 服务器表：与 SetMCPServer 共用 NormalizeMCPServerConfig，
// 非法条目跳过并告警，不进入内存与后续落盘。按名称排序遍历使告警顺序稳定。
func normalizeLoadedMCPServers(raw map[string]MCPServerConfig, log *slog.Logger) map[string]*MCPServerConfig {
	warn := log.Warn
	out := make(map[string]*MCPServerConfig, len(raw))
	names := make([]string, 0, len(raw))
	for name := range raw {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, rawName := range names {
		name := strings.TrimSpace(rawName)
		if name == "" {
			warn("config: skip MCP server with empty name")
			continue
		}
		if _, dup := out[name]; dup {
			warn("config: skip duplicate MCP server name", "name", name)
			continue
		}
		clean, err := NormalizeMCPServerConfig(raw[rawName])
		if err != nil {
			warn("config: skip invalid MCP server", "name", name, "error", err)
			continue
		}
		if clean.AuthType == MCPAuthOAuth && clean.AuthKey == "" {
			clean.AuthKey = GenerateMCPAuthKey(name)
		}
		sc := clean
		out[name] = &sc
	}
	return out
}
