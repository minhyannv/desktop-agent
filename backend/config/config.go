package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"desktop-agent/backend/fileutil"
	"desktop-agent/backend/hooks"
	logkit "desktop-agent/backend/logger"
)

// SensitiveWordConfig 敏感词检测配置。
type SensitiveWordConfig struct {
	Enabled bool `json:"enabled"` // 开启后：用户输入命中敏感词即拦截返回
}

// fileConfig 是 config.json 的磁盘结构。
type fileConfig struct {
	Model          modelFileConfig            `json:"model"`
	MCPServers     map[string]MCPServerConfig `json:"mcpServers"`
	DisabledTools  []string                   `json:"disabledTools"`
	DisabledSkills []string                   `json:"disabledSkills"`
	Permissions    PermissionsConfig          `json:"permissions"`              // 工具审批配置（默认模式 / 按工具覆盖 / 越过工作区）
	SMTP           SMTPConfig                 `json:"smtp"`                     // send_email 工具使用的 SMTP 配置（含明文密码，文件 0600）
	SensitiveWord  SensitiveWordConfig        `json:"sensitiveWord,omitempty"`  // 敏感词检测配置
	WebSearch      WebSearchConfig            `json:"webSearch,omitempty"`      // 联网搜索配置
	Timezone       string                     `json:"timezone,omitempty"`       // 用户配置时区（空 = 跟随系统）
	Hooks          []hooks.ScriptHookConfig   `json:"hooks,omitempty"`          // 用户脚本 hook 列表（内置安全 hook 不在此列）
	EnabledPlugins []string                   `json:"enabledPlugins,omitempty"` // 已启用插件名（插件默认关闭，安装不等于启用）
	// Marketplaces 已添加的插件市场记录（名称 → 来源；缓存目录在 dataDir/plugins/marketplaces/<name>）。
	Marketplaces []MarketplaceRecord `json:"marketplaces,omitempty"`
	// PluginUserConfig 插件 userConfig 的已保存值（插件名 → 键值映射）。
	PluginUserConfig map[string]map[string]any `json:"pluginUserConfig,omitempty"`
	// Subagents 用户自定义具名子代理定义（按名称唯一）。
	Subagents []SubagentDef `json:"subagents,omitempty"`
	// DefaultSubagent 内置默认子代理的可编辑配置（模型仍在 subagentModel 路由字段）。
	DefaultSubagent *DefaultSubagentConfig `json:"defaultSubagent,omitempty"`
	// Theme / Language / UpdateSource 界面偏好与更新源。
	Theme        string `json:"theme,omitempty"`
	Language     string `json:"language,omitempty"`
	UpdateSource string `json:"updateSource,omitempty"`
	// MemoryEnabled 记忆功能总开关（默认开启；关闭后记忆读写与自动注入全部停用）。
	MemoryEnabled bool `json:"memoryEnabled"`
	// 模型路由。
	UtilityModel   string            `json:"utilityModel,omitempty"`   // 辅助/压缩模型（空=当前模型）
	SubagentModel  string            `json:"subagentModel,omitempty"`  // 默认子代理模型（空=当前模型）
	FallbackModels []string          `json:"fallbackModels,omitempty"` // 失败回退模型链
	SessionModels  map[string]string `json:"sessionModels,omitempty"`  // 会话级模型覆盖
}

// MarketplaceRecord 是一条已添加插件市场的持久化记录。
type MarketplaceRecord struct {
	Name   string `json:"name"`
	Source string `json:"source"` // 原始来源（Git 仓库/owner-repo/npm:包名/本地目录）
}

