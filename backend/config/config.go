package config

// 配置中心（Config）
// 文件为主（默认 ~/.desktop-agent/config.json，随数据根隔离），不读环境变量。
// 持久化：模型列表 / MCP 服务器 / 工具开关 / 技能开关 / 工具审批配置 / SMTP 配置。
// 含 API Key，统一走 fileutil 的 0600 + 原子写；所有 Set* 方法
// 更新内存状态后立即落盘并返回写盘错误。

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
)

// SMTPConfig 是 SMTP 发信配置（持久化于 config.json 的 smtp 段）。
// 配置类型归配置域：发信器（mailer）消费此类型，而非配置持有发信包的类型。
type SMTPConfig struct {
	Enabled  bool   `json:"enabled"`
	Host     string `json:"host"`               // SMTP 服务器，如 smtp.qq.com
	Port     int    `json:"port"`               // 端口：465 走隐式 TLS，其余走 STARTTLS
	User     string `json:"user"`               // 登录账号（通常是完整邮箱）
	Password string `json:"password"`           // 登录密码 / 授权码
	From     string `json:"from"`               // 发件人邮箱（留空时回退到 User）
	NotifyTo string `json:"notifyTo,omitempty"` // 定时任务运行结果通知收件人（留空时回退到发件人）
}

// EnabledConfigured 报告配置是否可用于发信（显式启用 + 服务器/端口/账号/密码齐备）。
func (c SMTPConfig) EnabledConfigured() bool {
	return c.Enabled && strings.TrimSpace(c.Host) != "" &&
		strings.TrimSpace(c.User) != "" && c.Password != "" && c.Port > 0
}

// FromAddress 返回实际发件人地址：From 为空时回退到登录账号。
func (c SMTPConfig) FromAddress() string {
	if f := strings.TrimSpace(c.From); f != "" {
		return f
	}
	return strings.TrimSpace(c.User)
}

// NotifyAddress 返回定时任务运行结果通知的收件人：
// 优先 NotifyTo，留空回退到发件人自己；两者都空时返回空串（视为未配置）。
func (c SMTPConfig) NotifyAddress() string {
	if to := strings.TrimSpace(c.NotifyTo); to != "" {
		return to
	}
	return c.FromAddress()
}

// SensitiveWordConfig 敏感词检测配置。
type SensitiveWordConfig struct {
	Enabled bool `json:"enabled"` // 开启后：用户输入命中敏感词即拦截返回
}

// 联网搜索后端的取值（webSearch 段的 provider）。
const (
	WebSearchProviderDuckDuckGo = "duckduckgo" // 抓取 html.duckduckgo.com，无需 Key
	WebSearchProviderBrave      = "brave"      // Brave Search API，需要 Subscription Token
	WebSearchProviderTavily     = "tavily"     // Tavily Search API，需要 API Key
)

// 联网搜索的结果数默认值与上限（webSearch 段的 maxResults）。
const (
	defaultWebSearchResults = 5
	maxWebSearchResults     = 10
)

// WebSearchConfig 是 web_search 工具的配置（持久化于 config.json 的 webSearch 段）。
// Provider 决定走哪个后端；Brave/Tavily 的 Key 留空时该后端不可用。
type WebSearchConfig struct {
	Provider     string `json:"provider"`               // 后端：duckduckgo（默认）/ brave / tavily
	BraveAPIKey  string `json:"braveApiKey,omitempty"`  // Brave Search 的 X-Subscription-Token
	TavilyAPIKey string `json:"tavilyApiKey,omitempty"` // Tavily 的 API Key
	MaxResults   int    `json:"maxResults"`             // 单次返回结果数（默认 5，上限 10）
}

// defaultWebSearchConfig 返回联网搜索的默认配置：DuckDuckGo 零配置可用。
func defaultWebSearchConfig() WebSearchConfig {
	return WebSearchConfig{Provider: WebSearchProviderDuckDuckGo, MaxResults: defaultWebSearchResults}
}

