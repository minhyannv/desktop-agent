package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"desktop-agent/backend/config"
	"desktop-agent/backend/errcode"
	"desktop-agent/backend/textutil"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
	"golang.org/x/net/html"
)

// webSearchToolDescription 是工具的人类可读描述，Definition 与 Description 共用。
// 只描述能力与使用时机：搜索后端（DuckDuckGo/Brave/Tavily）由用户在工具配置中选择，
// 属于实现细节，对模型的调用决策没有帮助，不写进描述。
// 描述只讲本工具能力与结果形态：结果里的 URL 可自行取用，不点名其他工具，
// 避免用户未启用相应工具时给出无法执行的指引。
const webSearchToolDescription = "Search the public web and return the top results as title, URL and snippet. Use it to find current information or pages when you have no URL yet."

const (
	webSearchDefaultResults = config.DefaultWebSearchResults // 未指定时返回的结果数
	webSearchMaxResults     = config.MaxWebSearchResults     // 单次返回结果数上限（同时约束请求与参数）
	webSearchMaxSnippet     = 400                            // 单条摘要保留的字符上限
)

// 三个后端的默认端点。拆成字段挂在工具上，测试可用本地服务器替换。
const (
	braveSearchEndpoint  = "https://api.search.brave.com/res/v1/web/search"
	tavilySearchEndpoint = "https://api.tavily.com/search"
	duckDuckGoEndpoint   = "https://html.duckduckgo.com/html/"
)

// WebSearchOptions 是创建搜索工具所需的配置快照。
// 单独定义而不直接引用 config 包：工具层不反向依赖配置域。
type WebSearchOptions struct {
	Provider     string // 后端：duckduckgo（默认）/ brave / tavily
	BraveAPIKey  string // Brave 的 X-Subscription-Token
	TavilyAPIKey string // Tavily 的 API Key
	MaxResults   int    // 默认结果数
}

type webSearchParams struct {
	Query string `json:"query"`
	// MaxResults 用指针区分「漏传」（走默认值）与「显式传值」：
	// 描述声明默认 5、上限 10，显式传 0/负数不在声明语义内，必须报错。
	MaxResults *int `json:"max_results,omitempty"`
}

// webSearchResult 是归一化后的一条搜索结果。
type webSearchResult struct {
	Title   string
	URL     string
	Snippet string
}

// WebSearchOptionsProvider 是联网搜索配置端口：每次取定义/执行读取最新快照。
type WebSearchOptionsProvider interface {
	WebSearchOptions() WebSearchOptions
}

// WebSearchOptionsFunc 把函数适配为 WebSearchOptionsProvider（测试与轻量注入用）。
type WebSearchOptionsFunc func() WebSearchOptions

func (f WebSearchOptionsFunc) WebSearchOptions() WebSearchOptions { return f() }

// WebSearchTool 执行联网搜索。client 与各后端端点单独持有，便于测试替换。
// optsProvider 非 nil 时每次取定义或执行都读取最新配置（配置保存后免重启生效）。
type WebSearchTool struct {
	opts           WebSearchOptions
	optsProvider   WebSearchOptionsProvider
	client         *http.Client
	braveEndpoint  string
	tavilyEndpoint string
	ddgEndpoint    string
}

// normalizeWebSearchOptions 规范化配置快照：非法 provider 回退 DuckDuckGo，
// 结果数限定在默认值与上限之间。
func normalizeWebSearchOptions(opts WebSearchOptions) WebSearchOptions {
	opts.Provider = strings.ToLower(strings.TrimSpace(opts.Provider))
	switch opts.Provider {
	case "brave", "tavily", "duckduckgo":
	default:
		opts.Provider = "duckduckgo"
	}
	if opts.MaxResults <= 0 {
		opts.MaxResults = webSearchDefaultResults
	}
	if opts.MaxResults > webSearchMaxResults {
		opts.MaxResults = webSearchMaxResults
	}
	return opts
}