// Config 封装 agent.Agent 运行所需的全部配置，并提供运行时修改与持久化。
// LLM 连接字段（模型列表/选中项）为非导出字段：
// 写入一律通过 Set* 方法（写锁 + 落盘），读取一律通过 LLMInfo() 快照（读锁），
// 杜绝「写侧持锁、读侧裸读」的数据竞争。
type Config struct {
	mu   sync.RWMutex
	path string // 配置文件路径

	// secretsMu 串行化模型配置 + 外部密钥存储的跨存储写入与补偿（见 setModels）。
	secretsMu sync.Mutex
	secrets   SecretStore // 可选密钥存储（由 SetSecretStore 注入，nil 时明文落盘）

	// 启动时配置读取/解析失败：内存里是默认配置，任何写盘都会覆盖
	// 用户原有的密钥 / SMTP 密码 / 权限配置，因此本进程一律禁止 save，
	// 修复配置文件后需重启应用重新加载。
	loadDegraded   bool
	degradedReason string

	models []ModelConfig // 可切换的模型列表（Name 唯一；BaseURL/APIKey 必填）
	active string        // 当前选中模型的 Name

	mcpServers      map[string]*MCPServerConfig // MCP 服务器配置（按名称索引）
	disabledTools   map[string]bool             // 被禁用的内置工具
	disabledSkills  map[string]bool             // 被禁用的技能
	permissions     PermissionsConfig           // 工具审批配置（读写走锁；Tools 为独立副本）
	smtp            SMTPConfig                  // SMTP 邮件发送配置（含明文密码，读写走锁）
	sensitiveWord   SensitiveWordConfig         // 敏感词检测配置（读写走锁）
	webSearch       WebSearchConfig             // 联网搜索配置（读写走锁）
	timezone        string                      // 时区配置（空 = 跟随系统；读写走锁）
	scriptHooks     []hooks.ScriptHookConfig    // 用户脚本 hook 列表（读写走锁）
	enabledPlugins  map[string]bool             // 已启用插件名集合（读写走锁）
	marketplaces    map[string]string           // 已添加插件市场（名称 → 来源）
	pluginConfigs   map[string]map[string]any   // 插件 userConfig 持久化值（插件名 → 键值）
	subagents       map[string]SubagentDef      // 用户自定义具名子代理（名称 → 定义）
	defaultSubagent DefaultSubagentConfig       // 内置默认子代理的可编辑配置
	theme           string                      // 界面主题：system/light/dark
	language        string                      // 界面语言：zh/en
	updateSource    string                      // 更新检查源地址
	memoryEnabled   bool                        // 记忆功能总开关（默认开启）
	utilityModel    string                      // 辅助/压缩模型
	subagentModel   string                      // 默认子代理模型
	fallbackModels  []string                    // 失败回退模型链
	sessionModels   map[string]string           // 会话级模型覆盖
}

// LLMInfo 是当前选中模型的一致性快照。
// BaseURL / APIKey 是当前选中模型自己的连接参数（每模型必填，无继承）。
// Models 是全部可切换模型的副本，Model 即当前选中模型名。
type LLMInfo struct {
	Model   string
	BaseURL string // 当前选中模型的 API 地址
	APIKey  string // 当前选中模型的 API Key
	Models  []ModelConfig
	Active  ModelConfig // 当前选中模型的完整配置（含采样/思考参数）
}

// LLMInfo 返回当前 LLM 连接配置快照（读锁下读取，与 Set* 写入互斥）。
func (c *Config) LLMInfo() LLMInfo {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.llmInfoLocked()
}

// llmInfoLocked 在已持有读/写锁时构造快照。
func (c *Config) llmInfoLocked() LLMInfo {
	models := make([]ModelConfig, len(c.models))
	for i, m := range c.models {
		models[i] = cloneModelConfig(m)
	}
	info := LLMInfo{Model: c.active, Models: models}
	for _, m := range models {
		if m.Name == c.active {
			info.BaseURL = m.BaseURL
			info.APIKey = m.APIKey
			info.Active = m
			break
		}
	}
	return info
}

// ConfigPath 返回用户级数据根下的配置文件路径（通常为 ~/.desktop-agent/config.json）。
// 配置属于用户数据，跟随 dataDir 走：dataDir 被移出工作区时配置一并搬离，
// 否则文件工具仍可经工作区相对路径读到其中的 API Key。
func ConfigPath(dataDir string) string {
	return filepath.Join(dataDir, "config.json")
}

// defaultFileConfig 返回首次运行时写入的默认配置：不预置任何模型，
// 用户首次启动经设置页补齐连接信息（OpenAI API 兼容格式）。
// 不预置任何 MCP 服务器：用户需要什么自己在面板里添加。
// 工具审批配置取内置默认值（见 defaultPermissions）。
func defaultFileConfig() fileConfig {
	return fileConfig{Permissions: defaultPermissions(), WebSearch: defaultWebSearchConfig(), MemoryEnabled: true}
}

// writeCorruptBackup 把配置原文备份到 config.json.corrupt（0600 原子写）。
func writeCorruptBackup(path string, data []byte, log *slog.Logger) error {
	berr := fileutil.WriteFile(path+".corrupt", data)
	if berr != nil {
		log.Error("config: backup corrupt file failed", "path", path, "error", berr)
	}
	return berr
}