// normalizeWebSearch 规范化联网搜索配置：未知 provider 回退 DuckDuckGo，
// Key 去首尾空白，结果数落在 [1, maxWebSearchResults] 区间。
func normalizeWebSearch(c WebSearchConfig) WebSearchConfig {
	c.Provider = strings.ToLower(strings.TrimSpace(c.Provider))
	switch c.Provider {
	case WebSearchProviderBrave, WebSearchProviderTavily, WebSearchProviderDuckDuckGo:
	default:
		c.Provider = WebSearchProviderDuckDuckGo
	}
	c.BraveAPIKey = strings.TrimSpace(c.BraveAPIKey)
	c.TavilyAPIKey = strings.TrimSpace(c.TavilyAPIKey)
	if c.MaxResults <= 0 {
		c.MaxResults = defaultWebSearchResults
	}
	if c.MaxResults > maxWebSearchResults {
		c.MaxResults = maxWebSearchResults
	}
	return c
}

// 工具审批模式的取值（permissions 段）。
// 直接复用 hooks 的审批模式常量，避免同一套取值在配置与执行两处各写一份。
const (
	PermissionAsk     = string(hooks.ModeAsk)     // 每次审批：每次调用都弹窗确认，仅可「允许一次」
	PermissionSession = string(hooks.ModeSession) // 本会话审批：当前会话内同一审批对象确认一次，之后免确认
	PermissionAllow   = string(hooks.ModeAllow)   // 无需审批：直接放行
)

// 审批配置的全局对象键（SetPermission 的 target 取值）。
// 按工具的审批用工具名作 target（MCP 工具为 mcp__服务器__工具 完整名）。
const (
	PermissionTargetDefault          = "default"           // 默认审批模式（未单独配置的工具）
	PermissionTargetOutsideWorkspace = "outside_workspace" // 越过工作区（文件工具路径、bash 的 cp/mv/重定向目标）
)

// PermissionsConfig 是工具审批配置（持久化于 config.json 的 permissions 段）。
// 每次工具调用按「工具名 → Tools 覆盖，否则 Default」取审批模式；
// 调用触及工作区外路径时，额外按 OutsideWorkspace 单独审批。
type PermissionsConfig struct {
	Default          string            `json:"default"`          // 默认审批模式
	Tools            map[string]string `json:"tools,omitempty"`  // 按工具名的审批模式覆盖（未列出的跟随 Default）
	OutsideWorkspace string            `json:"outsideWorkspace"` // 越过工作区的审批模式
}

// defaultPermissions 返回内置默认审批配置：只读与无外部副作用的工具免审批，
// 工作区内文件写入按会话审批一次，其余（bash / MCP / 定时任务 / 子代理等）每次审批。
func defaultPermissions() PermissionsConfig {
	return PermissionsConfig{
		Default:          PermissionAsk,
		OutsideWorkspace: PermissionAsk,
		Tools: map[string]string{
			"read_file":           PermissionAllow,
			"glob":                PermissionAllow,
			"list_skills":         PermissionAllow,
			"load_skill":          PermissionAllow,
			"load_skill_resource": PermissionAllow,
			"memory_read":         PermissionAllow, // 只读本用户自己的记忆库
			"list_schedule_tasks": PermissionAllow,
			"todo_write":          PermissionAllow,
			"compact":             PermissionAllow,
			"ask_user":            PermissionAllow, // 弹窗本身就是用户决策，不再叠一层权限确认
			"write_file":          PermissionSession,
			"edit_file":           PermissionSession,
			"web_fetch":           PermissionSession, // 每会话确认一次：URL 可能来自网页里的提示词注入
			"web_search":          PermissionSession, // 与 web_fetch 同属外发，会话确认一次
		},
	}
}

// validPermission 报告 mode 是否为合法审批模式取值。
func validPermission(mode string) bool {
	return mode == PermissionAsk || mode == PermissionSession || mode == PermissionAllow
}

// normalizePermissions 规范化审批配置：非法的模式取值回退为最严格的
// 每次审批，非法的工具条目直接丢弃；合法取值原样保留。
func normalizePermissions(p PermissionsConfig) PermissionsConfig {
	if !validPermission(p.Default) {
		p.Default = PermissionAsk
	}
	if !validPermission(p.OutsideWorkspace) {
		p.OutsideWorkspace = PermissionAsk
	}
	tools := make(map[string]string, len(p.Tools))
	for name, mode := range p.Tools {
		name = strings.TrimSpace(name)
		if name != "" && validPermission(mode) {
			tools[name] = mode
		}
	}
	p.Tools = tools
	return p
}

// MCP 传输类型常量。
const (
	TransportStdio = "stdio" // 本地子进程标准输入输出（默认）
	TransportSSE   = "sse"   // HTTP Server-Sent Events（远程传输）
	TransportHTTP  = "http"  // Streamable HTTP（远程传输）
)

