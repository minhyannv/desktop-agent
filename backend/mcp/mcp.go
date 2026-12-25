package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"desktop-agent/backend/config"
	"desktop-agent/backend/keychain"
	logkit "desktop-agent/backend/logger"
	"desktop-agent/backend/safego"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// mcpToolDef 是 MCP 服务器声明的工具定义。
type mcpToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// mcpToolTimeout 是单次 MCP 工具调用的默认超时：服务器挂起时回合不至被永久拖死。
// 超时值取 120s——覆盖常见 MCP 工具（文件/搜索/浏览器类）的合理耗时上限；
// 用户 Stop 走回合 ctx 即时中断，与本超时互不依赖。
const (
	mcpToolTimeout = 120 * time.Second

	// 外部 MCP 服务返回的工具结果/描述/参数结构都不可信，
	// 全量透传会淹没 LLM 上下文并放大请求体积。
	mcpTextLimit          = 32 << 10  // 单次工具结果文本上限
	mcpToolDescLimit      = 4 << 10   // 工具描述上限
	mcpToolSchemaLimit    = 16 << 10  // InputSchema JSON 序列化后的上限
	mcpMaxToolsPerServer  = 256       // 单服务器工具数量上限（防恶意/异常服务撑爆工具池与上下文）
	mcpMaxToolNameLen     = 64        // OpenAI 兼容 function name 长度上限
	mcpMaxToolsTotalBytes = 512 << 10 // 单服务器工具描述+schema 总量上限
)

// mcpClient 是通过官方 SDK 连接到 MCP 服务器的客户端。
type mcpClient struct {
	Name    string
	session *mcp.ClientSession
	Tools   []mcpToolDef // 在 Connect 时通过 ListTools 缓存

	log    *slog.Logger       // 未注入时回退进程默认日志器
	cancel context.CancelFunc // 连接会话生命周期 ctx（SSE 等长连接随 Close/Disconnect 取消）

	mu       sync.Mutex // 保护 closed：Disconnect 后，回合已组装的 handler 闭包仍持有本 client
	closed   bool       // session 已关闭：后续调用直接返回友好错误，防 use-after-close
	stdioCmd *exec.Cmd  // 仅 stdio 传输非空：关闭会话后兜底回收残留孙进程
}

// logger 返回注入的日志器（未注入时回退进程默认日志器）。
func (c *mcpClient) logger() *slog.Logger { return logkit.Or(c.log) }

// CallTool 通过 SDK 调用 MCP 工具，返回文本结果。
// 取消语义：ctx 为回合 ctx（用户 Stop 即时中断），再叠加 mcpToolTimeout 兜底
// —— 服务器挂起时最迟 120s 返回错误，回合不被永久卡死。
func (c *mcpClient) CallTool(ctx context.Context, toolName string, args map[string]any) string {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		c.logger().Warn("mcp call on closed session", "server", c.Name, "tool", toolName)
		return fmt.Sprintf("MCP server '%s' is disconnected; reconnect it in Settings and retry.", c.Name)
	}
	c.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, mcpToolTimeout)
	defer cancel()
	result, err := c.session.CallTool(ctx, &mcp.CallToolParams{
		Name:      toolName,
		Arguments: args,
	})
	if err != nil {
		c.logger().Warn("mcp call failed", "server", c.Name, "tool", toolName, "error", err)
		return fmt.Sprintf("MCP error calling '%s': %v", toolName, err)
	}
	if result.IsError {
		c.logger().Warn("mcp tool error", "server", c.Name, "tool", toolName)
		return fmt.Sprintf("MCP tool '%s' returned error: %s", toolName, extractText(result.Content))
	}
	return extractText(result.Content)
}

// Close 关闭 MCP 客户端连接。
// 置位 closed 与关闭 session 在同一锁内完成：进行中的调用依赖回合 ctx/超时
// 自行返回（SDK 对已关闭 session 的调用返回 error，不会 panic 或挂起）。
func (c *mcpClient) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	if c.cancel != nil {
		c.cancel()
		c.cancel = nil
	}
	var err error
	if c.session != nil {
		err = c.session.Close()
	}
	// SDK 的 CommandTransport 只 SIGTERM/SIGKILL 主 PID：会话关闭后兜底清掉仍滞留在该进程组/树里的孙进程。
	if c.stdioCmd != nil {
		killStdioTree(c.stdioCmd)
	}
	return err
}

