package tools

// web_http.go：web 工具（web_fetch / web_search）共用的 HTTP 外发边界。
//
// URL 由模型给出，属于不可信输入：网页里的提示词注入可以把它指向内网，
// DNS rebinding 还能让「刚校验过的域名」在真正连接时解析成内网 IP。
// 因此校验分成两层：请求前只查语法（scheme / userinfo / host），
// 目标是否允许访问一律放在拨号层 DialContext —— 解析出的 IP 立即判定，
// 并且把通过校验的那个 IP 直接用于连接，不解析第二次（TOCTOU）。
// net/http 每次重定向都会新建请求并重新拨号，所以每跳自动重跑校验。

import (
	"context"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"desktop-agent/backend/textutil"

	"golang.org/x/net/html"
)

const (
	webFetchTimeout      = 10 * time.Second
	webFetchMaxRedirects = 5
	webFetchMaxBytes     = 512 << 10 // 单个响应最多读 512KB
	webFetchMaxText      = 20000     // 返回给模型的正文字符上限
)

// blockedNetworks 只补 IsGlobalUnicast 仍会放行的网段，避免和它重复。
// IsGlobalUnicast 已排除未指定、回环、链路本地（含 169.254 云元数据）、
// 组播；下面列的是它不管的：RFC1918 私网、运营商级 NAT、IPv6 ULA，
// 以及若干保留与文档网段。这些都不是公网服务，却是 SSRF 的常见目标。
var blockedNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("fc00::/7"),
}

// isBlockedIP 报告一个 IP 是否不可作为外发目标。
// IPv4-mapped IPv6 先 Unmap 成 IPv4，否则 ::ffff:127.0.0.1 会绕过 IPv4 规则。
func isBlockedIP(ip netip.Addr) bool {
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

// validateWebURL 只校验 URL 语法。目标地址是否可达公网由 webDialContext
// 决定，不能在这里提前按 IP 判断：重定向、DNS 都会在拨号时重新解析。
func validateWebURL(u *url.URL) error {
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("web_fetch: 仅支持 http/https，收到 %q", u.Scheme)
	}
	if u.User != nil {
		return fmt.Errorf("web_fetch: URL 不允许带用户名密码")
	}
	if u.Hostname() == "" {
		return fmt.Errorf("web_fetch: URL 缺少主机名")
	}
	return nil
}

// webDialContext 解析并校验目标，再用校验通过的 IP 建立连接。
// 只允许 80/443：避免拿公网主机做任意端口探测。
func webDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if port != "80" && port != "443" {
		return nil, fmt.Errorf("web_fetch: 端口 %s 不允许", port)
	}

	ips, err := resolveWebHost(ctx, host)
	if err != nil {
		return nil, err
	}
	var chosen netip.Addr
	for _, ip := range ips {
		if !isBlockedIP(ip) {
			chosen = ip
			break
		}
	}
	if !chosen.IsValid() {
		return nil, fmt.Errorf("web_fetch: %q 解析到非公网地址，已拒绝", host)
	}

	// 连接用 IP，TLS 仍由 net/http 按原 URL 的主机名做 SNI 与证书校验。
	d := net.Dialer{Timeout: 5 * time.Second}
	return d.DialContext(ctx, network, net.JoinHostPort(chosen.String(), port))
}

// resolveWebHost 返回主机名对应的 IP；字面量 IP 不再查 DNS。
func resolveWebHost(ctx context.Context, host string) ([]netip.Addr, error) {
	if ip, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		return []netip.Addr{ip}, nil
	}
	resolved, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("web_fetch: 解析 %q 失败: %w", host, err)
	}
	ips := make([]netip.Addr, 0, len(resolved))
	for _, a := range resolved {
		if ip, ok := netip.AddrFromSlice(a.IP); ok {
			ips = append(ips, ip.Unmap())
		}
	}
	return ips, nil
}