// MCPServerConfig 描述一个 MCP 服务器的启动配置（可持久化）。
// stdio 传输使用 Command/Args/Env；sse/http 传输使用 URL 与 Headers。
type MCPServerConfig struct {
	Transport     string            `json:"transport,omitempty"`     // 传输类型：stdio（默认）/ sse / http
	URL           string            `json:"url,omitempty"`           // 远程服务器端点（sse/http 必填）
	Headers       map[string]string `json:"headers,omitempty"`       // 附加 HTTP 请求头（sse/http，如 Authorization）
	Command       string            `json:"command"`                 // 可执行文件路径或命令名（stdio）
	Args          []string          `json:"args,omitempty"`          // 命令参数（stdio）
	Env           []string          `json:"env,omitempty"`           // 环境变量（KEY=VALUE，stdio）
	Enabled       bool              `json:"enabled"`                 // 是否启用（禁用后不可连接、不参与工具池）
	DisabledTools []string          `json:"disabledTools,omitempty"` // 该服务器中被禁用的工具名（原始名）
}

// NormalizedTransport 返回规范化后的传输类型（空值视为 stdio）。
func (c MCPServerConfig) NormalizedTransport() string {
	switch c.Transport {
	case TransportSSE:
		return TransportSSE
	case TransportHTTP:
		return TransportHTTP
	default:
		return TransportStdio
	}
}

// ModelConfig 描述列表里的一个可切换模型。Name 既是显示名，也是发给 API 的
// model 参数。BaseURL / APIKey 必填：每个模型独占自己的连接参数，
// 同一个列表可以混用不同供应商的模型，互不共享。
type ModelConfig struct {
	Name    string `json:"name"`
	BaseURL string `json:"baseUrl"`
	APIKey  string `json:"apiKey"`
}

// modelFileConfig 是 config.json 中 model 段落的磁盘结构。
type modelFileConfig struct {
	Active string        `json:"active"`
	Models []ModelConfig `json:"models"`
}

// fileConfig 是 config.json 的磁盘结构。
type fileConfig struct {
	Model          modelFileConfig            `json:"model"`
	MCPServers     map[string]MCPServerConfig `json:"mcpServers"`
	DisabledTools  []string                   `json:"disabledTools"`
	DisabledSkills []string                   `json:"disabledSkills"`
	Permissions    PermissionsConfig          `json:"permissions"`             // 工具审批配置（默认模式 / 按工具覆盖 / 越过工作区）
	SMTP           SMTPConfig                 `json:"smtp"`                    // 定时任务邮件通知的 SMTP 配置（含明文密码，文件 0600）
	SensitiveWord  SensitiveWordConfig        `json:"sensitiveWord,omitempty"` // 敏感词检测配置
	WebSearch      WebSearchConfig            `json:"webSearch,omitempty"`     // 联网搜索配置
}

// Config 封装 agent.Agent 运行所需的全部配置，并提供运行时修改与持久化。
// LLM 连接字段（模型列表/选中项）为非导出字段：
// 写入一律通过 Set* 方法（写锁 + 落盘），读取一律通过 LLMInfo() 快照（读锁），
// 杜绝「写侧持锁、读侧裸读」的数据竞争。
type Config struct {
	mu   sync.RWMutex
	path string // 配置文件路径

	// 启动时配置读取/解析失败：内存里是默认配置，任何写盘都会覆盖
	// 用户原有的密钥 / SMTP 密码 / 权限配置，因此一律禁止 save 直到 Reload 成功。
	loadDegraded   bool
	degradedReason string

	models []ModelConfig // 可切换的模型列表（Name 唯一；BaseURL/APIKey 必填）
	active string        // 当前选中模型的 Name

	mcpServers     map[string]*MCPServerConfig // MCP 服务器配置（按名称索引）
	disabledTools  map[string]bool             // 被禁用的内置工具
	disabledSkills map[string]bool             // 被禁用的技能
	permissions    PermissionsConfig           // 工具审批配置（读写走锁；Tools 为独立副本）
	smtp           SMTPConfig                  // SMTP 邮件通知配置（含明文密码，读写走锁）
	sensitiveWord  SensitiveWordConfig         // 敏感词检测配置（读写走锁）
	webSearch      WebSearchConfig             // 联网搜索配置（读写走锁）
}