// truncateBytes 按字节上限截断字符串，且不切断 UTF-8 字符。
// 外部描述/输出的上限以字节计量，必须与截断口径一致，避免多字节文本超出预算。
func truncateBytes(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// extractText 从 CallToolResult.Content 中提取文本，并按总量截断。
func extractText(contents []mcp.Content) string {
	var parts []string
	total := 0
	truncated := false
	for _, content := range contents {
		var s string
		if tc, ok := content.(*mcp.TextContent); ok {
			s = tc.Text
		} else {
			s = fmt.Sprintf("[%T]", content)
		}
		room := mcpTextLimit - total
		if room <= 0 {
			truncated = true
			break
		}
		if len(s) > room {
			s = truncateBytes(s, room)
			truncated = true
		}
		parts = append(parts, s)
		total += len(s)
	}
	if truncated {
		parts = append(parts, "[MCP 输出已截断]")
	}
	return strings.Join(parts, "\n")
}

// ServerCatalog 是 MCP 管理器读取的服务器配置视图。
// 由组装根适配：用户配置的 mcpServers + 已启用插件声明的服务器（命名空间隔离）合并而成；
// *config.Config 本身实现该接口（只关心用户配置的服务器）。
type ServerCatalog interface {
	MCPServerConfigs() map[string]*config.MCPServerConfig
	MCPServerEnabled(name string) bool
	MCPServerDisabledTools(name string) map[string]bool
}

// serverOrigin 是可选能力：返回服务器由哪个插件提供（用户配置的服务器返回空串）。
// 仅用于状态快照展示，不要求所有 ServerCatalog 实现。
type serverOrigin interface {
	MCPServerOrigin(name string) string
}

// connectAttempt 是一次在飞 Connect 的代际令牌：Disconnect/新连接可取消它，
// 旧代际的失败/成功回写不得覆盖新代际状态。
type connectAttempt struct {
	ctx    context.Context
	cancel context.CancelFunc
}

// MCPManager 管理所有已连接的 MCP 客户端。
// 服务器配置来自 ServerCatalog（用户配置 + 插件提供的服务器，可热更新）。
type MCPManager struct {
	cfg        ServerCatalog
	clients    map[string]*mcpClient
	connecting map[string]*connectAttempt // 连接进行中的服务器：串行化并发 Connect、支持取消与代际校验
	lastErr    map[string]string          // 每个服务器最近一次连接失败的错误（连接成功后清除）
	closed     bool                       // CloseAll 已执行：拒绝新连接、放弃后续连接登记
	connWg     sync.WaitGroup             // 在飞的 Connect：CloseAll 等其收尾后 Shutdown 才返回
	mu         sync.Mutex

	// root 是管理器的生命周期 ctx（由进程根 ctx 派生）：Connect 的握手 ctx 由它派生，
	// stdio 子进程挂在它上面 —— 根 ctx 取消（Shutdown）或 CloseAll 即时中止在飞连接
	// 并回收子进程，连接不再脱离退出流程管控。
	log *slog.Logger // 未注入时回退进程默认日志器

	root context.Context
	stop context.CancelFunc

	secrets keychain.Store // OAuth 令牌持久化存储（由组装根注入）
	openURL func(string)   // 打开浏览器授权页的回调（由前端注入）
}

// logger 返回注入的日志器（未注入时回退进程默认日志器）。
func (m *MCPManager) logger() *slog.Logger { return logkit.Or(m.log) }

// closeAllWait 是 CloseAll 等待在飞连接收尾的兜底时长。
// ctx 取消后连接通常立即返回；但对端「接受连接却永不应答」时，SDK 的取消路径
// 实测约 5s 才返回，故兜底取 10s（与 Shutdown 里回合/cron 的兜底一致）以覆盖该情形。
const closeAllWait = 10 * time.Second

// NewMCPManager 创建 MCPManager，从 ServerCatalog 读取 MCP 服务器配置。
// *config.Config 满足 ServerCatalog：直接传 cfg 即只管理用户配置的服务器；
// 组装根可传入合并了插件服务器的适配器。
// root 为进程生命周期根 ctx（nil 时退化为 Background，仅测试使用）。
func NewMCPManager(cfg ServerCatalog, root context.Context, loggers ...*slog.Logger) *MCPManager {
	if root == nil {
		root = context.Background()
	}
	root, stop := context.WithCancel(root)
	return &MCPManager{
		cfg:        cfg,
		log:        logkit.Or(loggers...),
		clients:    make(map[string]*mcpClient),
		connecting: make(map[string]*connectAttempt),
		lastErr:    make(map[string]string),
		root:       root,
		stop:       stop,
	}
}

// SetSecretStore 注入 OAuth 令牌使用的密钥存储。
func (m *MCPManager) SetSecretStore(store keychain.Store) {
	m.mu.Lock()
	m.secrets = store
	m.mu.Unlock()
}

// SetURLOpener 注入打开外部授权页的回调（如前端 mygo.Shell.OpenExternal）。
func (m *MCPManager) SetURLOpener(fn func(string)) {
	m.mu.Lock()
	m.openURL = fn
	m.mu.Unlock()
}

// availableServers 返回已配置的 MCP 服务器名列表（排序）。
func (m *MCPManager) availableServers() []string {
	names := make([]string, 0)
	for name := range m.cfg.MCPServerConfigs() {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// failLocked 在已持锁时记录连接失败错误并返回该错误
// （每个失败分支统一走这里，供 UI 展示）。
func (m *MCPManager) failLocked(name, msg string) string {
	m.logger().Error("mcp connect failed", "server", name, "error", msg)
	m.lastErr[name] = msg
	return msg
}

// beginConnect 校验服务器可连性并标记 connecting（校验 + 标记一个临界区）：
// 已连接/连接中/未知/禁用时返回非空结果文本（调用方直接返回该文本），
// 校验通过返回 (服务器配置, 连接代际令牌, 空文本)。
func (m *MCPManager) beginConnect(name string) (*config.MCPServerConfig, *connectAttempt, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		// 退出后拒绝新连接：自动重连循环等调用方据此逐个停下
		return nil, nil, fmt.Sprintf("Shutting down; connection to MCP server '%s' discarded", name)
	}
	if _, ok := m.clients[name]; ok {
		return nil, nil, fmt.Sprintf("MCP server '%s' already connected", name)
	}
	if _, ok := m.connecting[name]; ok {
		return nil, nil, fmt.Sprintf("MCP server '%s' is already connecting", name)
	}
	cfg, ok := m.cfg.MCPServerConfigs()[name]
	if !ok {
		available := m.availableServers()
		return nil, nil, m.failLocked(name, fmt.Sprintf("Unknown server '%s'. Available: %s", name, strings.Join(available, ", ")))
	}
	if !m.cfg.MCPServerEnabled(name) {
		return nil, nil, m.failLocked(name, fmt.Sprintf("MCP server '%s' is disabled. Enable it in the settings first.", name))
	}
	// 连接 ctx 从管理器生命周期 ctx 派生并可由 Disconnect 单独取消；
	// 握手/工具发现由它派生超时，代际令牌用于清理与登记时校验本次连接仍有效。
	ctx, cancel := context.WithCancel(m.root)
	attempt := &connectAttempt{ctx: ctx, cancel: cancel}
	m.connecting[name] = attempt
	m.connWg.Add(1) // 计入在飞连接：CloseAll 等它收尾
	return cfg, attempt, ""
}

// discoverTools 通过 ListTools 发现工具并缓存定义（锁外）。
// 返回 (客户端, 工具名列表)；ListTools 失败由调用方拼 stderr 后走 fail。
func discoverTools(ctx context.Context, session *mcp.ClientSession, name string, log *slog.Logger) (*mcpClient, []string, error) {
	log = logkit.Or(log)
	listResult, err := session.ListTools(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	mcpClient := &mcpClient{
		Name:    name,
		session: session,
		log:     log,
	}
	var toolNames []string
	seen := make(map[string]bool, len(listResult.Tools))
	totalBytes := 0
	for _, tool := range listResult.Tools {
		if len(mcpClient.Tools) >= mcpMaxToolsPerServer {
			log.Warn("mcp: too many tools, extra tools ignored", "server", name, "limit", mcpMaxToolsPerServer)
			break
		}
		toolName := strings.TrimSpace(tool.Name)
		if toolName == "" || seen[toolName] {
			log.Warn("mcp: skip invalid or duplicate tool name", "server", name, "tool", tool.Name)
			continue
		}
		seen[toolName] = true
		desc := tool.Description
		if len(desc) > mcpToolDescLimit {
			log.Warn("mcp: tool description truncated", "server", name, "tool", toolName)
			desc = truncateBytes(desc, mcpToolDescLimit)
		}
		def := mcpToolDef{
			Name:        toolName,
			Description: desc,
		}
		schema, ok := tool.InputSchema.(map[string]any)
		if !ok {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		schemaBytes := 0
		if buf, jerr := json.Marshal(schema); jerr == nil {
			schemaBytes = len(buf)
			if len(buf) > mcpToolSchemaLimit {
				log.Warn("mcp: tool input schema too large, using empty schema",
					"server", name, "tool", toolName, "bytes", len(buf))
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
				schemaBytes = 0
			}
		}
		if totalBytes+len(desc)+schemaBytes > mcpMaxToolsTotalBytes {
			log.Warn("mcp: tool metadata budget exceeded, extra tools ignored", "server", name, "limit_bytes", mcpMaxToolsTotalBytes)
			break
		}
		totalBytes += len(desc) + schemaBytes
		def.InputSchema = schema
		mcpClient.Tools = append(mcpClient.Tools, def)
		toolNames = append(toolNames, toolName)
	}
	return mcpClient, toolNames, nil
}

// failAttemptLocked 记录一次连接失败：仅当前代际的尝试可写入 lastErr，
// 已取消/已被新连接取代的旧代际失败不得覆盖最新状态。
func (m *MCPManager) failAttemptLocked(name string, attempt *connectAttempt, msg string) string {
	m.logger().Error("mcp connect failed", "server", name, "error", msg)
	if attempt != nil && m.connecting[name] == attempt {
		m.lastErr[name] = msg
	}
	return msg
}

// discardAttemptLocked 清理仍在 map 中的指定代际尝试并释放其 ctx。
func (m *MCPManager) discardAttemptLocked(name string, attempt *connectAttempt) {
	if attempt == nil {
		return
	}
	if m.connecting[name] == attempt {
		delete(m.connecting, name)
	}
	attempt.cancel()
}

// registerLocked 锁内登记连接结果：管理器已关闭、代际已被 Disconnect 作废、
// 或服务器已从当前配置移除/禁用时，关闭 session 并放弃本次连接。
// 返回非空文本表示连接未被登记（调用方直接返回）。
func (m *MCPManager) registerLocked(name string, attempt *connectAttempt, mcpClient *mcpClient, session *mcp.ClientSession) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		_ = session.Close()
		m.logger().Warn("mcp connect discarded: manager is shutting down", "server", name)
		return fmt.Sprintf("Shutting down; connection to MCP server '%s' discarded", name)
	}
	if attempt == nil || m.connecting[name] != attempt {
		_ = session.Close()
		m.logger().Warn("mcp connect discarded: superseded by disconnect or newer attempt", "server", name)
		return fmt.Sprintf("Connection to MCP server '%s' was cancelled", name)
	}
	if sc, ok := m.cfg.MCPServerConfigs()[name]; !ok || sc == nil || !m.cfg.MCPServerEnabled(name) {
		_ = session.Close()
		m.logger().Warn("mcp connect discarded: server no longer configured or enabled", "server", name)
		return fmt.Sprintf("MCP server '%s' is no longer configured or enabled; connection discarded", name)
	}
	m.clients[name] = mcpClient
	delete(m.lastErr, name) // 连接成功：清除历史错误
	return ""
}

// Connect 连接一个 MCP 服务器并发现工具（非交互，后台重连/启用自动连接使用）。
// 返回空串表示连接成功（工具列表记日志并经状态快照查询）；非空为失败原因。
// OAuth 服务器在缺少有效令牌时不会弹浏览器，而是返回需在设置页点击「授权并连接」的提示。
func (m *MCPManager) Connect(name string) string {
	return m.connect(name, false)
}

// ConnectInteractive 与 Connect 相同，但允许用户显式触发 OAuth 浏览器授权
// （由 UI 点击连接/授权按钮调用）。
func (m *MCPManager) ConnectInteractive(name string) string {
	return m.connect(name, true)
}

// connect 仅 beginConnect 校验标记与 registerLocked 登记两处短临界区持锁，
// 网络与工具发现在锁外进行。同服务器并发 Connect 由 connecting 标记串行化。
// 握手 ctx 由管理器生命周期派生、在飞连接计入 connWg，全部调用方都在 Shutdown 管控之内。
func (m *MCPManager) connect(name string, interactive bool) string {
	cfg, attempt, msg := m.beginConnect(name)
	if msg != "" {
		return msg
	}
	// beginConnect 已在锁内把本次连接计入 connWg（与 closed 判定同处一个临界区）
	defer m.connWg.Done()
	registered := false
	defer func() {
		m.mu.Lock()
		if m.connecting[name] == attempt {
			delete(m.connecting, name)
		}
		if !registered {
			attempt.cancel()
		}
		m.mu.Unlock()
	}()

	m.mu.Lock()
	secrets := m.secrets
	openURL := m.openURL
	m.mu.Unlock()
	oauth, err := newMCPOAuth(*cfg, name, secrets, openURL, interactive, m.logger())
	if err != nil {
		m.mu.Lock()
		msg := m.failAttemptLocked(name, attempt, err.Error())
		m.mu.Unlock()
		return msg
	}
	if oauth != nil {
		// 授权窗口只在本次 Connect 期间开放；返回后关闭本地回调监听，
		// 后续连接（含后台/定时任务里的 401）不会意外弹出浏览器。
		defer oauth.Close()
	}

	// 按传输类型构建 transport（锁外）；stdio 子进程挂在管理器生命周期 ctx 上。
	transport, stderr, err := buildTransportWithOAuth(m.root, *cfg, name, oauth, m.logger())
	if err != nil {
		m.mu.Lock()
		msg := m.failAttemptLocked(name, attempt, err.Error())
		m.mu.Unlock()
		return msg
	}

	// 创建 MCP 客户端（锁外）
	client := mcp.NewClient(&mcp.Implementation{
		Name:    "desktop-agent",
		Version: "v1.0.0",
	}, nil)

	// attempt.ctx 是整条连接的生命周期 ctx（Disconnect/CloseAll 取消）；SSE 等长连接会
	// 持有 Connect 传入的 ctx，连接成功后不能在 Connect 返回时 cancel，否则长连接立即断开。
	// 握手/发现工具各自叠加 30s 超时；超时通过定时器取消 attempt.ctx 兜底卡死握手。
	// 交互式 OAuth 授权需要用户在浏览器中操作，放宽整段握手超时。
	handshakeTimeout := 30 * time.Second
	if interactive && oauth != nil {
		handshakeTimeout = oauthInteractiveTimeout
	}
	var connected atomic.Bool
	timer := time.AfterFunc(handshakeTimeout, func() {
		if !connected.Load() {
			attempt.cancel()
		}
	})
	session, err := client.Connect(attempt.ctx, transport, nil)
	connected.Store(true)
	timer.Stop()
	if err != nil {
		m.mu.Lock()
		msg := m.failAttemptLocked(name, attempt, failWithStderr(fmt.Sprintf("Failed to connect to MCP server '%s': %v", name, err), stderr))
		m.mu.Unlock()
		return msg
	}

	// 发现工具（锁外）：独立 30s 超时，不让发现阶段卡死，也不影响连接生命周期。
	discoverCtx, discoverCancel := context.WithTimeout(attempt.ctx, 30*time.Second)
	mcpClient, toolNames, err := discoverTools(discoverCtx, session, name, m.logger())
	discoverCancel()
	if err != nil {
		_ = session.Close()
		m.mu.Lock()
		msg := m.failAttemptLocked(name, attempt, failWithStderr(fmt.Sprintf("Failed to list tools from MCP server '%s': %v", name, err), stderr))
		m.mu.Unlock()
		return msg
	}
	mcpClient.cancel = attempt.cancel
	if ct, ok := transport.(*mcp.CommandTransport); ok {
		mcpClient.stdioCmd = ct.Command
	}

	// 锁内登记结果；关闭/代际失效/服务器已禁用时放弃本次连接
	if msg := m.registerLocked(name, attempt, mcpClient, session); msg != "" {
		return msg
	}
	registered = true

	m.logger().Info("mcp connected", "server", name, "tools", strings.Join(toolNames, ","))
	return ""
}

// ConnectedServers 返回已连接的 MCP 服务器名列表（排序）。
func (m *MCPManager) ConnectedServers() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var names []string
	for name := range m.clients {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// MCPServerStatus 是一个 MCP 服务器的状态快照（UI 展示用）。
type MCPServerStatus struct {
	Name      string
	Transport string // 传输类型：stdio / sse / http
	Endpoint  string // 展示用端点：stdio 为命令，sse/http 为 URL
	AuthType  string // 认证方式：none / oauth
	Enabled   bool   // 是否启用
	Connected bool
	Plugin    string // 提供该服务器的插件名；用户自行配置的服务器为空
	ToolCount int
	ToolNames []string        // 已发现的工具名（连接后填充）
	ToolDis   map[string]bool // 该服务器内被禁用的工具名集合
	LastError string          // 最近一次连接失败的错误（成功后清除）
}

// ServerStatuses 返回全部已配置 MCP 服务器的状态（按名称排序）。
func (m *MCPManager) ServerStatuses() []MCPServerStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	configs := m.cfg.MCPServerConfigs()
	statuses := make([]MCPServerStatus, 0, len(configs))
	for name, cfg := range configs {
		st := MCPServerStatus{
			Name:      name,
			Transport: cfg.Transport,
			Endpoint:  cfg.Command,
			AuthType:  config.NormalizeMCPAuthType(cfg.AuthType),
			Enabled:   cfg.Enabled,
		}
		if cfg.Transport != config.TransportStdio {
			st.Endpoint = cfg.URL
		}
		st.ToolDis = m.cfg.MCPServerDisabledTools(name)
		if origin, ok := m.cfg.(serverOrigin); ok {
			st.Plugin = origin.MCPServerOrigin(name)
		}
		if client, ok := m.clients[name]; ok {
			st.Connected = true
			st.ToolCount = len(client.Tools)
			for _, t := range client.Tools {
				st.ToolNames = append(st.ToolNames, t.Name)
			}
		}
		st.LastError = m.lastErr[name]
		statuses = append(statuses, st)
	}
	sort.Slice(statuses, func(i, j int) bool { return statuses[i].Name < statuses[j].Name })
	return statuses
}

// Disconnect 关闭一个已连接的 MCP 客户端并取消其正在进行的连接尝试。
// 未连接且无在飞连接时返回 false。
// 关闭操作放到锁外：stdio 会话关闭可能需要数秒等待子进程退出，
// 不能阻塞 ServerStatuses/Connect 等其他管理器操作。
func (m *MCPManager) Disconnect(name string) bool {
	m.mu.Lock()
	client, connected := m.clients[name]
	if connected {
		delete(m.clients, name)
	}
	attempt, connecting := m.connecting[name]
	if connecting {
		// 先移出 connecting 并取消，使新连接可立即开始；
		// 旧代际在 registerLocked/失败回写时均会因代际不匹配被丢弃。
		delete(m.connecting, name)
		if attempt != nil && attempt.cancel != nil {
			attempt.cancel()
		}
	}
	m.mu.Unlock()
	if connected {
		_ = client.Close()
	}
	return connected || connecting
}

// CloseAll 关闭所有已连接的 MCP 客户端，并收尾在飞的连接：
// 取消连接 ctx（中止握手、回收其 stdio 子进程）后等待在飞 Connect 返回
// （带兜底超时），此后不再接受新连接。Shutdown 末尾调用，返回时不留 MCP 子进程。
func (m *MCPManager) CloseAll() {
	m.mu.Lock()
	m.closed = true
	m.stop() // 中止在飞连接：握手立即失败，其 stdio 子进程随之被回收
	clients := make([]*mcpClient, 0, len(m.clients))
	for _, client := range m.clients {
		clients = append(clients, client)
	}
	m.clients = make(map[string]*mcpClient)
	m.mu.Unlock()

	// 关闭放到锁外并并发执行：多个无响应 stdio 服务器的 Close 各自阻塞等待退出，
	// 串行会累加耗时并卡住状态查询。
	var closeWg sync.WaitGroup
	for _, client := range clients {
		closeWg.Add(1)
		safego.Go("mcp.closeClient", func() {
			defer closeWg.Done()
			_ = client.Close()
		})
	}
	closeWg.Wait()

	// 等在飞 Connect 收尾（失败分支要回锁记状态，不能在锁内等）。
	// ctx 已取消，正常立即返回；超时仅防御传输层关闭阻塞。
	done := make(chan struct{})
	safego.Go("mcp.closeWait", func() {
		m.connWg.Wait()
		close(done)
	})
	select {
	case <-done:
	case <-time.After(closeAllWait):
		m.logger().Warn("mcp: timed out waiting for in-flight connects on shutdown")
	}
}
