package config

import "strings"

// 联网搜索后端的取值（webSearch 段的 provider）。
const (
	WebSearchProviderDuckDuckGo = "duckduckgo" // 抓取 html.duckduckgo.com，无需 Key
	WebSearchProviderBrave      = "brave"      // Brave Search API，需要 Subscription Token
	WebSearchProviderTavily     = "tavily"     // Tavily Search API，需要 API Key
)

// 联网搜索的结果数默认值与上限（webSearch 段的 maxResults）。
const (
	defaultWebSearchResults = 5
	maxWebSearchResults     = 10
)

// WebSearchConfig 是 web_search 工具的配置（持久化于 config.json 的 webSearch 段）。
// Provider 决定走哪个后端；Brave/Tavily 的 Key 留空时该后端不可用。
type WebSearchConfig struct {
	Provider     string `json:"provider"`               // 后端：duckduckgo（默认）/ brave / tavily
	BraveAPIKey  string `json:"braveApiKey,omitempty"`  // Brave Search 的 X-Subscription-Token
	TavilyAPIKey string `json:"tavilyApiKey,omitempty"` // Tavily 的 API Key
	MaxResults   int    `json:"maxResults"`             // 单次返回结果数（默认 5，上限 10）
}

// defaultWebSearchConfig 返回联网搜索的默认配置：DuckDuckGo 零配置可用。
func defaultWebSearchConfig() WebSearchConfig {
	return WebSearchConfig{Provider: WebSearchProviderDuckDuckGo, MaxResults: defaultWebSearchResults}
}

// normalizeWebSearch 规范化联网搜索配置：未知 provider 回退 DuckDuckGo，
// Key 去首尾空白，结果数落在 [1, maxWebSearchResults] 区间。
func normalizeWebSearch(c WebSearchConfig) WebSearchConfig {
	c.Provider = strings.ToLower(strings.TrimSpace(c.Provider))
	switch c.Provider {
	case WebSearchProviderBrave, WebSearchProviderTavily, WebSearchProviderDuckDuckGo:
	default:
		c.Provider = WebSearchProviderDuckDuckGo
	}
	c.BraveAPIKey = strings.TrimSpace(c.BraveAPIKey)
	c.TavilyAPIKey = strings.TrimSpace(c.TavilyAPIKey)
	if c.MaxResults <= 0 {
		c.MaxResults = defaultWebSearchResults
	}
	if c.MaxResults > maxWebSearchResults {
		c.MaxResults = maxWebSearchResults
	}
	return c
}

// WebSearchInfo 返回联网搜索配置的线程安全副本。
func (c *Config) WebSearchInfo() WebSearchConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.webSearch
}

// SetWebSearch 更新联网搜索配置并落盘；方向非法时回退 DuckDuckGo，
// 结果数限制在允许区间（避免把无约束的数值直接透给后端）。
func (c *Config) SetWebSearch(cfg WebSearchConfig) error {
	c.mu.Lock()
	snap := c.snapshotLocked()
	defer c.mu.Unlock()
	c.webSearch = normalizeWebSearch(cfg)
	return c.saveOrRestore(snap)
}