// LLMInfo 是当前选中模型的一致性快照。
// BaseURL / APIKey 是当前选中模型自己的连接参数（每模型必填，无继承）。
// Models 是全部可切换模型的副本，Model 即当前选中模型名。
type LLMInfo struct {
	Model   string
	BaseURL string // 当前选中模型的 API 地址
	APIKey  string // 当前选中模型的 API Key
	Models  []ModelConfig
}

// LLMInfo 返回当前 LLM 连接配置快照（读锁下读取，与 Set* 写入互斥）。
func (c *Config) LLMInfo() LLMInfo {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.llmInfoLocked()
}

// llmInfoLocked 在已持有读/写锁时构造快照。
func (c *Config) llmInfoLocked() LLMInfo {
	info := LLMInfo{
		Model:  c.active,
		Models: append([]ModelConfig(nil), c.models...),
	}
	for _, m := range c.models {
		if m.Name == c.active {
			info.BaseURL = m.BaseURL
			info.APIKey = m.APIKey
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
	return fileConfig{Permissions: defaultPermissions(), WebSearch: defaultWebSearchConfig()}
}

// LoadConfigFrom 加载配置：以 path 指向的文件为准（用户全部通过界面配置）。
// 生产入口传 ConfigPath(dataDir)，从而配置与其他用户数据同源、同隔离边界；
// 测试/多实例可直接传临时路径。配置文件不存在时写入默认配置；文件损坏时将
// 原文件备份为 config.json.corrupt 并以默认配置继续（避免下次落盘用默认值
// 静默覆盖用户配置）；审批配置取值非法时按最严格处理。
func LoadConfigFrom(path string) *Config {
	f := defaultFileConfig()
	fixedActive := false
	degraded, degradedReason := false, ""

	if data, err := os.ReadFile(path); err == nil {
		var disk fileConfig
		if uerr := json.Unmarshal(data, &disk); uerr != nil {
			// 损坏的配置文件：保留现场供用户手动恢复，当前进程用默认值
			// 备份含原文（可能有 Key），同样按 0600 原子写
			_ = fileutil.WriteFile(path+".corrupt", data)
			f = defaultFileConfig()
			degraded, degradedReason = true, "配置文件解析失败，原文已备份为 "+path+".corrupt"
		} else {
			// model 段：列表非空才采用（空列表 = 尚未配置模型，保持空、
			// 前端引导补齐）；其余字段仅在磁盘上出现时覆盖默认值。
			if len(disk.Model.Models) > 0 {
				f.Model = disk.Model
			}
			if disk.MCPServers != nil {
				f.MCPServers = disk.MCPServers
			}
			f.DisabledTools = disk.DisabledTools
			f.DisabledSkills = disk.DisabledSkills
			// permissions 段：逐项校验，非法取值回退为每次审批。
			f.Permissions = normalizePermissions(disk.Permissions)
			// SMTP 段：磁盘上存在即采用；端口默认值统一在构造 Config 后归一化一次。
			f.SMTP = disk.SMTP
			f.SensitiveWord = disk.SensitiveWord
			f.WebSearch = disk.WebSearch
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
		slog.Error("config: read failed, keep file untouched", "path", path, "error", err)
		degraded, degradedReason = true, fmt.Sprintf("配置文件读取失败（%v）：可能被占用或权限不足", err)
	}

	// 防御：选中项必须存在于列表（配置文件被手工改坏时给一个确定结果）。
	// 列表为空（首次运行尚未配置模型）时 active 留空，前端引导补齐。
	if len(f.Model.Models) > 0 && !hasModel(f.Model.Models, f.Model.Active) {
		f.Model.Active = f.Model.Models[0].Name
		fixedActive = true
	}

	cfg := &Config{
		path:           path,
		loadDegraded:   degraded,
		degradedReason: degradedReason,
		models:         append([]ModelConfig(nil), f.Model.Models...),
		active:         f.Model.Active,
		mcpServers:     make(map[string]*MCPServerConfig, len(f.MCPServers)),
		disabledTools:  make(map[string]bool, len(f.DisabledTools)),
		disabledSkills: make(map[string]bool, len(f.DisabledSkills)),
		permissions:    copyPermissions(f.Permissions),
	}
	for name, sc := range f.MCPServers {
		copyCfg := sc
		cfg.mcpServers[name] = &copyCfg
	}
	for _, n := range f.DisabledTools {
		cfg.disabledTools[n] = true
	}
	for _, n := range f.DisabledSkills {
		cfg.disabledSkills[n] = true
	}
	cfg.smtp = f.SMTP
	if cfg.smtp.Port == 0 {
		cfg.smtp.Port = 465 // 默认隐式 TLS 端口
	}
	cfg.sensitiveWord = f.SensitiveWord
	cfg.webSearch = normalizeWebSearch(f.WebSearch)
	if fixedActive {
		if err := cfg.save(); err != nil {
			slog.Warn("config: fixed active model persist failed", "error", err)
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

// Reload 在用户修复配置文件后重新加载并解除降级；文件仍不可读时返回错误，
// 绝不清除降级标志。复用 LoadConfigFrom 的完整校验逻辑，避免两套解析漂移。
func (c *Config) Reload() error {
	fresh := LoadConfigFrom(c.path)
	if bad, reason := fresh.LoadDegraded(); bad {
		return fmt.Errorf("%s", reason)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.models = append([]ModelConfig(nil), fresh.models...)
	c.active = fresh.active
	c.mcpServers = fresh.mcpServers
	c.disabledTools = fresh.disabledTools
	c.disabledSkills = fresh.disabledSkills
	c.permissions = copyPermissions(fresh.permissions)
	c.smtp = fresh.smtp
	c.sensitiveWord = fresh.sensitiveWord
	c.webSearch = fresh.webSearch
	c.loadDegraded, c.degradedReason = false, ""
	return nil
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
		return fmt.Errorf("配置加载失败（%s），已阻止写盘以免覆盖原文件；请修复后重试或重启", c.degradedReason)
	}
	var f fileConfig
	f.Model.Active = c.active
	f.Model.Models = append([]ModelConfig(nil), c.models...)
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

	buf, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return fileutil.WriteFile(c.path, buf)
}

// ---------------------------------------------------------------------------
// 模型列表
// ---------------------------------------------------------------------------

// hasModel 判断 name 是否存在于模型列表。
func hasModel(models []ModelConfig, name string) bool {
	for _, m := range models {
		if m.Name == name {
			return true
		}
	}
	return false
}

// normalizeModels 校验并规范化整份列表：去首尾空白、禁空名、禁重名，
// BaseURL 可选（不填默认 OpenAI 官方地址），APIKey 必填；
// active 为空时取第一个，active 不在列表里直接报错（避免选中一个无法调用的模型）。
// 返回新切片，不修改入参。
func normalizeModels(models []ModelConfig, active string) ([]ModelConfig, string, error) {
	out := make([]ModelConfig, 0, len(models))
	seen := make(map[string]bool, len(models))
	for _, m := range models {
		m.Name = strings.TrimSpace(m.Name)
		if m.Name == "" {
			return nil, "", fmt.Errorf("模型名称不能为空")
		}
		if seen[m.Name] {
			return nil, "", fmt.Errorf("模型名称重复：%s", m.Name)
		}
		seen[m.Name] = true
		m.BaseURL = strings.TrimSpace(m.BaseURL)
		m.APIKey = strings.TrimSpace(m.APIKey)
		if m.APIKey == "" {
			return nil, "", fmt.Errorf("模型 %s 缺少 API Key", m.Name)
		}
		out = append(out, m)
	}
	if len(out) == 0 {
		return nil, "", fmt.Errorf("至少保留一个模型")
	}
	if active == "" {
		active = out[0].Name
	}
	if !seen[active] {
		return nil, "", fmt.Errorf("当前模型 %q 不在列表中", active)
	}
	return out, active, nil
}

// SetActiveModel 切换当前模型；name 必须在列表中。
// 只改选中项，不动列表与密钥，供输入框左下角的模型选择器即时调用。
func (c *Config) SetActiveModel(name string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !hasModel(c.models, name) {
		return fmt.Errorf("模型 %q 不在配置列表中", name)
	}
	c.active = name
	return c.save()
}

// SetModels 整体替换模型列表并指定当前模型，落盘持久化。
// 「所见即所得」语义：前端草稿带完整值提交，APIKey 必填，
// BaseURL 可选（不填默认 OpenAI 官方地址）。
func (c *Config) SetModels(models []ModelConfig, active string) error {
	clean, wantActive, err := normalizeModels(models, active)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.models = clean
	c.active = wantActive
	return c.save()
}

// ---------------------------------------------------------------------------
// SMTP 邮件通知配置
// ---------------------------------------------------------------------------

// SMTPInfo 返回 SMTP 配置的线程安全副本。
func (c *Config) SMTPInfo() SMTPConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.smtp
}

// SetSMTP 更新 SMTP 配置并落盘。对地址/账号/密码等做 strip，端口非法时回退 465。
func (c *Config) SetSMTP(cfg SMTPConfig) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	cfg.Host = strings.TrimSpace(cfg.Host)
	cfg.User = strings.TrimSpace(cfg.User)
	cfg.Password = strings.TrimSpace(cfg.Password)
	cfg.From = strings.TrimSpace(cfg.From)
	cfg.NotifyTo = strings.TrimSpace(cfg.NotifyTo)
	if cfg.Port <= 0 || cfg.Port > 65535 {
		cfg.Port = 465
	}
	c.smtp = cfg
	return c.save()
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
	defer c.mu.Unlock()
	c.sensitiveWord.Enabled = enabled
	return c.save()
}

// WebSearchInfo 返回联网搜索配置的线程安全副本。
func (c *Config) WebSearchInfo() WebSearchConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.webSearch
}

// SetWebSearch 更新联网搜索配置并落盘；方向非法时回退 DuckDuckGo，
// 结果数收敛到允许区间（避免把无约束的数值直接透给后端）。
func (c *Config) SetWebSearch(cfg WebSearchConfig) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.webSearch = normalizeWebSearch(cfg)
	return c.save()
}

// ---------------------------------------------------------------------------
// 内置工具开关
// ---------------------------------------------------------------------------

// IsToolEnabled 返回内置工具是否启用（默认启用）。
func (c *Config) IsToolEnabled(name string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return !c.disabledTools[name]
}

// SetToolEnabled 设置内置工具开关并落盘。
func (c *Config) SetToolEnabled(name string, enabled bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if enabled {
		delete(c.disabledTools, name)
	} else {
		c.disabledTools[name] = true
	}
	return c.save()
}

// ---------------------------------------------------------------------------
// 技能开关
// ---------------------------------------------------------------------------

// IsSkillEnabled 返回技能是否启用（默认启用）。
func (c *Config) IsSkillEnabled(name string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return !c.disabledSkills[name]
}

// SetSkillEnabled 设置技能开关并落盘。
func (c *Config) SetSkillEnabled(name string, enabled bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if enabled {
		delete(c.disabledSkills, name)
	} else {
		c.disabledSkills[name] = true
	}
	return c.save()
}

// ---------------------------------------------------------------------------
// 工具审批配置
// ---------------------------------------------------------------------------

// copyPermissions 返回审批配置的深拷贝（Tools 为独立副本）。
func copyPermissions(p PermissionsConfig) PermissionsConfig {
	out := p
	out.Tools = make(map[string]string, len(p.Tools))
	for name, mode := range p.Tools {
		out.Tools[name] = mode
	}
	return out
}

// Permissions 返回工具审批配置的线程安全副本。
func (c *Config) Permissions() PermissionsConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return copyPermissions(c.permissions)
}

// ToolPermission 返回工具的审批模式：优先按工具名的显式配置，未配置时跟随默认模式。
// 权限 hook 对每次工具调用查询此值决定是否弹窗确认。
func (c *Config) ToolPermission(tool string) string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if mode, ok := c.permissions.Tools[tool]; ok {
		return mode
	}
	return c.permissions.Default
}