// newWebFetchClient 构造带外发约束的 HTTP 客户端。
// Proxy 必须为 nil：若走系统代理，DialContext 连的是代理而非目标主机，
// 上面整套 IP 校验会被完全绕过。DisableKeepAlives 同理，保证每跳重新校验。
func newWebFetchClient() *http.Client {
	transport := &http.Transport{
		Proxy:               nil,
		DialContext:         webDialContext,
		TLSHandshakeTimeout: 5 * time.Second,
		DisableKeepAlives:   true,
	}
	client := &http.Client{Transport: transport, Timeout: webFetchTimeout}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= webFetchMaxRedirects {
			return fmt.Errorf("web_fetch: 重定向超过 %d 跳", webFetchMaxRedirects)
		}
		return validateWebURL(req.URL)
	}
	return client
}

// fetchWebPage 抓取单个 URL 并返回可读文本。client 由调用方传入，
// 便于测试用本地 httptest 服务器替换传输层，而不改动任何校验规则。
func fetchWebPage(client *http.Client, rawURL string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("web_fetch: URL 无法解析: %w", err)
	}
	if err := validateWebURL(u); err != nil {
		return "", err
	}

	req, err := http.NewRequest(http.MethodGet, u.String(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "desktop-agent/1.0")
	req.Header.Set("Accept", "text/html, text/plain, application/json, application/xml")

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("web_fetch: 请求失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("web_fetch: HTTP %d", resp.StatusCode)
	}

	mediaType, mediaParams, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if !webTextMediaType(mediaType) {
		return "", fmt.Errorf("web_fetch: 不支持的内容类型 %q", mediaType)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, webFetchMaxBytes+1))
	if err != nil {
		return "", fmt.Errorf("web_fetch: 读取响应失败: %w", err)
	}
	byteTruncated := len(body) > webFetchMaxBytes
	if byteTruncated {
		body = body[:webFetchMaxBytes]
	}
	// 按 Content-Type charset / HTML meta 解码再统一为 UTF-8：
	// 中文站点常见 GBK/GB2312，直接 string(body) 会得到整页乱码。
	text := textutil.DecodeText(body, mediaParams["charset"])
	if strings.HasPrefix(mediaType, "text/html") || mediaType == "application/xhtml+xml" {
		text = htmlToText(text)
	} else {
		text = normalizeWebText(text)
	}
	textTruncated := len([]rune(text)) > webFetchMaxText
	text = textutil.TruncateStr(text, webFetchMaxText)
	if byteTruncated || textTruncated {
		text += fmt.Sprintf("\n\n[内容已截断：响应上限 %d 字节 / 正文上限 %d 字符]",
			webFetchMaxBytes, webFetchMaxText)
	}
	return fmt.Sprintf("Source: %s\n\n%s", u.String(), text), nil
}

// webTextMediaType 只接受文本类响应；空 Content-Type 按纯文本处理。
func webTextMediaType(mediaType string) bool {
	return mediaType == "" || strings.HasPrefix(mediaType, "text/") ||
		mediaType == "application/json" || mediaType == "application/xml" ||
		mediaType == "application/xhtml+xml"
}

// htmlToText 丢弃脚本与样式节点，只保留可见文本，块级标签换行。
func htmlToText(src string) string {
	doc, err := html.Parse(strings.NewReader(src))
	if err != nil {
		return normalizeWebText(src)
	}
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "script", "style", "noscript", "svg", "iframe", "template":
				return
			}
		}
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
			return
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
		if n.Type == html.ElementNode && webBlockTags[n.Data] {
			b.WriteString("\n")
		}
	}
	walk(doc)
	return normalizeWebText(b.String())
}

var webBlockTags = map[string]bool{
	"p": true, "div": true, "br": true, "li": true, "tr": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"section": true, "article": true, "pre": true, "blockquote": true, "title": true,
}

// normalizeWebText 压掉行内多余空白与连续空行，避免把页面缩进全塞进上下文。
func normalizeWebText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	blank := false
	for _, line := range lines {
		line = strings.Join(strings.Fields(line), " ")
		if line == "" {
			if blank {
				continue
			}
			blank = true
			out = append(out, "")
			continue
		}
		blank = false
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
