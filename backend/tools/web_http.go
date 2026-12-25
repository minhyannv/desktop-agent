package tools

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

	"desktop-agent/backend/netguard"
	"desktop-agent/backend/textutil"

	"golang.org/x/net/html"
)

const (
	webFetchTimeout      = 10 * time.Second
	webFetchMaxRedirects = 5
	webFetchMaxBytes     = 512 << 10 // 单个响应最多读 512KB
	webFetchMaxText      = 20000     // 返回给模型的正文字符上限
)

// isBlockedIP 保留包内薄封装（测试直接校验 IP 判定口径），实现统一在 netguard。
func isBlockedIP(ip netip.Addr) bool { return netguard.IsBlockedIP(ip) }

// validateWebURL 保留包内薄封装：仅校验 URL 语法，目标地址是否可达公网由拨号层决定。
func validateWebURL(u *url.URL) error {
	if err := netguard.ValidateURL(u); err != nil {
		return fmt.Errorf("web_fetch: %w", err)
	}
	return nil
}

// webDialContext 保留包内薄封装：解析并校验目标后由 netguard 拨号。
func webDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	conn, err := netguard.DialContext(ctx, network, addr)
	if err != nil {
		return nil, fmt.Errorf("web_fetch: %w", err)
	}
	return conn, nil
}

// newWebFetchClient 构造带外发约束的 HTTP 客户端（与插件市场共用 netguard 实现，
// 禁止代理与连接复用，重定向逐跳校验）；保留原 web_fetch 错误前缀。
func newWebFetchClient() *http.Client {
	client := netguard.NewClient(webFetchTimeout, webFetchMaxRedirects)
	if tr, ok := client.Transport.(*http.Transport); ok {
		tr.DialContext = webDialContext
	}
	innerRedirect := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := innerRedirect(req, via); err != nil {
			return fmt.Errorf("web_fetch: %w", err)
		}
		return nil
	}
	return client
}

// fetchWebPage 抓取单个 URL（不带取消 ctx 的兼容入口）。
func fetchWebPage(client *http.Client, rawURL string) (string, error) {
	return fetchWebPageWithContext(context.Background(), client, rawURL)
}

// fetchWebPageWithContext 抓取单个 URL 并随 ctx 取消立即中止请求；client 由调用方传入，
// 便于测试用本地 httptest 服务器替换传输层，而不改动任何校验规则。
func fetchWebPageWithContext(ctx context.Context, client *http.Client, rawURL string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("web_fetch: URL 无法解析: %w", err)
	}
	if err := validateWebURL(u); err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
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
