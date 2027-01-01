package config

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"sort"
	"strings"

	"desktop-agent/backend/errcode"
)

// MCP 传输类型常量。
const (
	TransportStdio = "stdio" // 本地子进程标准输入输出
	TransportSSE   = "sse"   // HTTP Server-Sent Events（远程传输）
	TransportHTTP  = "http"  // Streamable HTTP（远程传输）
)

// MCP 认证方式常量。
const (
	MCPAuthNone  = "none"  // 无认证（可使用自定义 HTTP 头）
	MCPAuthOAuth = "oauth" // OAuth 2.0 浏览器授权（仅远程传输）
)

// MCPServerConfig 描述一个 MCP 服务器的启动配置（可持久化）。
// stdio 传输使用 Command/Args/Env；sse/http 传输使用 URL 与 Headers。
type MCPServerConfig struct {
	Transport     string            `json:"transport,omitempty"`     // 传输类型（必填显式取值）：stdio / sse / http
	URL           string            `json:"url,omitempty"`           // 远程服务器端点（sse/http 必填）
	Headers       map[string]string `json:"headers,omitempty"`       // 附加 HTTP 请求头（sse/http，如 Authorization）
	Command       string            `json:"command"`                 // 可执行文件路径或命令名（stdio）
	Args          []string          `json:"args,omitempty"`          // 命令参数（stdio）
	Env           []string          `json:"env,omitempty"`           // 环境变量（KEY=VALUE，stdio）
	Enabled       bool              `json:"enabled"`                 // 是否启用（禁用后不可连接、不参与工具池）
	DisabledTools []string          `json:"disabledTools,omitempty"` // 该服务器中被禁用的工具名（原始名）
	AuthType      string            `json:"authType,omitempty"`      // 认证方式：none / oauth
	AuthKey       string            `json:"authKey,omitempty"`       // 密钥串中保存 OAuth 令牌的标识（不存明文令牌）
}

// NormalizeMCPAuthType 归一化认证方式：空值视为 none，其余去空白转小写。
func NormalizeMCPAuthType(authType string) string {
	authType = strings.ToLower(strings.TrimSpace(authType))
	if authType == "" {
		return MCPAuthNone
	}
	return authType
}

// GenerateMCPAuthKey 按服务器名生成稳定的 OAuth 密钥标识（仅作钥匙串条目名，不含任何秘密）。
func GenerateMCPAuthKey(name string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(name)))
	return "mcp-" + hex.EncodeToString(sum[:12])
}

// ValidTransport 报告传输类型是否是受支持的显式取值。
func ValidTransport(transport string) bool {
	return transport == TransportStdio || transport == TransportSSE || transport == TransportHTTP
}

// ValidateMCPServerConfig 校验 MCP 服务器的传输类型、必填字段与凭据格式
// （名称由调用方校验）。SetMCPServer、加载与备份恢复共用同一套规则。
func ValidateMCPServerConfig(sc MCPServerConfig) error {
	if !ValidTransport(sc.Transport) {
		return errcode.Errorf(errcode.ErrUnsupportedMcpTransport, sc.Transport)
	}
	if sc.Transport == TransportStdio {
		if strings.TrimSpace(sc.Command) == "" {
			return errcode.Errorf(errcode.ErrStdioModeRequiresACommand)
		}
	} else {
		u, err := url.Parse(strings.TrimSpace(sc.URL))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return errcode.Errorf(errcode.ErrInvalidRemoteServerUrlMustBeHttpHttpsWithAHost, sc.URL)
		}
	}
	for _, item := range sc.Env {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		k, _, ok := strings.Cut(item, "=")
		if !ok || strings.TrimSpace(k) == "" {
			return errcode.Errorf(errcode.ErrEnvironmentVariableMustBeKeyValueGot, item)
		}
	}
	for k, v := range sc.Headers {
		k = strings.TrimSpace(k)
		if k == "" || strings.ContainsAny(k, "\r\n") || strings.ContainsAny(v, "\r\n") {
			return errcode.Errorf(errcode.ErrInvalidHeaderNameOrValue, k)
		}
	}
	authType := NormalizeMCPAuthType(sc.AuthType)
	if authType != MCPAuthNone && authType != MCPAuthOAuth {
		return errcode.Errorf(errcode.ErrUnsupportedMcpAuthType, sc.AuthType)
	}
	if authType == MCPAuthOAuth {
		if sc.Transport == TransportStdio {
			return errcode.Errorf(errcode.ErrOauthIsOnlySupportedForRemoteMcpServersSseHttp)
		}
		for k := range sc.Headers {
			if strings.EqualFold(strings.TrimSpace(k), "Authorization") {
				return errcode.Errorf(errcode.ErrOauthAndACustomAuthorizationHeaderCannotBothBeConfigured)
			}
		}
	}
	if len(sc.AuthKey) > 128 || strings.ContainsAny(sc.AuthKey, "\r\n") {
		return errcode.Errorf(errcode.ErrInvalidOauthSecretId)
	}
	return nil
}