// NewWebSearchTool 创建使用静态配置的联网搜索工具。
func NewWebSearchTool(opts WebSearchOptions) *WebSearchTool {
	return newWebSearchTool(opts, nil)
}

// NewWebSearchToolWithProvider 创建动态读取配置的联网搜索工具：
// provider 在每次生成定义与执行搜索时调用，必须并发安全（配置中心读锁即可）。
// 配置变更后无需重启，下一次搜索立即使用新后端/Key/结果数。
func NewWebSearchToolWithProvider(provider WebSearchOptionsProvider) *WebSearchTool {
	return newWebSearchTool(WebSearchOptions{}, provider)
}

func newWebSearchTool(opts WebSearchOptions, provider WebSearchOptionsProvider) *WebSearchTool {
	return &WebSearchTool{
		opts:           opts,
		optsProvider:   provider,
		client:         newWebFetchClient(),
		braveEndpoint:  braveSearchEndpoint,
		tavilyEndpoint: tavilySearchEndpoint,
		ddgEndpoint:    duckDuckGoEndpoint,
	}
}

// options 返回本次调用使用的规范化配置快照：静态配置与动态 provider
// 都在这里统一归一化，构造期不再重复做一遍。
func (t *WebSearchTool) options() WebSearchOptions {
	if t.optsProvider != nil {
		return normalizeWebSearchOptions(t.optsProvider.WebSearchOptions())
	}
	return normalizeWebSearchOptions(t.opts)
}

// Name 返回工具名称。
func (t *WebSearchTool) Name() string { return "web_search" }

// Description 返回工具的人类可读描述。
func (t *WebSearchTool) Description() string { return webSearchToolDescription }

// Definition 返回 OpenAI function tool 定义。
func (t *WebSearchTool) Definition() openai.ChatCompletionToolUnionParam {
	opts := t.options()
	return functionTool("web_search", webSearchToolDescription, shared.FunctionParameters{
		"type": "object",
		"properties": map[string]any{
			"query": map[string]any{
				"type":        "string",
				"description": "The search query, e.g. \"go 1.27 release notes\".",
			},
			"max_results": map[string]any{
				"type":        "integer",
				"description": fmt.Sprintf("Optional number of results to return (default %d, max %d).", opts.MaxResults, webSearchMaxResults),
			},
		},
		"required": []string{"query"},
	})
}

// Execute 执行搜索；任何失败都作为可重试的错误文本回给模型，回合不中断。
func (t *WebSearchTool) Execute(args string) (string, ToolStatus) {
	return t.ExecuteWithContext(context.Background(), args)
}

// ExecuteWithContext 实现 ContextTool：用户 Stop / Shutdown 取消时立即中止搜索请求。
func (t *WebSearchTool) ExecuteWithContext(ctx context.Context, args string) (string, ToolStatus) {
	params, err := parseToolArgs[webSearchParams](args)
	if err != nil {
		return toolError(err)
	}
	query := strings.TrimSpace(params.Query)
	if query == "" {
		return toolError(errcode.New(errcode.ErrWebSearchQueryIsRequired))
	}
	// 一次执行内固定使用同一份配置快照，避免中途改配置造成前后不一致。
	opts := t.options()
	// 描述声明 max_results「默认 5、上限 10」：漏传走配置默认值，
	// 显式传 0/负数不在声明语义内，报错而非静默回退默认值。
	limit := opts.MaxResults
	if params.MaxResults != nil {
		if *params.MaxResults <= 0 {
			return "Error: 'max_results' must be a positive number", ToolStatusError
		}
		limit = *params.MaxResults
	}
	if limit > webSearchMaxResults {
		limit = webSearchMaxResults
	}

	var results []webSearchResult
	switch opts.Provider {
	case "brave":
		results, err = t.searchBrave(ctx, query, limit, opts.BraveAPIKey)
	case "tavily":
		results, err = t.searchTavily(ctx, query, limit, opts.TavilyAPIKey)
	default:
		results, err = t.searchDuckDuckGo(ctx, query, limit)
	}
	if err != nil {
		return toolError(err)
	}
	if len(results) == 0 {
		return fmt.Sprintf("No web results found for %q.", query), ToolStatusSuccess
	}
	return formatWebSearchResults(query, results), ToolStatusSuccess
}