// LoadConfigFrom 加载配置：以 path 指向的文件为准（用户全部通过界面配置）。
// 生产入口传 ConfigPath(dataDir)，从而配置与其他用户数据同源、同隔离边界；
// 测试/多实例可直接传临时路径。配置文件不存在时写入默认配置。
// 容错分两级：
//   - 整份非合法 JSON / 含密钥段（model/smtp/mcpServers/webSearch/pluginUserConfig）类型损坏 /
//     文件读取失败：备份原文为 config.json.corrupt 并置 loadDegraded，禁止本进程一切写盘，
//     防止用默认值静默覆盖磁盘密钥；
//   - 非敏感段类型损坏：只把该段重置为安全默认（权限段回最严格 ask）并告警，原文仍备份
//     到 config.json.corrupt，不阻止其余配置的保存；单条模型/MCP/子代理/hook 语义非法
//     与 Set*/ApplyBackup 共用同一套校验归一规则，非法条目跳过并告警。
func LoadConfigFrom(path string, loggers ...*slog.Logger) *Config {
	log := logkit.Or(loggers...)
	f := defaultFileConfig()
	fixedActive := false
	degraded, degradedReason := false, ""

	if data, err := os.ReadFile(path); err == nil {
		parsed, failures, topErr := decodeFileConfigSections(data, f)
		if topErr != nil {
			f = defaultFileConfig()
			degraded = true
			if berr := writeCorruptBackup(path, data, log); berr != nil {
				degradedReason = fmt.Sprintf(
					"配置文件解析失败（%v），且原文备份失败（%v）：请手动备份 %s 后修复", topErr, berr, path)
			} else {
				degradedReason = "配置文件解析失败，原文已备份为 " + path + ".corrupt"
			}
		} else {
			f = parsed
			var secretSections []string
			var nonSecretSections []string
			var firstSecretErr error
			for _, fail := range failures {
				if fail.secret {
					secretSections = append(secretSections, fail.section)
					if firstSecretErr == nil {
						firstSecretErr = fail.err
					}
				} else {
					nonSecretSections = append(nonSecretSections, fail.section)
				}
			}
			if len(failures) > 0 {
				berr := writeCorruptBackup(path, data, log)
				if len(secretSections) > 0 {
					degraded = true
					if berr != nil {
						degradedReason = fmt.Sprintf(
							"配置文件含凭据的段（%s）解析失败（%v），且原文备份失败（%v）：请手动备份 %s 后修复",
							strings.Join(secretSections, "、"), firstSecretErr, berr, path)
					} else {
						degradedReason = fmt.Sprintf(
							"配置文件含凭据的段（%s）解析失败，原文已备份为 %s；已禁止保存以免覆盖密钥",
							strings.Join(secretSections, "、"), path+".corrupt")
					}
				}
				if len(nonSecretSections) > 0 {
					log.Warn("config: non-secret sections reset to safe defaults due to type errors",
						"sections", strings.Join(nonSecretSections, "、"), "backupOK", berr == nil)
				}
			}
		}
	} else if errors.Is(err, fs.ErrNotExist) {
		// 首次运行（文件确实不存在）：持久化默认配置（失败不阻塞启动）
		if buf, merr := json.MarshalIndent(f, "", "  "); merr == nil {
			_ = fileutil.WriteFile(path, buf)
		}
	} else {
		// 文件存在但读取失败（权限/占用/磁盘错误）：保留现场绝不写盘，
		// 否则默认值会覆盖用户配置；当前进程以默认值继续运行，
		// 并置降级标志拒绝本次进程内的一切后续保存。
		log.Error("config: read failed, keep file untouched", "path", path, "error", err)
		degraded, degradedReason = true, fmt.Sprintf("配置文件读取失败（%v）：可能被占用或权限不足", err)
	}

	// 模型列表与 active 与 SetModels 共用 NormalizeModelConfig 校验归一：
	// 列表为空（尚未配置或全部条目非法）时 active 留空，前端引导补齐。
	loadedModels, loadedActive, modelFixed := normalizeLoadedModels(f.Model, log)
	fixedActive = fixedActive || modelFixed
	if len(loadedModels) == 0 {
		loadedActive = ""
	}

	cfg := &Config{
		path:            path,
		loadDegraded:    degraded,
		degradedReason:  degradedReason,
		models:          loadedModels,
		active:          loadedActive,
		mcpServers:      make(map[string]*MCPServerConfig, len(f.MCPServers)),
		disabledTools:   make(map[string]bool, len(f.DisabledTools)),
		disabledSkills:  make(map[string]bool, len(f.DisabledSkills)),
		permissions:     copyPermissions(f.Permissions),
		enabledPlugins:  make(map[string]bool, len(f.EnabledPlugins)),
		marketplaces:    make(map[string]string, len(f.Marketplaces)),
		pluginConfigs:   make(map[string]map[string]any, len(f.PluginUserConfig)),
		subagents:       make(map[string]SubagentDef, len(f.Subagents)),
		theme:           normalizeTheme(f.Theme),
		language:        normalizeLanguage(f.Language),
		updateSource:    strings.TrimSpace(f.UpdateSource),
		memoryEnabled:   f.MemoryEnabled,
		utilityModel:    strings.TrimSpace(f.UtilityModel),
		subagentModel:   strings.TrimSpace(f.SubagentModel),
		defaultSubagent: normalizeLoadedDefaultSubagent(f.DefaultSubagent),
		fallbackModels:  append([]string(nil), f.FallbackModels...),
		sessionModels:   make(map[string]string),
	}
	for sid, mname := range f.SessionModels {
		if sid != "" && strings.TrimSpace(mname) != "" {
			cfg.sessionModels[sid] = strings.TrimSpace(mname)
		}
	}
	// 清理失效的模型路由引用，保证路由与当前模型列表一致。
	cfg.cleanupModelRoutingLocked()
	for name, sc := range normalizeLoadedMCPServers(f.MCPServers, log) {
		cfg.mcpServers[name] = sc
	}

	for _, n := range f.DisabledTools {
		cfg.disabledTools[n] = true
	}
	for _, n := range f.DisabledSkills {
		cfg.disabledSkills[n] = true
	}
	for _, n := range f.EnabledPlugins {
		if n != "" {
			cfg.enabledPlugins[n] = true
		}
	}
	for _, rec := range f.Marketplaces {
		if rec.Name != "" && rec.Source != "" {
			cfg.marketplaces[rec.Name] = rec.Source
		}
	}
	for name, vals := range f.PluginUserConfig {
		if name == "" || len(vals) == 0 {
			continue
		}
		cfg.pluginConfigs[name] = copyAnyMap(vals)
	}
	for _, def := range f.Subagents {
		norm, err := normalizeSubagentDef(def)
		if err != nil {
			log.Warn("config: skip invalid subagent definition", "name", def.Name, "error", err)
			continue
		}
		cfg.subagents[norm.Name] = cloneSubagentDef(norm)
	}
	cfg.smtp = f.SMTP
	cfg.smtp.Port = normalizeSMTPPort(cfg.smtp.Port) // 默认隐式 TLS 端口 465
	cfg.sensitiveWord = f.SensitiveWord
	cfg.webSearch = normalizeWebSearch(f.WebSearch)
	cfg.timezone = normalizeTimezone(f.Timezone)
	cfg.scriptHooks = normalizeScriptHooks(f.Hooks, log)
	if raw := strings.TrimSpace(f.Timezone); raw != "" && cfg.timezone == "" {
		log.Warn("config: invalid timezone, fallback to system local", "timezone", raw)
	}
	if fixedActive && !degraded {
		if err := cfg.save(); err != nil {
			log.Warn("config: fixed active model persist failed", "error", err)
		}
	}
	return cfg
}

