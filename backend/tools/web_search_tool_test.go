package tools

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// newTestSearchTool 用裸 client + 指向本地服务器的端点构造工具。
func newTestSearchTool(opts WebSearchOptions, endpoint string) *WebSearchTool {
	if opts.MaxResults <= 0 {
		opts.MaxResults = webSearchDefaultResults
	}
	return &WebSearchTool{
		opts:           opts,
		client:         &http.Client{Timeout: 2 * time.Second},
		braveEndpoint:  endpoint,
		tavilyEndpoint: endpoint,
		ddgEndpoint:    endpoint,
	}
}

func TestWebSearchBrave(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("Brave 应使用 GET, got %s", r.Method)
		}
		if got := r.Header.Get("X-Subscription-Token"); got != "brave-key" {
			t.Errorf("缺少 Brave Subscription Token, got %q", got)
		}
		if got := r.URL.Query().Get("q"); got != "golang" {
			t.Errorf("查询词未透传, got %q", got)
		}
		if got := r.URL.Query().Get("count"); got != "3" {
			t.Errorf("count 未透传, got %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"web":{"results":[
			{"title":"Go <b>Docs</b>","url":"https://go.dev/doc","description":"The Go &amp; language"},
			{"title":"Second","url":"https://example.com/2","description":"Snippet 2"}
		]}}`)
	}))
	defer srv.Close()

	tool := newTestSearchTool(WebSearchOptions{Provider: "brave", BraveAPIKey: "brave-key", MaxResults: 3}, srv.URL)
	out, status := tool.Execute(`{"query":"golang","max_results":3}`)
	if status != ToolStatusSuccess {
		t.Fatalf("状态=%s 输出=%s", status, out)
	}
	for _, want := range []string{`Search results for "golang"`, "Go Docs", "https://go.dev/doc", "The Go & language", "https://example.com/2"} {
		if !strings.Contains(out, want) {
			t.Errorf("输出缺少 %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "<b>") {
		t.Error("摘要里的 HTML 标签未被清理")
	}
}

func TestWebSearchTavily(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("Tavily 应使用 POST, got %s", r.Method)
		}
		var body struct {
			APIKey     string `json:"api_key"`
			Query      string `json:"query"`
			MaxResults int    `json:"max_results"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("请求体不是合法 JSON: %v", err)
		}
		if body.APIKey != "tv-key" || body.Query != "golang" || body.MaxResults != 2 {
			t.Errorf("请求体不符: %+v", body)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"results":[{"title":"Tavily Hit","url":"https://example.com/t","content":"A short summary"}]}`)
	}))
	defer srv.Close()

	tool := newTestSearchTool(WebSearchOptions{Provider: "tavily", TavilyAPIKey: "tv-key", MaxResults: 2}, srv.URL)
	out, status := tool.Execute(`{"query":"golang"}`)
	if status != ToolStatusSuccess {
		t.Fatalf("状态=%s 输出=%s", status, out)
	}
	for _, want := range []string{"Tavily Hit", "https://example.com/t", "A short summary"} {
		if !strings.Contains(out, want) {
			t.Errorf("输出缺少 %q:\n%s", want, out)
		}
	}
}

func TestWebSearchDuckDuckGo(t *testing.T) {
	page := `<html><body>
		<div class="result">
			<a class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fgo.dev%2Fdoc%2F&amp;rut=x">Go Docs</a>
			<a class="result__snippet" href="#">The <b>Go</b> language docs</a>
		</div>
		<div class="result">
			<a class="result__a" href="https://example.com/b">Second &amp; More</a>
			<a class="result__snippet" href="#">Another snippet</a>
		</div>
	</body></html>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("q"); got != "go docs" {
			t.Errorf("查询词未透传, got %q", got)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, page)
	}))
	defer srv.Close()

	tool := newTestSearchTool(WebSearchOptions{Provider: "duckduckgo"}, srv.URL)
	out, status := tool.Execute(`{"query":"go docs"}`)
	if status != ToolStatusSuccess {
		t.Fatalf("状态=%s 输出=%s", status, out)
	}
	for _, want := range []string{"https://go.dev/doc/", "Second & More", "Another snippet", "The Go language docs"} {
		if !strings.Contains(out, want) {
			t.Errorf("输出缺少 %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "uddg=") {
		t.Error("DuckDuckGo 跳转包装未还原为真实地址")
	}
}

func TestWebSearchFailurePaths(t *testing.T) {
	t.Run("missing brave key", func(t *testing.T) {
		tool := NewWebSearchTool(WebSearchOptions{Provider: "brave"})
		out, status := tool.Execute(`{"query":"x"}`)
		if status != ToolStatusError || !strings.Contains(out, "Brave API Key") {
			t.Errorf("缺 Key 应返回 error, got %s %q", status, out)
		}
	})
	t.Run("missing tavily key", func(t *testing.T) {
		tool := NewWebSearchTool(WebSearchOptions{Provider: "tavily"})
		out, status := tool.Execute(`{"query":"x"}`)
		if status != ToolStatusError || !strings.Contains(out, "Tavily API Key") {
			t.Errorf("缺 Key 应返回 error, got %s %q", status, out)
		}
	})
	t.Run("http error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()
		out, status := newTestSearchTool(WebSearchOptions{Provider: "brave", BraveAPIKey: "k"}, srv.URL).Execute(`{"query":"x"}`)
		if status != ToolStatusError || !strings.Contains(out, "HTTP 500") {
			t.Errorf("后端 5xx 应返回 error, got %s %q", status, out)
		}
	})
	t.Run("empty query", func(t *testing.T) {
		out, status := NewWebSearchTool(WebSearchOptions{}).Execute(`{"query":"  "}`)
		if status != ToolStatusError || !strings.Contains(out, "query 不能为空") {
			t.Errorf("空查询应返回 error, got %s %q", status, out)
		}
	})
	t.Run("malformed args", func(t *testing.T) {
		out, status := NewWebSearchTool(WebSearchOptions{}).Execute(`not-json`)
		if status != ToolStatusError {
			t.Errorf("非法参数应返回 error, got %s %q", status, out)
		}
	})
}

