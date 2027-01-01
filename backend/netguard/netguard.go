// Package netguard 提供受约束的向外 HTTP 访问：仅允许公网 http/https 主机与 80/443 端口，
// 在拨号层按解析后的 IP 拒绝回环、私网、链路本地（含云元数据）与保留网段，
// 并在每一跳重定向重新校验。供 web_fetch/web_search 与插件市场共用，避免两套边界漂移。
package netguard

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"desktop-agent/backend/errcode"
)

// DefaultMaxRedirects 是受约束客户端默认允许的最大重定向跳数。
const DefaultMaxRedirects = 5

// blockedNetworks 只补 IsGlobalUnicast 仍会放行的网段，避免和它重复。
// IsGlobalUnicast 已排除未指定、回环、链路本地（含 169.254 云元数据）、
// 组播；下面列的是它不管的：RFC1918 私网、运营商级 NAT、IPv6 ULA，
// 以及若干保留与文档网段。这些都不是公网服务，却是 SSRF 的常见目标。
var blockedNetworks = []netip.Prefix{
	// IPv4 私网 / 保留 / 文档 / 过渡网段
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), // 6to4 中继任播（已废弃）
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	// IPv6 ULA / 站点本地 / 文档 / 基准 / ORCHID / 过渡 / 丢弃
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fec0::/10"),      // site-local（已废弃）
	netip.MustParsePrefix("2001:db8::/32"),  // 文档
	netip.MustParsePrefix("2001:2::/48"),    // benchmarking
	netip.MustParsePrefix("2001:10::/28"),   // ORCHID
	netip.MustParsePrefix("2001:20::/28"),   // ORCHIDv2
	netip.MustParsePrefix("3fff::/20"),      // 文档（RFC 9637）
	netip.MustParsePrefix("5f00::/16"),      // SRv6 SIDs
	netip.MustParsePrefix("64:ff9b::/96"),   // NAT64 well-known
	netip.MustParsePrefix("64:ff9b:1::/48"), // NAT64 local-use
	netip.MustParsePrefix("2002::/16"),      // 6to4
	netip.MustParsePrefix("100::/64"),       // discard-only
}

// IsBlockedIP 报告一个 IP 是否不可作为外发目标。
// IPv4-mapped IPv6 先 Unmap 成 IPv4，否则 ::ffff:127.0.0.1 会绕过 IPv4 规则。
func IsBlockedIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || !ip.IsGlobalUnicast() {
		return true // 未指定 / 组播 / 链路本地 / loopback
	}
	for _, p := range blockedNetworks {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// ValidateURL 只校验 URL 语法：仅允许 http/https、不含内嵌用户名密码且有主机名。
// 目标地址是否可达公网由 DialContext 在拨号时决定（重定向、DNS 每次重新校验）。
func ValidateURL(u *url.URL) error {
	if u == nil {
		return errcode.Errorf(errcode.ErrUrlIsEmpty)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errcode.Errorf(errcode.ErrOnlyHttpHttpsIsSupportedGot, u.Scheme)
	}
	if u.User != nil {
		return errcode.Errorf(errcode.ErrUrlMustNotContainAUsernamePassword)
	}
	if u.Hostname() == "" {
		return errcode.Errorf(errcode.ErrUrlIsMissingAHost)
	}
	return nil
}

// dialContext 是实际拨号函数，测试可替换为桩以避免发起真实网络连接。
var dialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
	d := net.Dialer{Timeout: 5 * time.Second}
	return d.DialContext(ctx, network, addr)
}

// DialContext 解析并校验目标，再用校验通过的 IP 建立连接；只允许 80/443，
// 避免拿公网主机做任意端口探测。
func DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if port != "80" && port != "443" {
		return nil, errcode.Errorf(errcode.ErrPortIsNotAllowed, port)
	}
	ips, err := resolveHost(ctx, host)
	if err != nil {
		return nil, err
	}
	// 依次尝试所有公网解析结果（多 A/AAAA 记录站点单个 IP 故障时可自动回退其余地址）；
	// 每次连接用解析出的 IP，TLS 仍由 net/http 按原 URL 主机名做 SNI 与证书校验。
	var lastErr error
	attempted := 0
	for _, ip := range ips {
		if IsBlockedIP(ip) {
			continue
		}
		attempted++
		conn, err := dialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	if attempted == 0 {
		return nil, errcode.Errorf(errcode.ErrResolvesToANonPublicAddressRejected, host)
	}
	return nil, errcode.Errorf(errcode.ErrFailedToConnectToPublicAddressOf, host, lastErr)
}

// ValidateHost 解析主机名并确认其全部地址均为公网地址；
// 供不会走 DialContext 的外部子进程（如 git clone）在启动前预检。
func ValidateHost(ctx context.Context, host string) error {
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if host == "" {
		return errcode.Errorf(errcode.ErrHostNameIsEmpty)
	}
	ips, err := resolveHost(ctx, host)
	if err != nil {
		return err
	}
	if len(ips) == 0 {
		return errcode.Errorf(errcode.ErrHasNoResolutionResult, host)
	}
	for _, ip := range ips {
		if IsBlockedIP(ip) {
			return errcode.Errorf(errcode.ErrResolvesToANonPublicAddressRejected, host)
		}
	}
	return nil
}

// resolveHost 返回主机名对应的 IP；字面量 IP 不再查 DNS。
func resolveHost(ctx context.Context, host string) ([]netip.Addr, error) {
	if ip, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		return []netip.Addr{ip}, nil
	}
	resolved, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, errcode.Errorf(errcode.ErrFailedToParse, host, err)
	}
	ips := make([]netip.Addr, 0, len(resolved))
	for _, a := range resolved {
		if ip, ok := netip.AddrFromSlice(a.IP); ok {
			ips = append(ips, ip.Unmap())
		}
	}
	return ips, nil
}

// NewClient 构造带外发约束的 HTTP 客户端。
// Proxy 必须为 nil：若走系统代理，DialContext 连的是代理而非目标主机，
// IP 校验会被完全绕过。DisableKeepAlives 同理，保证每跳重新校验。
func NewClient(timeout time.Duration, maxRedirects int) *http.Client {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	if maxRedirects <= 0 {
		maxRedirects = DefaultMaxRedirects
	}
	transport := &http.Transport{
		Proxy:               nil,
		DialContext:         DialContext,
		TLSHandshakeTimeout: 5 * time.Second,
		DisableKeepAlives:   true,
		ForceAttemptHTTP2:   true,
	}
	client := &http.Client{Transport: transport, Timeout: timeout}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return errcode.Errorf(errcode.ErrTooManyRedirectsMoreThan, maxRedirects)
		}
		return ValidateURL(req.URL)
	}
	return client
}