// doRequest 发送请求并读取响应体，统一执行状态码与读取上限检查。
func (t *WebSearchTool) doRequest(ctx context.Context, req *http.Request) ([]byte, error) {
	resp, err := t.client.Do(req.WithContext(ctx))
	if err != nil {
		return nil, errcode.Errorf(errcode.ErrWebSearchRequestFailed, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("web_search: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, webFetchMaxBytes))
	if err != nil {
		return nil, errcode.Errorf(errcode.ErrWebSearchFailedToReadResponse, err)
	}
	return body, nil
}

// searchBrave 调用 Brave Search API。
func (t *WebSearchTool) searchBrave(ctx context.Context, query string, limit int, apiKey string) ([]webSearchResult, error) {
	if apiKey == "" {
		return nil, errcode.New(errcode.ErrWebSearchBraveApiKeyIsNotConfigured)
	}
	u, err := url.Parse(t.braveEndpoint)
	if err != nil {
		return nil, errcode.Errorf(errcode.ErrWebSearchInvalidEndpointUrl, err)
	}
	q := u.Query()
	q.Set("q", query)
	q.Set("count", strconv.Itoa(limit))
	u.RawQuery = q.Encode()

	req, err := http.NewRequest(http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Subscription-Token", apiKey)
	body, err := t.doRequest(ctx, req)
	if err != nil {
		return nil, err
	}

	var payload struct {
		Web struct {
			Results []struct {
				Title       string `json:"title"`
				URL         string `json:"url"`
				Description string `json:"description"`
			} `json:"results"`
		} `json:"web"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, errcode.Errorf(errcode.ErrWebSearchFailedToParseBraveResponse, err)
	}
	results := make([]webSearchResult, 0, len(payload.Web.Results))
	for _, r := range payload.Web.Results {
		results = append(results, webSearchResult{
			Title:   cleanSearchText(r.Title),
			URL:     strings.TrimSpace(r.URL),
			Snippet: cleanSearchSnippet(r.Description),
		})
	}
	return trimResults(results, limit), nil
}

// searchTavily 调用 Tavily Search API（JSON POST）。
func (t *WebSearchTool) searchTavily(ctx context.Context, query string, limit int, apiKey string) ([]webSearchResult, error) {
	if apiKey == "" {
		return nil, errcode.New(errcode.ErrWebSearchTavilyApiKeyIsNotConfigured)
	}
	reqBody, err := json.Marshal(map[string]any{
		"api_key":     apiKey,
		"query":       query,
		"max_results": limit,
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, t.tavilyEndpoint, strings.NewReader(string(reqBody)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	body, err := t.doRequest(ctx, req)
	if err != nil {
		return nil, err
	}

	var payload struct {
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Content string `json:"content"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, errcode.Errorf(errcode.ErrWebSearchFailedToParseTavilyResponse, err)
	}
	results := make([]webSearchResult, 0, len(payload.Results))
	for _, r := range payload.Results {
		results = append(results, webSearchResult{
			Title:   cleanSearchText(r.Title),
			URL:     strings.TrimSpace(r.URL),
			Snippet: cleanSearchSnippet(r.Content),
		})
	}
	return trimResults(results, limit), nil
}

// searchDuckDuckGo 抓取 DuckDuckGo 的 HTML 结果页并解析。
// 结果链接常被包装成 //duckduckgo.com/l/?uddg=<encoded>，需要还原真实地址。
func (t *WebSearchTool) searchDuckDuckGo(ctx context.Context, query string, limit int) ([]webSearchResult, error) {
	u, err := url.Parse(t.ddgEndpoint)
	if err != nil {
		return nil, errcode.Errorf(errcode.ErrWebSearchInvalidEndpointUrl, err)
	}
	q := u.Query()
	q.Set("q", query)
	u.RawQuery = q.Encode()

	req, err := http.NewRequest(http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "desktop-agent/1.0")
	req.Header.Set("Accept", "text/html")
	body, err := t.doRequest(ctx, req)
	if err != nil {
		return nil, err
	}

	doc, perr := html.Parse(strings.NewReader(string(body)))
	if perr != nil {
		return nil, errcode.Errorf(errcode.ErrWebSearchFailedToParseDuckduckgoPage, perr)
	}
	var hrefs, titles, snippets []string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "a" {
			if hasClass(n, "result__a") {
				hrefs = append(hrefs, cleanDuckDuckGoURL(attr(n, "href")))
				titles = append(titles, cleanSearchText(nodeText(n)))
			}
		}
		if n.Type == html.ElementNode && hasClass(n, "result__snippet") {
			snippets = append(snippets, cleanSearchText(nodeText(n)))
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)

	results := make([]webSearchResult, 0, len(hrefs))
	for i, href := range hrefs {
		if href == "" {
			continue
		}
		r := webSearchResult{Title: titles[i], URL: href}
		if i < len(snippets) {
			r.Snippet = truncateSnippet(snippets[i])
		}
		results = append(results, r)
		if len(results) >= limit {
			break
		}
	}
	return results, nil
}

// hasClass 报告元素是否包含指定 class。
func hasClass(n *html.Node, class string) bool {
	for _, c := range strings.Fields(attr(n, "class")) {
		if c == class {
			return true
		}
	}
	return false
}

// attr 返回元素的属性值（不存在时为空）。
func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

// nodeText 汇总节点下所有文本。
func nodeText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.TextNode {
			b.WriteString(node.Data)
			return
		}
		for c := node.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

// cleanDuckDuckGoURL 还原 DuckDuckGo 的跳转包装，返回真实目标地址。
func cleanDuckDuckGoURL(href string) string {
	href = strings.TrimSpace(href)
	if href == "" {
		return ""
	}
	if strings.HasPrefix(href, "//") {
		href = "https:" + href
	}
	u, err := url.Parse(href)
	if err != nil {
		return href
	}
	if target := u.Query().Get("uddg"); target != "" {
		if decoded, derr := url.QueryUnescape(target); derr == nil {
			return decoded
		}
		return target
	}
	return href
}

// cleanSearchText 压掉空白并去掉可能夹带的 HTML 标签。
func cleanSearchText(s string) string {
	s = htmlToText(s)
	return strings.Join(strings.Fields(s), " ")
}

// cleanSearchSnippet 在 cleanSearchText 基础上按字符上限截断。
func cleanSearchSnippet(s string) string {
	return truncateSnippet(cleanSearchText(s))
}

// truncateSnippet 按字符上限裁剪摘要。
func truncateSnippet(s string) string {
	if len([]rune(s)) <= webSearchMaxSnippet {
		return s
	}
	return textutil.TruncateStr(s, webSearchMaxSnippet) + "…"
}

// trimResults 把结果数裁剪到 limit。
func trimResults(results []webSearchResult, limit int) []webSearchResult {
	if limit > 0 && len(results) > limit {
		return results[:limit]
	}
	return results
}

// formatWebSearchResults 把结果渲染成给模型阅读的列表文本。
func formatWebSearchResults(query string, results []webSearchResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Search results for %q:\n", query)
	for i, r := range results {
		title := r.Title
		if title == "" {
			title = "(untitled)"
		}
		fmt.Fprintf(&b, "\n%d. %s\n   %s\n", i+1, title, r.URL)
		if r.Snippet != "" {
			fmt.Fprintf(&b, "   %s\n", r.Snippet)
		}
	}
	return b.String()
}
