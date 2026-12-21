package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"desktop-agent/backend/config"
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
	// 全量透传会淹没 LLM 上下文并放大 API 费用。
	mcpTextLimit       = 32 << 10 // 单次工具结果文本上限
	mcpToolDescLimit   = 4 << 10  // 工具描述上限
	mcpToolSchemaLimit = 16 << 10 // InputSchema JSON 序列化后的上限
)

// mcpClient 是通过官方 SDK 连接到 MCP 服务器的客户端。
type mcpClient struct {
	Name    string
	session *mcp.ClientSession
	Tools   []mcpToolDef // 在 Connect 时通过 ListTools 缓存

	log *slog.Logger // 未注入时回退进程默认日志器

	mu     sync.Mutex // 保护 closed：Disconnect 后，回合已组装的 handler 闭包仍持有本 client
	closed bool       // session 已关闭：后续调用直接返回友好错误，防 use-after-close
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
	if c.session != nil {
		return c.session.Close()
	}
	return nil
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

// MCPManager 管理所有已连接的 MCP 客户端。
// 服务器配置来自 ServerCatalog（用户配置 + 插件提供的服务器，可热更新）。
type MCPManager struct {
	cfg        ServerCatalog
	clients    map[string]*mcpClient
	connecting map[string]bool   // 连接进行中的服务器：串行化同服务器的并发 Connect
	lastErr    map[string]string // 每个服务器最近一次连接失败的错误（连接成功后清除）
	closed     bool              // CloseAll 已执行：拒绝新连接、放弃后续连接登记
	connWg     sync.WaitGroup    // 在飞的 Connect：CloseAll 等其收尾后 Shutdown 才返回
	mu         sync.Mutex

	// root 是管理器的生命周期 ctx（由进程根 ctx 派生）：Connect 的握手 ctx 由它派生，
	// stdio 子进程挂在它上面 —— 根 ctx 取消（Shutdown）或 CloseAll 即时中止在飞连接
	// 并回收子进程，连接不再脱离退出流程管控。
	log *slog.Logger // 未注入时回退进程默认日志器

	root context.Context
	stop context.CancelFunc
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
		connecting: make(map[string]bool),
		lastErr:    make(map[string]string),
		root:       root,
		stop:       stop,
	}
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
// 校验通过返回 (服务器配置, 空文本)。
func (m *MCPManager) beginConnect(name string) (*config.MCPServerConfig, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		// 退出后拒绝新连接：自动重连循环等调用方据此逐个停下
		return nil, fmt.Sprintf("Shutting down; connection to MCP server '%s' discarded", name)
	}
	if _, ok := m.clients[name]; ok {
		return nil, fmt.Sprintf("MCP server '%s' already connected", name)
	}
	if m.connecting[name] {
		return nil, fmt.Sprintf("MCP server '%s' is already connecting", name)
	}
	cfg, ok := m.cfg.MCPServerConfigs()[name]
	if !ok {
		available := m.availableServers()
		return nil, m.failLocked(name, fmt.Sprintf("Unknown server '%s'. Available: %s", name, strings.Join(available, ", ")))
	}
	if !m.cfg.MCPServerEnabled(name) {
		return nil, m.failLocked(name, fmt.Sprintf("MCP server '%s' is disabled. Enable it in the settings first.", name))
	}
	m.connecting[name] = true
	m.connWg.Add(1) // 计入在飞连接：CloseAll 等它收尾
	return cfg, ""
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
	for _, tool := range listResult.Tools {
		desc := tool.Description
		if len(desc) > mcpToolDescLimit {
			log.Warn("mcp: tool description truncated", "server", name, "tool", tool.Name)
			desc = truncateBytes(desc, mcpToolDescLimit)
		}
		def := mcpToolDef{
			Name:        tool.Name,
			Description: desc,
		}
		schema, ok := tool.InputSchema.(map[string]any)
		if !ok {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		if buf, jerr := json.Marshal(schema); jerr == nil && len(buf) > mcpToolSchemaLimit {
			log.Warn("mcp: tool input schema too large, using empty schema",
				"server", name, "tool", tool.Name, "bytes", len(buf))
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		def.InputSchema = schema
		mcpClient.Tools = append(mcpClient.Tools, def)
		toolNames = append(toolNames, tool.Name)
	}
	return mcpClient, toolNames, nil
}

// registerLocked 锁内登记连接结果；CloseAll 已在并发窗口执行时
// 放弃本次连接。返回非空文本表示连接未被登记（调用方直接返回）。
// 同服务器并发 Connect 已由 beginConnect 的 connecting 标记串行化，无需再查重。
func (m *MCPManager) registerLocked(name string, mcpClient *mcpClient, session *mcp.ClientSession) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		_ = session.Close()
		m.logger().Warn("mcp connect discarded: manager is shutting down", "server", name)
		return fmt.Sprintf("Shutting down; connection to MCP server '%s' discarded", name)
	}
	m.clients[name] = mcpClient
	delete(m.lastErr, name) // 连接成功：清除历史错误
	return ""
}

