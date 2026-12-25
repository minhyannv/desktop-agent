package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// truncateMCPName 把工具名截到 max 字节（调用前已 normalize 为 ASCII 安全字符）。
func truncateMCPName(name string, max int) string {
	if max <= 0 {
		return ""
	}
	if len(name) <= max {
		return name
	}
	return name[:max]
}

// stableSafeServerPrefixes 为给定服务器集合计算稳定的 normalize 前缀：基于全部已配置服务器做撞名判定，
// 某服务器断开连接时不会触发剩余服务器前缀从哈希形态变回裸前缀（保持跨轮工具名稳定）。
func (m *MCPManager) stableSafeServerPrefixes(connected []string) map[string]string {
	all := make(map[string]bool)
	if m.cfg != nil {
		for name := range m.cfg.MCPServerConfigs() {
			all[name] = true
		}
	}
	for _, name := range connected {
		all[name] = true
	}
	byNorm := make(map[string][]string, len(all))
	for name := range all {
		n := normalizeMCPName(name)
		byNorm[n] = append(byNorm[n], name)
	}
	out := make(map[string]string, len(all))
	for n, names := range byNorm {
		if len(names) == 1 {
			out[names[0]] = n
			continue
		}
		for _, name := range names {
			sum := sha256.Sum256([]byte(name))
			suffix := hex.EncodeToString(sum[:3]) // 6 个十六进制字符的稳定后缀
			out[name] = truncateMCPName(n, mcpMaxToolNameLen-len(suffix)-1) + "-" + suffix
		}
	}
	return out
}

// uniqueToolName 在 taken 中为 base 登记唯一名：撞名时追加 -2/-3… 确定性
// 序号后缀，保证工具名 → handler 映射单射且跨调用可复现；总长度不超过
// OpenAI function name 上限 mcpMaxToolNameLen。
func uniqueToolName(base string, taken map[string]bool) string {
	base = truncateMCPName(base, mcpMaxToolNameLen)
	if base == "" {
		base = "tool"
	}
	if !taken[base] {
		taken[base] = true
		return base
	}
	for i := 2; ; i++ {
		suffix := fmt.Sprintf("-%d", i)
		prefix := truncateMCPName(base, mcpMaxToolNameLen-len(suffix))
		candidate := prefix + suffix
		if !taken[candidate] {
			taken[candidate] = true
			return candidate
		}
	}
}

var disallowedChars = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

// normalizeMCPName 把非 [a-zA-Z0-9_-] 替换为下划线。
func normalizeMCPName(name string) string {
	return disallowedChars.ReplaceAllString(name, "_")
}

// poolTool 是工具池里的一个 MCP 工具：前缀名及其所属客户端与原始工具定义。
type poolTool struct {
	name   string     // 前缀名 mcp__{server}__{tool}（撞名时带确定性后缀）
	client *mcpClient // 所属服务器的客户端
	def    mcpToolDef // 服务器声明的原始工具定义
}

// poolTools 列出参与工具池的 MCP 工具并分配前缀名（调用方必须已持有 m.mu）。
// 服务器按名称排序遍历：normalize 后的工具名撞名时，后缀分配与服务器集合
// 一一对应、跨调用可复现。reserved 为内置工具占用的名字。
func (m *MCPManager) poolTools(reserved map[string]bool) []poolTool {
	return m.poolToolsFiltered(reserved, nil)
}

// poolToolsFiltered 同 poolTools，但仅纳入 allowServer(serverName) 为 true 的服务器；
// allowServer 为 nil 表示不额外过滤。调用方必须已持有 m.mu。
func (m *MCPManager) poolToolsFiltered(reserved map[string]bool, allowServer func(string) bool) []poolTool {
	serverNames := make([]string, 0, len(m.clients))
	for serverName := range m.clients {
		if allowServer != nil && !allowServer(serverName) {
			continue
		}
		serverNames = append(serverNames, serverName)
	}
	sort.Strings(serverNames)

	taken := make(map[string]bool, len(reserved))
	for name := range reserved {
		taken[name] = true
	}

	// safeServer 消歧基于「全部已配置/已知服务器集合」而非当前已连接子集：
	// 两个服务器名 normalize 后撞名（如 srv.a 与 srv-a）时各带稳定哈希后缀，任意一方上下线都不会改变另一方工具前缀。
	safePrefixes := m.stableSafeServerPrefixes(serverNames)
	var out []poolTool
	for _, serverName := range serverNames {
		mcpClient := m.clients[serverName]
		if !m.cfg.MCPServerEnabled(serverName) {
			continue // 服务器已被禁用：整体退出工具池
		}
		disabledTools := m.cfg.MCPServerDisabledTools(serverName)
		safeServer := safePrefixes[serverName]
		for _, toolDef := range mcpClient.Tools {
			if strings.TrimSpace(toolDef.Name) == "" || disabledTools[toolDef.Name] {
				continue // 空名或该工具已被禁用
			}
			prefixed := fmt.Sprintf("mcp__%s__%s", safeServer, normalizeMCPName(toolDef.Name))
			// normalize 后撞名（跨服务器或同服务器重名工具）时追加确定性序号后缀，
			// 不覆盖既有 handler，保证工具名到 handler 的映射单射且可复现。
			if taken[prefixed] {
				m.logger().Warn("mcp tool name conflict, suffix appended",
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

		// handler 闭包：捕获客户端与原始工具名。
		// ctx 为回合 ctx，CallTool 内部叠加超时，取消或挂起均即时返回。
		handlers[t.name] = func(ctx context.Context, args map[string]any) string {
			return t.client.CallTool(ctx, t.def.Name, args)
		}
	}

	return tools, handlers
}

// AssembleSubagentToolPool 为子代理组装受限 MCP 工具池：只纳入 allowAll 或 allowServers 允许的服务器。
// 返回 (MCP 工具定义列表, handler 映射)；reserved 为子代理内置工具占用的名字。
func (m *MCPManager) AssembleSubagentToolPool(reserved map[string]bool, allowServers map[string]bool, allowAll bool) ([]openai.ChatCompletionToolUnionParam, map[string]func(ctx context.Context, args map[string]any) string) {
	var tools []openai.ChatCompletionToolUnionParam
	handlers := make(map[string]func(ctx context.Context, args map[string]any) string)

	allow := func(serverName string) bool {
		if allowAll {
			return true
		}
		return allowServers[serverName]
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.poolToolsFiltered(reserved, allow) {
		tools = append(tools, openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
			Name:        t.name,
			Description: openai.String(t.def.Description),
			Parameters:  shared.FunctionParameters(t.def.InputSchema),
		}))
		handlers[t.name] = func(ctx context.Context, args map[string]any) string {
			return t.client.CallTool(ctx, t.def.Name, args)
		}
	}
	return tools, handlers
}