// Path 返回配置文件路径。
func (c *Config) Path() string { return c.path }

// LoadDegraded 报告启动加载是否降级（读取/解析失败），以及原因。
// UI 据此提示用户修复文件后再保存，而不是让用户以为「保存成功」。
func (c *Config) LoadDegraded() (bool, string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.loadDegraded, c.degradedReason
}

// save 把当前状态落盘（调用方必须已持有写锁）。
// 走 fileutil 的 0600 + 原子写：含明文 API Key，不能让同机其他用户读到，
// 进程中途崩溃也不会留下截断的半份配置。
// 返回写盘错误，供上层给用户真实的「保存成功/失败」回执
// （落盘失败时内存值已更新，与磁盘短暂不一致）。
func (c *Config) save() error {
	// 加载失败时内存里是默认配置：写盘等于静默清空用户原有密钥、
	// SMTP 密码与权限配置。此时宁可让保存失败，也不能覆盖现场。
	if c.loadDegraded {
		return fmt.Errorf("配置加载失败（%s），已阻止写盘以免覆盖原文件；请修复后重启应用", c.degradedReason)
	}
	var f fileConfig
	f.Model.Active = c.active
	f.Model.Models = make([]ModelConfig, len(c.models))
	for i, m := range c.models {
		mc := cloneModelConfig(m)
		if mc.Keychain {
			mc.APIKey = "" // 密钥由钥匙串持有，配置文件不落明文
		}
		f.Model.Models[i] = mc
	}
	f.MCPServers = make(map[string]MCPServerConfig, len(c.mcpServers))
	for name, sc := range c.mcpServers {
		f.MCPServers[name] = *sc
	}
	for n := range c.disabledTools {
		f.DisabledTools = append(f.DisabledTools, n)
	}
	sort.Strings(f.DisabledTools)
	for n := range c.disabledSkills {
		f.DisabledSkills = append(f.DisabledSkills, n)
	}
	sort.Strings(f.DisabledSkills)
	f.Permissions = copyPermissions(c.permissions)
	f.SMTP = c.smtp
	f.SensitiveWord = c.sensitiveWord
	f.WebSearch = c.webSearch
	f.Timezone = c.timezone
	f.Hooks = copyScriptHooks(c.scriptHooks)
	f.Theme = c.theme
	f.Language = c.language
	f.UpdateSource = c.updateSource
	f.MemoryEnabled = c.memoryEnabled
	f.UtilityModel = c.utilityModel
	f.SubagentModel = c.subagentModel
	if c.defaultSubagent.Description != "" || c.defaultSubagent.Prompt != "" ||
		len(c.defaultSubagent.Tools) > 0 || c.defaultSubagent.MaxTurns > 0 ||
		len(c.defaultSubagent.MCPServers) > 0 {
		d := cloneDefaultSubagentConfig(c.defaultSubagent)
		f.DefaultSubagent = &d
	}
	f.FallbackModels = append([]string(nil), c.fallbackModels...)
	if len(c.sessionModels) > 0 {
		f.SessionModels = make(map[string]string, len(c.sessionModels))
		for sid, mname := range c.sessionModels {
			f.SessionModels[sid] = mname
		}
	}
	for n := range c.enabledPlugins {
		f.EnabledPlugins = append(f.EnabledPlugins, n)
	}
	sort.Strings(f.EnabledPlugins)
	for name, source := range c.marketplaces {
		f.Marketplaces = append(f.Marketplaces, MarketplaceRecord{Name: name, Source: source})
	}
	sort.Slice(f.Marketplaces, func(i, j int) bool { return f.Marketplaces[i].Name < f.Marketplaces[j].Name })
	if len(c.pluginConfigs) > 0 {
		f.PluginUserConfig = make(map[string]map[string]any, len(c.pluginConfigs))
		for name, vals := range c.pluginConfigs {
			if len(vals) > 0 {
				f.PluginUserConfig[name] = copyAnyMap(vals)
			}
		}
	}
	if len(c.subagents) > 0 {
		f.Subagents = make([]SubagentDef, 0, len(c.subagents))
		for _, def := range c.subagents {
			f.Subagents = append(f.Subagents, cloneSubagentDef(def))
		}
		sort.Slice(f.Subagents, func(i, j int) bool { return f.Subagents[i].Name < f.Subagents[j].Name })
	}

	buf, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return fileutil.WriteFile(c.path, buf)
}