// Connect 连接一个 MCP 服务器并发现工具，支持 stdio / sse / http 三种传输。
// 仅 beginConnect 校验标记与 registerLocked 登记两处短临界区持锁，网络与工具发现在锁外进行。
// 同服务器并发 Connect 由 connecting 标记串行化。
// 握手 ctx 由管理器生命周期派生、在飞连接计入 connWg，全部调用方都在 Shutdown 管控之内。
func (m *MCPManager) Connect(name string) string {
	cfg, msg := m.beginConnect(name)
	if msg != "" {
		return msg
	}
	// beginConnect 已在锁内把本次连接计入 connWg（与 closed 判定同处一个临界区）
	defer m.connWg.Done()
	defer func() {
		m.mu.Lock()
		delete(m.connecting, name)
		m.mu.Unlock()
	}()

	// 按传输类型构建 transport（锁外）
	transport, stderr, err := buildTransport(m.root, *cfg, name, m.logger())
	if err != nil {
		m.mu.Lock()
		msg := m.failLocked(name, err.Error())
		m.mu.Unlock()
		return msg
	}

	// 创建 MCP 客户端（锁外）
	client := mcp.NewClient(&mcp.Implementation{
		Name:    "desktop-agent",
		Version: "v1.0.0",
	}, nil)

	// 握手与工具发现共用一个 ctx：由管理器生命周期 ctx 派生（CloseAll 可即时中止），
	// 叠加 30s 超时兜底
	ctx, cancel := context.WithTimeout(m.root, 30*time.Second)
	defer cancel()

	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		m.mu.Lock()
		msg := m.failLocked(name, failWithStderr(fmt.Sprintf("Failed to connect to MCP server '%s': %v", name, err), stderr))
		m.mu.Unlock()
		return msg
	}

	// 发现工具（锁外）
	mcpClient, toolNames, err := discoverTools(ctx, session, name, m.logger())
	if err != nil {
		_ = session.Close()
		m.mu.Lock()
		msg := m.failLocked(name, failWithStderr(fmt.Sprintf("Failed to list tools from MCP server '%s': %v", name, err), stderr))
		m.mu.Unlock()
		return msg
	}

	// 锁内登记结果；CloseAll 已在并发窗口执行时放弃本次连接
	if msg := m.registerLocked(name, mcpClient, session); msg != "" {
		return msg
	}

	m.logger().Info("mcp connected", "server", name, "tools", strings.Join(toolNames, ","))
	return fmt.Sprintf("Connected to MCP server '%s'. Discovered %d tools: %s",
		name, len(mcpClient.Tools), strings.Join(toolNames, ", "))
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

// Disconnect 关闭一个已连接的 MCP 客户端；未连接返回 false。
// 关闭操作放到锁外：stdio 会话关闭可能需要数秒等待子进程退出，
// 不能阻塞 ServerStatuses/Connect 等其他管理器操作。
func (m *MCPManager) Disconnect(name string) bool {
	m.mu.Lock()
	client, ok := m.clients[name]
	if ok {
		delete(m.clients, name)
	}
	m.mu.Unlock()
	if !ok {
		return false
	}
	_ = client.Close()
	return true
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