// SetPermission 更新一个审批对象的模式并落盘，下一回合的工具调用即时按新值判定。
// target 为 PermissionTargetDefault / PermissionTargetOutsideWorkspace 或工具名；
// mode 必须是合法审批模式；工具名 target 传空 mode 表示删除该工具的覆盖（改回跟随默认）。
func (c *Config) SetPermission(target, mode string) error {
	target = strings.TrimSpace(target)
	if target == "" {
		return fmt.Errorf("审批对象不能为空")
	}
	if mode != "" && !validPermission(mode) {
		return fmt.Errorf("非法的审批模式：%q", mode)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	switch target {
	case PermissionTargetDefault:
		if mode == "" {
			return fmt.Errorf("默认审批模式不能为空")
		}
		c.permissions.Default = mode
	case PermissionTargetOutsideWorkspace:
		if mode == "" {
			return fmt.Errorf("越过工作区的审批模式不能为空")
		}
		c.permissions.OutsideWorkspace = mode
	default:
		tools := copyPermissions(c.permissions).Tools
		if mode == "" {
			delete(tools, target)
		} else {
			tools[target] = mode
		}
		// 新建 map 而非原地改：Permissions() 的副本可能仍引用旧 map
		c.permissions.Tools = tools
	}
	return c.save()
}

// ---------------------------------------------------------------------------
// MCP 服务器
// ---------------------------------------------------------------------------

// MCPServerConfigs 返回全部 MCP 服务器配置的副本（按名称索引）。
// 切片字段（Args/Env/DisabledTools）一并深拷贝：浅拷贝共享底层数组，
// 写侧 SetMCPToolEnabled 重建列表时会污染读侧副本。
func (c *Config) MCPServerConfigs() map[string]*MCPServerConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make(map[string]*MCPServerConfig, len(c.mcpServers))
	for name, sc := range c.mcpServers {
		copyCfg := *sc
		copyCfg.Args = append([]string(nil), sc.Args...)
		copyCfg.Env = append([]string(nil), sc.Env...)
		copyCfg.DisabledTools = append([]string(nil), sc.DisabledTools...)
		out[name] = &copyCfg
	}
	return out
}

