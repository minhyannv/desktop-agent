package mcp

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

// MCP 网络策略与 netguard 不同：MCP 服务器由用户显式配置，必须允许 localhost / 局域网
// （大量本地 MCP 服务监听 127.0.0.1 或内网端口）。但仍要阻止云元数据、链路本地、
// 组播/保留地址，并关闭环境代理、校验每次重定向，防止 OAuth 元数据或 302 把请求
// 带到本机敏感服务之外。
//
// 本文件所有 HTTP 客户端（含无自定义头的 SSE/HTTP 连接、OAuth 元数据/换令牌）都
// 必须基于 newMCPTransport()，不能回退 http.DefaultTransport。

var (
	mcpDialer = &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}

	mcpForbiddenV4 = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("100.64.0.0/10"), // CGNAT，含常见云厂商元数据地址 100.100.100.200
		netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("240.0.0.0/4"),
	}
)

func newMCPTransport() *http.Transport {
	return &http.Transport{
		Proxy:                 nil, // 禁用 HTTP_PROXY/HTTPS_PROXY，避免绕过拨号层策略
		DialContext:           dialMCP,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
}

func newMCPHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Transport:     newMCPTransport(),
		Timeout:       timeout,
		CheckRedirect: checkMCPRedirect,
	}
}

func checkMCPRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	scheme := strings.ToLower(req.URL.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("unsupported redirect scheme %q", req.URL.Scheme)
	}
	if len(via) > 0 && strings.EqualFold(via[len(via)-1].URL.Scheme, "https") && scheme == "http" {
		return errors.New("refusing https to http redirect")
	}
	return nil
}

func isForbiddenMCPIP(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.Unmap()
	if addr.IsUnspecified() || addr.IsMulticast() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsInterfaceLocalMulticast() {
		return true
	}
	if addr.Is4() {
		for _, p := range mcpForbiddenV4 {
			if p.Contains(addr) {
				return true
			}
		}
	}
	return false
}

func dialMCP(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	cleanHost := strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if zone := strings.IndexByte(cleanHost, '%'); zone >= 0 {
		cleanHost = cleanHost[:zone]
	}
	if ip := net.ParseIP(cleanHost); ip != nil {
		if isForbiddenMCPIP(ip) {
			return nil, fmt.Errorf("MCP target address %s is not allowed", ip)
		}
		return mcpDialer.DialContext(ctx, network, addr)
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, cleanHost)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("no addresses found for %s", host)
	}
	// 任一解析结果落进禁止网段就拒绝整个主机，避免 DNS 返回混合结果或重绑定绕过。
	candidates := make([]string, 0, len(ips))
	for _, item := range ips {
		if isForbiddenMCPIP(item.IP) {
			return nil, fmt.Errorf("MCP target %s resolved to forbidden address %s", cleanHost, item.IP)
		}
		candidates = append(candidates, net.JoinHostPort(item.IP.String(), port))
	}
	var lastErr error
	for _, target := range candidates {
		conn, dialErr := mcpDialer.DialContext(ctx, network, target)
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no dialable address for %s", host)
	}
	return nil, lastErr
}
