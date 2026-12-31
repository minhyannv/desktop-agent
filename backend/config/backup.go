package config

import (
	"encoding/json"
	"fmt"
	"strings"

	logkit "desktop-agent/backend/logger"
)

// ApplyBackup 合并备份中的配置：恢复非敏感设置（工具/技能开关、审批策略、
// 子代理、时区、hooks、主题/语言/更新源、模型列表结构等），同时保留当前进程
// 已有的模型 API Key、SMTP 密码与联网搜索 Key（备份中默认已剔除密钥）。
func (c *Config) ApplyBackup(data []byte) error {
	var b fileConfig
	if err := json.Unmarshal(data, &b); err != nil {
		return fmt.Errorf("备份配置解析失败：%w", err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.loadDegraded {
		return fmt.Errorf("当前配置加载失败，已阻止写入")
	}

	snap := c.snapshotLocked()

	// 模型列表：按名称保留当前密钥；备份中没有密钥的新模型跳过。
	curByModel := make(map[string]ModelConfig, len(c.models))
	for _, m := range c.models {
		curByModel[m.Name] = m
	}
	models := make([]ModelConfig, 0, len(b.Model.Models))
	for _, m := range b.Model.Models {
		if merged, ok := mergeBackupModel(m, curByModel); ok {
			models = append(models, merged)
		}
	}
	var cleanModels []ModelConfig
	var wantActive string
	if len(models) > 0 {
		active := resolveBackupActive(models, strings.TrimSpace(b.Model.Active))
		clean, activeName, err := normalizeModels(models, active)
		if err != nil {
			return fmt.Errorf("备份中的模型配置无效：%w", err)
		}
		cleanModels, wantActive = clean, activeName
	}

	// MCP 服务器在改内存前先合并并统一校验（与 SetMCPServer/加载共用同一规则）：
	// 保留本机现有凭据，单条语义非法跳过，不使导入留下半改状态。
	log := logkit.Or()
	var mergedMCP map[string]*MCPServerConfig
	if b.MCPServers != nil {
		curMCP := c.mcpServers
		mergedMCP = make(map[string]*MCPServerConfig, len(b.MCPServers))
		for name, sc := range b.MCPServers {
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			merged := mergeBackupMCPServer(&sc, curMCP[name])
			clean, err := NormalizeMCPServerConfig(merged)
			if err != nil {
				log.Warn("config: skip invalid backup MCP server", "name", name, "error", err)
				continue
			}
			if clean.AuthType == MCPAuthOAuth && clean.AuthKey == "" {
				clean.AuthKey = GenerateMCPAuthKey(name)
			}
			scCopy := clean
			mergedMCP[name] = &scCopy
		}
	}

	if cleanModels != nil {
		c.models = cleanModels
		c.active = wantActive
	}

	// 非敏感配置项。
	c.disabledTools = make(map[string]bool, len(b.DisabledTools))
	for _, n := range b.DisabledTools {
		c.disabledTools[n] = true
	}
	c.disabledSkills = make(map[string]bool, len(b.DisabledSkills))
	for _, n := range b.DisabledSkills {
		c.disabledSkills[n] = true
	}
	c.permissions = normalizePermissions(b.Permissions)

	// 记忆功能总开关：仅当备份 JSON 明确包含 memoryEnabled 键时覆盖，
	// 旧备份缺该字段时保持当前值，避免把已开启的记忆误关。
	var memFlag struct {
		MemoryEnabled *bool `json:"memoryEnabled"`
	}
	if err := json.Unmarshal(data, &memFlag); err == nil && memFlag.MemoryEnabled != nil {
		c.memoryEnabled = *memFlag.MemoryEnabled
	}

	// SMTP：保留当前密码（备份中已清空）。
	smtp := b.SMTP
	if strings.TrimSpace(smtp.Password) == "" {
		smtp.Password = c.smtp.Password
	}
	smtp.Port = normalizeSMTPPort(smtp.Port)
	c.smtp = smtp

	// 联网搜索：保留当前 API Key。
	ws := normalizeWebSearch(b.WebSearch)
	if strings.TrimSpace(ws.BraveAPIKey) == "" {
		ws.BraveAPIKey = c.webSearch.BraveAPIKey
	}
	if strings.TrimSpace(ws.TavilyAPIKey) == "" {
		ws.TavilyAPIKey = c.webSearch.TavilyAPIKey
	}
	c.webSearch = ws

	c.sensitiveWord = b.SensitiveWord
	c.timezone = normalizeTimezone(b.Timezone)
	c.scriptHooks = normalizeScriptHooks(b.Hooks, log)
	c.theme = normalizeTheme(b.Theme)
	c.language = normalizeLanguage(b.Language)
	c.updateSource = strings.TrimSpace(b.UpdateSource)
	c.utilityModel = strings.TrimSpace(b.UtilityModel)
	c.subagentModel = strings.TrimSpace(b.SubagentModel)
	c.fallbackModels = append([]string(nil), b.FallbackModels...)
	if len(b.SessionModels) > 0 {
		c.sessionModels = make(map[string]string, len(b.SessionModels))
		for sid, mname := range b.SessionModels {
			if sid != "" && strings.TrimSpace(mname) != "" {
				c.sessionModels[sid] = strings.TrimSpace(mname)
			}
		}
	} else {
		c.sessionModels = make(map[string]string)
	}

	// 自定义子代理：逐条校验后合并。
	if b.DefaultSubagent != nil {
		c.defaultSubagent = normalizeLoadedDefaultSubagent(b.DefaultSubagent)
	}
	c.subagents = make(map[string]SubagentDef, len(b.Subagents))
	for _, def := range b.Subagents {
		norm, err := normalizeSubagentDef(def)
		if err != nil {
			continue
		}
		c.subagents[norm.Name] = cloneSubagentDef(norm)
	}

	// MCP 服务器：备份恢复覆盖结构（上面已合并本机凭据并统一校验）。
	if mergedMCP != nil {
		c.mcpServers = mergedMCP
	}
	// 已启用插件（c.enabledPlugins）刻意不随备份覆盖：插件启用代表允许执行其 hooks 与外部进程，
	// 必须经用户确认后走 System.SetPluginEnabled 完整流程（技能同步/MCP 连接/配置检查）。
	// 由 System.ImportBackup 把备份建议启用的插件名单返回给 UI 弹确认。
	c.cleanupModelRoutingLocked()
	return c.saveOrRestore(snap)
}

// mergeBackupModel 规范化备份中的单个模型条目：同名模型沿用本机密钥与钥匙串标记，
// 无密钥且本机不存在的模型跳过（ok=false）。
func mergeBackupModel(m ModelConfig, curByName map[string]ModelConfig) (ModelConfig, bool) {
	m.Name = strings.TrimSpace(m.Name)
	if m.Name == "" {
		return ModelConfig{}, false
	}
	if cur, ok := curByName[m.Name]; ok {
		m.APIKey = cur.APIKey
		m.Keychain = cur.Keychain
		m.Headers = mergeBackupHeaders(m.Headers, cur.Headers)
	} else {
		return ModelConfig{}, false // 备份已剔除密钥且本机无同名模型：无法直接使用
	}
	return cloneModelConfig(m), true
}

// mergeBackupHeaders 合并模型自定义请求头：结构以备份为准，备份中为空值的
// 请求头从本机同名模型或同名 Key 保留；返回新 map 避免共享引用。
func mergeBackupHeaders(backup, current map[string]string) map[string]string {
	if backup == nil {
		return nil
	}
	out := make(map[string]string, len(backup))
	for k, v := range backup {
		if strings.TrimSpace(v) == "" && current != nil {
			if curV, ok := current[k]; ok {
				v = curV
			}
		}
		out[k] = v
	}
	return out
}

// resolveBackupActive 为备份的 active 做兜底：不存在或已停用时回退到第一个可用模型，
// 没有可用项时留空交由 normalizeModels 选取首项（或报错）。
func resolveBackupActive(models []ModelConfig, active string) string {
	for _, m := range models {
		if m.Name == active && !m.Disabled {
			return active
		}
	}
	for _, m := range models {
		if !m.Disabled {
			return m.Name
		}
	}
	return ""
}

// mergeBackupMCPServer 合并 MCP 备份配置：结构以备份为准，备份中为空值的
// header / env 凭据从本机同名服务器或同名 Key 保留；headers/env 深拷贝避免共享引用。
func mergeBackupMCPServer(backup *MCPServerConfig, current *MCPServerConfig) MCPServerConfig {
	out := cloneMCPServerConfig(*backup)
	if out.AuthKey == "" && current != nil &&
		NormalizeMCPAuthType(out.AuthType) == MCPAuthOAuth && NormalizeMCPAuthType(current.AuthType) == MCPAuthOAuth {
		out.AuthKey = current.AuthKey
	}
	if backup.Headers != nil {
		out.Headers = make(map[string]string, len(backup.Headers))
		for k, v := range backup.Headers {
			if strings.TrimSpace(v) == "" && current != nil {
				if curV, ok := current.Headers[k]; ok {
					v = curV
				}
			}
			out.Headers[k] = v
		}
	}
	if backup.Env != nil {
		out.Env = make([]string, 0, len(backup.Env))
		curEnv := map[string]string{}
		if current != nil {
			for _, raw := range current.Env {
				if k, v, ok := splitEnvEntry(raw); ok {
					curEnv[k] = v
				}
			}
		}
		for _, raw := range backup.Env {
			k, v, ok := splitEnvEntry(raw)
			if !ok {
				continue // 跳过备份里手改坏的非法行
			}
			if strings.TrimSpace(v) == "" {
				if curV, exists := curEnv[k]; exists {
					v = curV
				}
			}
			out.Env = append(out.Env, k+"="+v)
		}
	}
	return out
}

// splitEnvEntry 拆分 "KEY=VALUE" 环境变量条目；无 '=' 返回 ok=false。
func splitEnvEntry(raw string) (key, value string, ok bool) {
	idx := strings.Index(raw, "=")
	if idx < 0 {
		return "", "", false
	}
	return raw[:idx], raw[idx+1:], true
}
