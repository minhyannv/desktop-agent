package mcp

// MCP 子系统（backend.System 的 MCP 组件，官方 SDK）
// 使用 github.com/modelcontextprotocol/go-sdk 实现真实 MCP 客户端。
// MCPManager 管理多个 MCPClient，支持 stdio（本地子进程）与
// sse / http（远程端点）传输。

import (
	"context"
	"desktop-agent/backend/config"
	"desktop-agent/backend/safeenv"
	"desktop-agent/backend/safego"
	"desktop-agent/backend/textutil"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// MCPToolDef 是 MCP 服务器声明的工具定义。
type MCPToolDef struct {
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

// MCPClient 是通过官方 SDK 连接到 MCP 服务器的客户端。
type MCPClient struct {
	Name    string
	session *mcp.ClientSession
	Tools   []MCPToolDef // 在 Connect 时通过 ListTools 缓存

	mu     sync.Mutex // 保护 closed：Disconnect 后，回合已组装的 handler 闭包仍持有本 client
	closed bool       // session 已关闭：后续调用直接返回友好错误，防 use-after-close
}

// CallTool 通过 SDK 调用 MCP 工具，返回文本结果。
// 取消语义：ctx 为回合 ctx（用户 Stop 即时中断），再叠加 mcpToolTimeout 兜底
// —— 服务器挂起时最迟 120s 返回错误，回合不被永久卡死。
func (c *MCPClient) CallTool(ctx context.Context, toolName string, args map[string]any) string {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		slog.Warn("mcp call on closed session", "server", c.Name, "tool", toolName)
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
		slog.Warn("mcp call failed", "server", c.Name, "tool", toolName, "error", err)
		return fmt.Sprintf("MCP error calling '%s': %v", toolName, err)
	}
	if result.IsError {
		slog.Warn("mcp tool error", "server", c.Name, "tool", toolName)
		return fmt.Sprintf("MCP tool '%s' returned error: %s", toolName, extractText(result.Content))
	}
	return extractText(result.Content)
}

// Close 关闭 MCP 客户端连接。
// 置位 closed 与关闭 session 在同一锁内完成：进行中的调用依赖回合 ctx/超时
// 自行返回（SDK 对已关闭 session 的调用返回 error，不会 panic 或挂起）。
func (c *MCPClient) Close() error {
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
			s = textutil.TruncateStr(s, room)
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

// stderrCap 是 stdio 子进程 stderr 有界缓冲的上限：超限丢头部保尾部
// （尾部通常是崩溃前的最后几行诊断）。
const stderrCap = 8 * 1024

// stderrBuf 是 stdio MCP 子进程 stderr 的有界缓冲。
// 服务器启动失败时，Node/Python 等运行时的诊断信息全部写往 stderr，
// 不接管就全部被丢弃，UI 只能看到 SDK 的「连接失败」，无法排障。
type stderrBuf struct {
	mu   sync.Mutex
	data []byte
}

// Write 实现 io.Writer（exec.Command.Stderr）。
func (b *stderrBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.data = append(b.data, p...)
	if len(b.data) > stderrCap {
		b.data = b.data[len(b.data)-stderrCap:]
	}
	return len(p), nil
}

// tail 返回缓冲内容（已是最近 stderrCap 字节）；nil 接收者返回空串。
func (b *stderrBuf) tail() string {
	if b == nil {
		return ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.data)
}

// uniqueToolName 在 taken 中为 base 登记唯一名：撞名时追加 -2/-3… 确定性
// 序号后缀，保证工具名 → handler 映射单射且跨调用可复现。
func uniqueToolName(base string, taken map[string]bool) string {
	if !taken[base] {
		taken[base] = true
		return base
	}
	for i := 2; ; i++ {
		candidate := fmt.Sprintf("%s-%d", base, i)
		if !taken[candidate] {
			taken[candidate] = true
			return candidate
		}
	}
}

// MCPManager 管理所有已连接的 MCP 客户端。
// 服务器配置来自 config.Config（可持久化、可热更新），不再硬编码。
type MCPManager struct {
	cfg        *config.Config
	clients    map[string]*MCPClient
	connecting map[string]bool   // 连接进行中的服务器：串行化同服务器的并发 Connect
	lastErr    map[string]string // 每个服务器最近一次连接失败的错误（连接成功后清除）
	closed     bool              // CloseAll 已执行：拒绝新连接、放弃后续连接登记
	connWg     sync.WaitGroup    // 在飞的 Connect：CloseAll 等其收尾后 Shutdown 才返回
	mu         sync.Mutex

	// root 是管理器的生命周期 ctx（由进程根 ctx 派生）：Connect 的握手 ctx 由它派生，
	// stdio 子进程挂在它上面 —— 根 ctx 取消（Shutdown）或 CloseAll 即时中止在飞连接
	// 并回收子进程，连接不再脱离退出流程管控。
	root context.Context
	stop context.CancelFunc
}

// closeAllWait 是 CloseAll 等待在飞连接收尾的兜底时长。
// ctx 取消后连接通常立即返回；但对端「接受连接却永不应答」时，SDK 的取消路径
// 实测约 5s 才返回，故兜底取 10s（与 Shutdown 里回合/cron 的兜底一致）以覆盖该情形。
const closeAllWait = 10 * time.Second

// NewMCPManager 创建 MCPManager，从配置中心读取 MCP 服务器配置。
// root 为进程生命周期根 ctx（nil 时退化为 Background，仅测试使用）。
func NewMCPManager(cfg *config.Config, root context.Context) *MCPManager {
	if root == nil {
		root = context.Background()
	}
	root, stop := context.WithCancel(root)
	return &MCPManager{
		cfg:        cfg,
		clients:    make(map[string]*MCPClient),
		connecting: make(map[string]bool),
		lastErr:    make(map[string]string),
		root:       root,
		stop:       stop,
	}
}

// AvailableServers 返回已配置的 MCP 服务器名列表（排序）。
func (m *MCPManager) AvailableServers() []string {
	names := make([]string, 0)
	for name := range m.cfg.MCPServerConfigs() {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

var disallowedChars = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

// normalizeMCPName 把非 [a-zA-Z0-9_-] 替换为下划线。
func normalizeMCPName(name string) string {
	return disallowedChars.ReplaceAllString(name, "_")
}

// buildTransport 按配置构建 MCP 传输层（stdio / sse / http 三分支），
// 返回 (传输, stdio 子进程的 stderr 缓冲, 错误)。
// stdio 分支接管子进程 stderr（启动失败的全部诊断信息不再被丢弃，
// 由失败分支拼进返回给 UI 的错误文本），父环境打底合并用户配置
// 环境变量；sse / http 分支把配置的 Headers 注入每个 HTTP 请求
// （go-sdk 未暴露 Header 字段，经 RoundTripper 包装实现），
// 无 stderr，返回 nil。
// ctx 为管理器的生命周期 ctx（不是单次握手的 30s 超时 ctx —— 连接成功后
// session 会超出 Connect 的生命周期，绑到握手超时上会把在线子进程杀掉）：
// ctx 结束（Shutdown、CloseAll）时 stdio 子进程即被回收，不会在父进程退出后成为孤儿。
func buildTransport(ctx context.Context, cfg config.MCPServerConfig, name string) (mcp.Transport, *stderrBuf, error) {
	switch cfg.NormalizedTransport() {
	case config.TransportSSE:
		if cfg.URL == "" {
			return nil, nil, fmt.Errorf("MCP server '%s' (sse) has no URL configured", name)
		}
		return &mcp.SSEClientTransport{
			Endpoint:   cfg.URL,
			HTTPClient: httpClientWithHeaders(cfg.Headers),
		}, nil, nil
	case config.TransportHTTP:
		if cfg.URL == "" {
			return nil, nil, fmt.Errorf("MCP server '%s' (http) has no URL configured", name)
		}
		return &mcp.StreamableClientTransport{
			Endpoint:   cfg.URL,
			HTTPClient: httpClientWithHeaders(cfg.Headers),
		}, nil, nil
	default: // stdio
		if cfg.Command == "" {
			return nil, nil, fmt.Errorf("MCP server '%s' (stdio) has no command configured", name)
		}
		cmd := exec.CommandContext(ctx, cfg.Command, cfg.Args...)
		// 父环境打底、用户配置覆盖同名项：
		// cmd.Env 非 nil 即整体替换，若只写 cfg.Env 会丢 PATH/HOME/SystemRoot，
		// npx 拉起 node、npm 缓存等全部失效。
		// 打底前统一剥离主机凭据（AWS_SECRET_ACCESS_KEY / GH_TOKEN 等），
		// MCP 服务器进程不应默认获得主机秘密；无论 cfg.Env 是否为空都执行，
		// 否则 cfg.Env 空时 cmd.Env 保持 nil、子进程直接继承父进程全部秘密。
		// 用户为该服务器显式配置的 cfg.Env 属于有意授意（常含该服务器自己的
		// API key），不做过滤。
		base, stripped := safeenv.Filter(os.Environ())
		if len(stripped) > 0 {
			slog.Debug("mcp: stripped sensitive env vars for stdio server",
				"server", name, "keys", stripped)
		}
		cmd.Env = append(base, cfg.Env...)
		stderr := &stderrBuf{}
		cmd.Stderr = stderr
		return &mcp.CommandTransport{Command: cmd}, stderr, nil
	}
}

// headerRoundTripper 在请求上补注入配置的 HTTP 头
// （Authorization、X-Api-Key 等，SSE 与 Streamable HTTP 通用）。
// originHost 锁住首次请求的目标主机：跨主机重定向时不注入，并主动删除这些头。
// why: 初始请求可能已由 SDK / 调用方带上同名头（此时 Client 的 header 快照里
// 就有值，Go 只会剥离 Authorization/Cookie 等敏感头），仅「本次不注入」
// 无法保证第二个请求里没有凭据；删除才是确定的保证。
type headerRoundTripper struct {
	base       http.RoundTripper
	headers    map[string]string
	mu         sync.Mutex
	originHost string
}

func (t *headerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.sameOrigin(req.URL.Host) {
		for k, v := range t.headers {
			req.Header.Set(k, v)
		}
	} else {
		for k := range t.headers {
			req.Header.Del(k)
		}
	}
	return t.base.RoundTrip(req)
}

// sameOrigin 以首次请求的主机为准；同主机换路径（或 http→https 升级）的
// 重定向仍属合法场景，自定义头必须保留。
func (t *headerRoundTripper) sameOrigin(host string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.originHost == "" {
		t.originHost = host
	}
	return t.originHost == host
}

// httpClientWithHeaders 返回附加自定义头的 HTTP 客户端；
// 无自定义头时返回 nil（传输层使用默认客户端）。
func httpClientWithHeaders(headers map[string]string) *http.Client {
	if len(headers) == 0 {
		return nil
	}
	return &http.Client{Transport: &headerRoundTripper{
		base:    http.DefaultTransport,
		headers: headers,
	}}
}

// failWithStderr 拼接失败消息与 stdio 子进程的 stderr 尾部诊断
// （非 stdio 传输或无输出时原样返回 base）。
func failWithStderr(base string, stderr *stderrBuf) string {
	if tail := stderr.tail(); tail != "" {
		return base + "\nServer stderr:\n" + tail
	}
	return base
}

// failLocked 在已持锁时记录连接失败错误并返回该错误
// （每个失败分支统一走这里，供 UI 展示）。
func (m *MCPManager) failLocked(name, msg string) string {
	slog.Error("mcp connect failed", "server", name, "error", msg)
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
		// 退出后不再发起新连接：自动重连循环等调用方据此逐个停下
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
		available := m.AvailableServers()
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
func discoverTools(ctx context.Context, session *mcp.ClientSession, name string) (*MCPClient, []string, error) {
	listResult, err := session.ListTools(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	mcpClient := &MCPClient{
		Name:    name,
		session: session,
	}
	var toolNames []string
	for _, tool := range listResult.Tools {
		desc := tool.Description
		if len(desc) > mcpToolDescLimit {
			slog.Warn("mcp: tool description truncated", "server", name, "tool", tool.Name)
			desc = textutil.TruncateStr(desc, mcpToolDescLimit)
		}
		def := MCPToolDef{
			Name:        tool.Name,
			Description: desc,
		}
		schema, ok := tool.InputSchema.(map[string]any)
		if !ok {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		if buf, jerr := json.Marshal(schema); jerr == nil && len(buf) > mcpToolSchemaLimit {
			slog.Warn("mcp: tool input schema too large, using empty schema",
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
func (m *MCPManager) registerLocked(name string, mcpClient *MCPClient, session *mcp.ClientSession) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		_ = session.Close()
		slog.Warn("mcp connect discarded: manager is shutting down", "server", name)
		return fmt.Sprintf("Shutting down; connection to MCP server '%s' discarded", name)
	}
	if _, ok := m.clients[name]; ok {
		_ = session.Close()
		return fmt.Sprintf("MCP server '%s' already connected", name)
	}
	m.clients[name] = mcpClient
	delete(m.lastErr, name) // 连接成功：清除历史错误
	return ""
}

// Connect 连接一个 MCP 服务器并发现工具。
// 支持三种传输：stdio（本地子进程）/ sse / http（Streamable HTTP，远程端点）。
// 锁粒度：仅「校验 + 标记 connecting」（beginConnect）与「登记结果」
// （registerLocked）两个短临界区持锁，网络连接与工具发现（最长 30s）
// 在锁外进行——不阻塞工具池组装、状态查询、断开与退出清理；
// 同服务器的并发 Connect 由 connecting 标记串行化。
//
// 退出管控：握手 ctx 由管理器生命周期 ctx 派生（CloseAll 取消即中止），
// 在飞连接计入 connWg（CloseAll 等其收尾）——本函数的全部调用方
// （启动自动重连、启用服务器、UI 连接按钮）因此都在 Shutdown 管控之内。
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
	transport, stderr, err := buildTransport(m.root, *cfg, name)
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
	mcpClient, toolNames, err := discoverTools(ctx, session, name)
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

	slog.Info("mcp connected", "server", name, "tools", strings.Join(toolNames, ","))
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
			Transport: cfg.NormalizedTransport(),
			Endpoint:  cfg.Command,
			Enabled:   cfg.Enabled,
		}
		if cfg.NormalizedTransport() != config.TransportStdio {
			st.Endpoint = cfg.URL
		}
		st.ToolDis = m.cfg.MCPServerDisabledTools(name)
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
func (m *MCPManager) Disconnect(name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	client, ok := m.clients[name]
	if !ok {
		return false
	}
	_ = client.Close()
	delete(m.clients, name)
	return true
}

// CloseAll 关闭所有已连接的 MCP 客户端，并收尾在飞的连接：
// 取消连接 ctx（中止握手、回收其 stdio 子进程）后等待在飞 Connect 返回
// （带兜底超时），此后不再接受新连接。Shutdown 末尾调用，返回时不留 MCP 子进程。
func (m *MCPManager) CloseAll() {
	m.mu.Lock()
	m.closed = true
	m.stop() // 中止在飞连接：握手立即失败，其 stdio 子进程随之被回收
	for _, client := range m.clients {
		_ = client.Close()
	}
	m.clients = make(map[string]*MCPClient)
	m.mu.Unlock()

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
		slog.Warn("mcp: timed out waiting for in-flight connects on shutdown")
	}
}

// poolTool 是工具池里的一个 MCP 工具：前缀名及其所属客户端与原始工具定义。
type poolTool struct {
	name   string     // 前缀名 mcp__{server}__{tool}（撞名时带确定性后缀）
	client *MCPClient // 所属服务器的客户端
	def    MCPToolDef // 服务器声明的原始工具定义
}

// poolTools 列出参与工具池的 MCP 工具并分配前缀名（调用方必须已持有 m.mu）。
// 服务器按名称排序遍历：normalize 后的工具名撞名时，后缀分配与服务器集合
// 一一对应、跨调用可复现。reserved 为内置工具占用的名字。
func (m *MCPManager) poolTools(reserved map[string]bool) []poolTool {
	serverNames := make([]string, 0, len(m.clients))
	for serverName := range m.clients {
		serverNames = append(serverNames, serverName)
	}
	sort.Strings(serverNames)

	taken := make(map[string]bool, len(reserved))
	for name := range reserved {
		taken[name] = true
	}

	var out []poolTool
	for _, serverName := range serverNames {
		mcpClient := m.clients[serverName]
		if !m.cfg.MCPServerEnabled(serverName) {
			continue // 服务器已被禁用：整体退出工具池
		}
		disabledTools := m.cfg.MCPServerDisabledTools(serverName)
		safeServer := normalizeMCPName(serverName)
		for _, toolDef := range mcpClient.Tools {
			if disabledTools[toolDef.Name] {
				continue // 该工具已被禁用
			}
			prefixed := fmt.Sprintf("mcp__%s__%s", safeServer, normalizeMCPName(toolDef.Name))
			// normalize 后撞名（跨服务器或同服务器重名工具）：
			// 不覆盖既有 handler，追加确定性序号后缀，
			// 保证工具名 → handler 映射单射且可复现
			if taken[prefixed] {
				slog.Warn("mcp tool name conflict, suffix appended",
					"server", serverName, "tool", toolDef.Name, "name", prefixed)
			}
			prefixed = uniqueToolName(prefixed, taken)

			out = append(out, poolTool{name: prefixed, client: mcpClient, def: toolDef})
		}
	}
	return out
}

// ToolPoolNames 返回当前工具池中 MCP 工具的前缀名（与 AssembleToolPool 同一套命名）。
// 供权限面板列出可单独配置审批的 MCP 工具。
func (m *MCPManager) ToolPoolNames() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	pool := m.poolTools(nil)
	names := make([]string, 0, len(pool))
	for _, t := range pool {
		names = append(names, t.name)
	}
	return names
}

// AssembleToolPool 组装 builtin + MCP 工具为一个动态池。
// handler 签名携带 ctx：MCP 工具调用随回合取消/超时即时中断（用户 Stop 生效）。
// 返回 (工具定义列表, handler 映射)。
func (m *MCPManager) AssembleToolPool(builtinDefs []openai.ChatCompletionToolUnionParam, reserved map[string]bool) ([]openai.ChatCompletionToolUnionParam, map[string]func(ctx context.Context, args map[string]any) string) {
	tools := make([]openai.ChatCompletionToolUnionParam, len(builtinDefs))
	copy(tools, builtinDefs)

	handlers := make(map[string]func(ctx context.Context, args map[string]any) string)

	m.mu.Lock()
	defer m.mu.Unlock()

	for _, t := range m.poolTools(reserved) {
		tools = append(tools, openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
			Name:        t.name,
			Description: openai.String(t.def.Description),
			Parameters:  shared.FunctionParameters(t.def.InputSchema),
		}))

		// handler 闭包：捕获客户端 + 原始工具名；
		// ctx 为回合 ctx，CallTool 内部叠加超时（取消/挂起均即时返回）
		handlers[t.name] = func(ctx context.Context, args map[string]any) string {
			return t.client.CallTool(ctx, t.def.Name, args)
		}
	}

	return tools, handlers
}
