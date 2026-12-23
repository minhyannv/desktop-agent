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

	// 模型列表：按名称保留当前密钥；备份中没有密钥的新模型跳过。
	curByModel := make(map[string]ModelConfig, len(c.models))
	for _, m := range c.models {
		curByModel[m.Name] = m
	}
	models := make([]ModelConfig, 0, len(b.Model.Models))
	for _, m := range b.Model.Models {
		m.Name = strings.TrimSpace(m.Name)
		if m.Name == "" {
			continue
		}
		if cur, ok := curByModel[m.Name]; ok {
			m.APIKey = cur.APIKey
			m.Keychain = cur.Keychain
		} else if strings.TrimSpace(m.APIKey) == "" && !m.Keychain {
			continue // 备份已剔除密钥且本机无同名模型：无法直接使用
		}
		models = append(models, cloneModelConfig(m))
	}
	if len(models) > 0 {
		active := b.Model.Active
		clean, wantActive, err := normalizeModels(models, active)
		if err != nil {
			return fmt.Errorf("备份中的模型配置无效：%w", err)
		}
		c.models = clean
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
	c.scriptHooks = normalizeScriptHooks(b.Hooks, logkit.Or())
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
	c.dailyBudget = b.DailyBudgetUSD
	c.sessionBudget = b.SessionBudgetUSD

	// 自定义子代理：逐条校验后合并。
	c.subagents = make(map[string]SubagentDef, len(b.Subagents))
	for _, def := range b.Subagents {
		norm, err := normalizeSubagentDef(def)
		if err != nil {
			continue
		}
		c.subagents[norm.Name] = cloneSubagentDef(norm)
	}

	// MCP 服务器：备份恢复覆盖（备份导出时已清空 headers/env 中的敏感值）。
	if b.MCPServers != nil {
		c.mcpServers = make(map[string]*MCPServerConfig, len(b.MCPServers))
		for name, sc := range b.MCPServers {
			copyCfg := sc
			c.mcpServers[name] = &copyCfg
		}
	}
	// 已启用插件：只恢复本机已安装插件的启用状态。
	c.enabledPlugins = make(map[string]bool, len(b.EnabledPlugins))
	for _, n := range b.EnabledPlugins {
		if n != "" {
			c.enabledPlugins[n] = true
		}
	}
	c.cleanupModelRoutingLocked()
	return c.save()
}