// 动态配置 provider：配置变更后同一实例的下一次定义与执行立即使用新值。
func TestWebSearchToolDynamicProvider(t *testing.T) {
	var (
		braveKey string
		postBody struct {
			APIKey     string `json:"api_key"`
			MaxResults int    `json:"max_results"`
		}
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			if err := json.NewDecoder(r.Body).Decode(&postBody); err != nil {
				t.Errorf("请求体不是合法 JSON: %v", err)
			}
			fmt.Fprint(w, `{"results":[{"title":"Tavily Hit","url":"https://example.com/t","content":"summary"}]}`)
			return
		}
		braveKey = r.Header.Get("X-Subscription-Token")
		if got := r.URL.Query().Get("count"); got != "2" {
			t.Errorf("Brave count = %q, want 2", got)
		}
		fmt.Fprint(w, `{"web":{"results":[{"title":"Brave Hit","url":"https://example.com/b","description":"desc"}]}}`)
	}))
	defer srv.Close()

	cur := WebSearchOptions{Provider: "brave", BraveAPIKey: "old-key", MaxResults: 2}
	tool := NewWebSearchToolWithProvider(WebSearchOptionsFunc(func() WebSearchOptions { return cur }))
	tool.client = &http.Client{Timeout: 2 * time.Second}
	tool.braveEndpoint = srv.URL
	tool.tavilyEndpoint = srv.URL

	out, status := tool.Execute(`{"query":"golang"}`)
	if status != ToolStatusSuccess || !strings.Contains(out, "Brave Hit") || braveKey != "old-key" {
		t.Fatalf("首次执行未走初始配置: status=%s key=%q out=%s", status, braveKey, out)
	}

	// 切换后端与 Key/结果数后无需重建工具，下一次调用立即生效。
	cur = WebSearchOptions{Provider: "tavily", TavilyAPIKey: "new-key", MaxResults: 4}
	def, err := json.Marshal(tool.Definition())
	if err != nil {
		t.Fatalf("序列化定义失败: %v", err)
	}
	if !strings.Contains(string(def), "default 4, max 10") {
		t.Errorf("定义中的默认结果数未随配置更新: %s", def)
	}
	out, status = tool.Execute(`{"query":"golang"}`)
	if status != ToolStatusSuccess || !strings.Contains(out, "Tavily Hit") {
		t.Fatalf("切换后执行失败: status=%s out=%s", status, out)
	}
	if postBody.APIKey != "new-key" || postBody.MaxResults != 4 {
		t.Errorf("切换后请求体未用新配置: %+v", postBody)
	}
}

// 构造期将非法 provider 回退为 duckduckgo，并将结果数限定在默认值与上限之间。
func TestNewWebSearchToolDefaults(t *testing.T) {
	tool := NewWebSearchTool(WebSearchOptions{Provider: "bogus", MaxResults: 999})
	opts := tool.options()
	if opts.Provider != "duckduckgo" {
		t.Errorf("非法 provider 应回退 duckduckgo, got %q", opts.Provider)
	}
	if opts.MaxResults != webSearchMaxResults {
		t.Errorf("结果数应被收敛到 %d, got %d", webSearchMaxResults, opts.MaxResults)
	}
	if tool.Name() != "web_search" {
		t.Errorf("工具名=%q", tool.Name())
	}
}