// SensitiveWordEnabled 返回敏感词检测是否启用。
func (c *Config) SensitiveWordEnabled() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.sensitiveWord.Enabled
}

// SetSensitiveWordEnabled 更新敏感词检测开关并落盘。
func (c *Config) SetSensitiveWordEnabled(enabled bool) error {
	c.mu.Lock()
	snap := c.snapshotLocked()
	defer c.mu.Unlock()
	c.sensitiveWord.Enabled = enabled
	return c.saveOrRestore(snap)
}

// MemoryEnabled 返回记忆功能总开关（默认开启）。
func (c *Config) MemoryEnabled() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.memoryEnabled
}

// SetMemoryEnabled 更新记忆功能总开关并落盘。
func (c *Config) SetMemoryEnabled(enabled bool) error {
	c.mu.Lock()
	snap := c.snapshotLocked()
	defer c.mu.Unlock()
	c.memoryEnabled = enabled
	return c.saveOrRestore(snap)
}

// IsToolEnabled 返回内置工具是否启用（默认启用）。
func (c *Config) IsToolEnabled(name string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return !c.disabledTools[name]
}

// SetToolEnabled 设置内置工具开关并落盘。
func (c *Config) SetToolEnabled(name string, enabled bool) error {
	c.mu.Lock()
	snap := c.snapshotLocked()
	defer c.mu.Unlock()
	if enabled {
		delete(c.disabledTools, name)
	} else {
		c.disabledTools[name] = true
	}
	return c.saveOrRestore(snap)
}

// IsSkillEnabled 返回技能是否启用（默认启用）。
func (c *Config) IsSkillEnabled(name string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return !c.disabledSkills[name]
}

// SetSkillEnabled 设置技能开关并落盘。
func (c *Config) SetSkillEnabled(name string, enabled bool) error {
	c.mu.Lock()
	snap := c.snapshotLocked()
	defer c.mu.Unlock()
	if enabled {
		delete(c.disabledSkills, name)
	} else {
		c.disabledSkills[name] = true
	}
	return c.saveOrRestore(snap)
}