// MCPServerEnabled 返回 MCP 服务器是否启用（未配置视为禁用）。
func (c *Config) MCPServerEnabled(name string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	sc, ok := c.mcpServers[name]
	return ok && sc.Enabled
}

// MCPServerDisabledTools 返回指定 MCP 服务器中被禁用的工具名集合。
func (c *Config) MCPServerDisabledTools(server string) map[string]bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make(map[string]bool)
	if sc, ok := c.mcpServers[server]; ok {
		for _, t := range sc.DisabledTools {
			out[t] = true
		}
	}
	return out
}

// SetMCPServerEnabled 设置 MCP 服务器启用状态并落盘；服务器不存在返回错误。
func (c *Config) SetMCPServerEnabled(name string, enabled bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	sc, ok := c.mcpServers[name]
	if !ok {
		return fmt.Errorf("MCP 服务器不存在：%s", name)
	}
	sc.Enabled = enabled
	return c.save()
}

// SetMCPToolEnabled 设置服务器内单个 MCP 工具的启用状态并落盘。
// 服务器不存在或工具名为空时返回错误。
func (c *Config) SetMCPToolEnabled(server, tool string, enabled bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	sc, ok := c.mcpServers[server]
	if !ok {
		return fmt.Errorf("MCP 服务器不存在：%s", server)
	}
	if tool == "" {
		return fmt.Errorf("工具名不能为空")
	}
	disabled := make(map[string]bool, len(sc.DisabledTools))
	for _, t := range sc.DisabledTools {
		disabled[t] = true
	}
	if enabled {
		delete(disabled, tool)
	} else {
		disabled[tool] = true
	}
	// 新建切片而非复用旧底层数组：MCPServerConfigs 的副本可能仍引用
	// 旧数组，原位重建会从副本下方改动数据
	tools := make([]string, 0, len(disabled))
	for t := range disabled {
		tools = append(tools, t)
	}
	sort.Strings(tools)
	sc.DisabledTools = tools
	return c.save()
}