// NormalizeMCPServerConfig 校验并返回深拷贝、去空白的规范化副本。
func NormalizeMCPServerConfig(sc MCPServerConfig) (MCPServerConfig, error) {
	if err := ValidateMCPServerConfig(sc); err != nil {
		return MCPServerConfig{}, err
	}
	out := cloneMCPServerConfig(sc)
	out.Command = strings.TrimSpace(out.Command)
	out.URL = strings.TrimSpace(out.URL)
	out.AuthType = NormalizeMCPAuthType(out.AuthType)
	out.AuthKey = strings.TrimSpace(out.AuthKey)
	if out.AuthType != MCPAuthOAuth {
		out.AuthKey = ""
	}
	env := make([]string, 0, len(out.Env))
	for _, item := range out.Env {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		k, v, _ := strings.Cut(item, "=")
		env = append(env, strings.TrimSpace(k)+"="+strings.TrimSpace(v))
	}
	out.Env = env
	if len(out.Headers) > 0 {
		headers := make(map[string]string, len(out.Headers))
		for k, v := range out.Headers {
			headers[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
		out.Headers = headers
	}
	return out, nil
}

// ParseMCPHeadersText 解析多行 HTTP 头草稿（每行一条 "Key: Value"）：
// 空行跳过；无冒号或 Key 为空的行返回错误。前端表单与后端配置共用。
func ParseMCPHeadersText(s string) (map[string]string, error) {
	headers := map[string]string{}
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		k, v, found := strings.Cut(line, ":")
		if !found || strings.TrimSpace(k) == "" {
			return nil, errcode.Errorf(errcode.ErrHttpHeaderMustBeKeyValueGot, line)
		}
		headers[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return headers, nil
}

// ParseMCPEnvText 解析多行环境变量草稿（每行一条 "KEY=VALUE"）：
// 空行跳过；无等号或 KEY 为空的行返回错误。只切第一个等号，
// VALUE 里允许再出现 "="（如 base64 / URL 查询串）。
func ParseMCPEnvText(s string) ([]string, error) {
	var env []string
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		k, v, found := strings.Cut(line, "=")
		if !found || strings.TrimSpace(k) == "" {
			return nil, errcode.Errorf(errcode.ErrEnvironmentVariableMustBeKeyValueGot, line)
		}
		env = append(env, strings.TrimSpace(k)+"="+strings.TrimSpace(v))
	}
	return env, nil
}

// cloneMCPServerConfig 返回配置值的深拷贝（切片与 Headers map 均独立）。
func cloneMCPServerConfig(sc MCPServerConfig) MCPServerConfig {
	out := sc
	out.Args = append([]string(nil), sc.Args...)
	out.Env = append([]string(nil), sc.Env...)
	out.DisabledTools = append([]string(nil), sc.DisabledTools...)
	if sc.Headers != nil {
		out.Headers = make(map[string]string, len(sc.Headers))
		for k, v := range sc.Headers {
			out.Headers[k] = v
		}
	}
	return out
}

// MCPServerConfigs 返回全部 MCP 服务器配置的副本（按名称索引）。
// 切片与 Headers map 一并深拷贝：浅拷贝共享底层容器，
// 写侧 SetMCPToolEnabled 重建列表或调用方改写副本会污染另一端。
func (c *Config) MCPServerConfigs() map[string]*MCPServerConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make(map[string]*MCPServerConfig, len(c.mcpServers))
	for name, sc := range c.mcpServers {
		copyCfg := cloneMCPServerConfig(*sc)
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
	snap := c.snapshotLocked()
	defer c.mu.Unlock()
	sc, ok := c.mcpServers[name]
	if !ok {
		return errcode.Errorf(errcode.ErrMcpServerDoesNotExist, name)
	}
	sc.Enabled = enabled
	return c.saveOrRestore(snap)
}

// SetMCPToolEnabled 设置服务器内单个 MCP 工具的启用状态并落盘。
// 服务器不存在或工具名为空时返回错误。
func (c *Config) SetMCPToolEnabled(server, tool string, enabled bool) error {
	c.mu.Lock()
	snap := c.snapshotLocked()
	defer c.mu.Unlock()
	sc, ok := c.mcpServers[server]
	if !ok {
		return errcode.Errorf(errcode.ErrMcpServerDoesNotExist, server)
	}
	if tool == "" {
		return errcode.Errorf(errcode.ErrToolNameIsRequired)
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
	return c.saveOrRestore(snap)
}

// SetMCPServer 新增或更新一个 MCP 服务器配置并落盘。
// transport 必须显式提供 stdio/sse/http；sse/http 必须提供 url，stdio 必须提供 command。
// 更新时保留现有 Enabled 状态与 DisabledTools 列表（编辑 URL/命令等不应悄悄重新启用
// 已禁用的服务器或清空已禁用的工具），新建时默认启用。
func (c *Config) SetMCPServer(name string, sc MCPServerConfig) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errcode.Errorf(errcode.ErrServerNameIsRequired)
	}
	var err error
	sc, err = NormalizeMCPServerConfig(sc)
	if err != nil {
		return err
	}
	c.mu.Lock()
	snap := c.snapshotLocked()
	defer c.mu.Unlock()
	if existing, ok := c.mcpServers[name]; ok {
		sc.Enabled = existing.Enabled // 编辑：保留现有开关状态
		sc.DisabledTools = append([]string(nil), existing.DisabledTools...)
		if sc.AuthType == MCPAuthOAuth && sc.AuthKey == "" && existing.AuthType == MCPAuthOAuth && existing.AuthKey != "" {
			sc.AuthKey = existing.AuthKey // 编辑保留已有密钥标识（避免已保存的 OAuth 令牌失联）
		}
	} else {
		sc.Enabled = true // 新建：默认启用
	}
	if sc.AuthType == MCPAuthOAuth && sc.AuthKey == "" {
		sc.AuthKey = GenerateMCPAuthKey(name)
	}
	c.mcpServers[name] = &sc
	return c.saveOrRestore(snap)
}

// RemoveMCPServer 删除一个 MCP 服务器配置并落盘；服务器不存在返回错误。
func (c *Config) RemoveMCPServer(name string) error {
	c.mu.Lock()
	snap := c.snapshotLocked()
	defer c.mu.Unlock()
	if _, ok := c.mcpServers[name]; !ok {
		return errcode.Errorf(errcode.ErrMcpServerDoesNotExist, name)
	}
	delete(c.mcpServers, name)
	return c.saveOrRestore(snap)
}
