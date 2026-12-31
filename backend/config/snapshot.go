package config

import "desktop-agent/backend/hooks"

// configSnapshot 是 Config 全部可持久化内存状态的深拷贝快照。
// 用于写盘失败时把内存完整还原到保存前状态，保证「磁盘未变 = 内存未变」，
// 避免 UI 回滚到旧值而运行中的后端仍使用新值、后续无关保存又顺带落盘。
type configSnapshot struct {
	models          []ModelConfig
	active          string
	mcpServers      map[string]*MCPServerConfig
	disabledTools   map[string]bool
	disabledSkills  map[string]bool
	permissions     PermissionsConfig
	smtp            SMTPConfig
	sensitiveWord   SensitiveWordConfig
	webSearch       WebSearchConfig
	timezone        string
	scriptHooks     []hooks.ScriptHookConfig
	enabledPlugins  map[string]bool
	marketplaces    map[string]string
	pluginConfigs   map[string]map[string]any
	subagents       map[string]SubagentDef
	defaultSubagent DefaultSubagentConfig
	theme           string
	language        string
	updateSource    string
	memoryEnabled   bool
	utilityModel    string
	subagentModel   string
	fallbackModels  []string
	sessionModels   map[string]string
}

// snapshotLocked 深拷贝全部配置内存状态（调用方须持 c.mu 写锁或保证无并发写）。
func (c *Config) snapshotLocked() configSnapshot {
	models := make([]ModelConfig, len(c.models))
	for i, m := range c.models {
		models[i] = cloneModelConfig(m)
	}
	mcpServers := make(map[string]*MCPServerConfig, len(c.mcpServers))
	for name, sc := range c.mcpServers {
		if sc == nil {
			continue
		}
		cp := cloneMCPServerConfig(*sc)
		mcpServers[name] = &cp
	}
	subagents := make(map[string]SubagentDef, len(c.subagents))
	for name, def := range c.subagents {
		subagents[name] = cloneSubagentDef(def)
	}
	pluginConfigs := make(map[string]map[string]any, len(c.pluginConfigs))
	for name, vals := range c.pluginConfigs {
		pluginConfigs[name] = copyAnyMap(vals)
	}
	return configSnapshot{
		models:          models,
		active:          c.active,
		mcpServers:      mcpServers,
		disabledTools:   copyBoolMap(c.disabledTools),
		disabledSkills:  copyBoolMap(c.disabledSkills),
		permissions:     copyPermissions(c.permissions),
		smtp:            c.smtp,
		sensitiveWord:   c.sensitiveWord,
		webSearch:       c.webSearch,
		timezone:        c.timezone,
		scriptHooks:     copyScriptHooks(c.scriptHooks),
		enabledPlugins:  copyBoolMap(c.enabledPlugins),
		marketplaces:    copyStringMap(c.marketplaces),
		pluginConfigs:   pluginConfigs,
		subagents:       subagents,
		defaultSubagent: cloneDefaultSubagentConfig(c.defaultSubagent),
		theme:           c.theme,
		language:        c.language,
		updateSource:    c.updateSource,
		memoryEnabled:   c.memoryEnabled,
		utilityModel:    c.utilityModel,
		subagentModel:   c.subagentModel,
		fallbackModels:  append([]string(nil), c.fallbackModels...),
		sessionModels:   copyStringMap(c.sessionModels),
	}
}

// restoreLocked 用快照恢复内存字段（调用方须持 c.mu 写锁）。
func (c *Config) restoreLocked(s configSnapshot) {
	c.models = s.models
	c.active = s.active
	c.mcpServers = s.mcpServers
	c.disabledTools = s.disabledTools
	c.disabledSkills = s.disabledSkills
	c.permissions = s.permissions
	c.smtp = s.smtp
	c.sensitiveWord = s.sensitiveWord
	c.webSearch = s.webSearch
	c.timezone = s.timezone
	c.scriptHooks = s.scriptHooks
	c.enabledPlugins = s.enabledPlugins
	c.marketplaces = s.marketplaces
	c.pluginConfigs = s.pluginConfigs
	c.subagents = s.subagents
	c.defaultSubagent = s.defaultSubagent
	c.theme = s.theme
	c.language = s.language
	c.updateSource = s.updateSource
	c.memoryEnabled = s.memoryEnabled
	c.utilityModel = s.utilityModel
	c.subagentModel = s.subagentModel
	c.fallbackModels = s.fallbackModels
	c.sessionModels = s.sessionModels
}

// saveOrRestore 落盘失败时把内存还原到给定快照，保证「磁盘未变 = 内存未变」。
// 调用方须已持有 c.mu 写锁，且在修改任何字段前调用 snapshotLocked 保存快照。
func (c *Config) saveOrRestore(snap configSnapshot) error {
	if err := c.save(); err != nil {
		c.restoreLocked(snap)
		return err
	}
	return nil
}

func copyBoolMap(in map[string]bool) map[string]bool {
	if in == nil {
		return nil
	}
	out := make(map[string]bool, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func copyStringMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