// SetMCPServer 新增或更新一个 MCP 服务器配置并落盘。
// transport 为空时视为 stdio；sse/http 必须提供 url，stdio 必须提供 command。
// 更新时保留现有 Enabled 状态（编辑 URL/命令等不应悄悄重新启用已禁用的服务器），
// 新建时默认启用。
func (c *Config) SetMCPServer(name string, sc MCPServerConfig) error {
	if name == "" {
		return fmt.Errorf("服务器名称不能为空")
	}
	if sc.NormalizedTransport() == TransportStdio {
		if sc.Command == "" {
			return fmt.Errorf("stdio 模式需要填写命令")
		}
	} else if sc.URL == "" {
		return fmt.Errorf("远程模式需要填写服务器 URL")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if existing, ok := c.mcpServers[name]; ok {
		sc.Enabled = existing.Enabled // 编辑：保留现有开关状态
	} else {
		sc.Enabled = true // 新建：默认启用
	}
	c.mcpServers[name] = &sc
	return c.save()
}

// RemoveMCPServer 删除一个 MCP 服务器配置并落盘；服务器不存在返回错误。
func (c *Config) RemoveMCPServer(name string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.mcpServers[name]; !ok {
		return fmt.Errorf("MCP 服务器不存在：%s", name)
	}
	delete(c.mcpServers, name)
	return c.save()
}
