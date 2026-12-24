package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"desktop-agent/backend/config"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
)

const (
	// maxCachedTransports / maxCachedClients 限制按配置缓存的连接池与客户端数量，
	// 避免频繁切换模型或编辑配置导致缓存无界增长。
	maxCachedTransports = 16
	maxCachedClients    = 64
)

// modelClientCache 是进程内共享的 HTTP Transport 与 OpenAI 客户端缓存。
// 可变状态封装在结构体内，由 mu 保护；缓存淘汰时仅关闭空闲连接，不影响在途请求。
type modelClientCache struct {
	mu           sync.Mutex
	transports   map[string]*http.Transport
	transportSeq []string
	clients      map[string]openai.Client
	clientSeq    []string
}

var sharedModelClientCache = &modelClientCache{
	transports: make(map[string]*http.Transport),
	clients:    make(map[string]openai.Client),
}

// NewModelHTTPClient 按模型配置构建 HTTP 客户端（代理与超时）。
func NewModelHTTPClient(cfg config.ModelConfig) *http.Client { return newHTTPClient(cfg) }

// transportFor 返回按代理地址共享的 Transport；同一代理复用连接池。
func transportFor(proxyRaw string) *http.Transport {
	key := ""
	var proxyURL *url.URL
	if p := strings.TrimSpace(proxyRaw); p != "" {
		if u, err := url.Parse(p); err == nil {
			proxyURL = u
			key = p
		}
	}
	c := sharedModelClientCache
	c.mu.Lock()
	defer c.mu.Unlock()
	if tr, ok := c.transports[key]; ok {
		return tr
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if proxyURL != nil {
		tr.Proxy = http.ProxyURL(proxyURL)
	}
	if len(c.transports) >= maxCachedTransports {
		oldest := c.transportSeq[0]
		c.transportSeq = c.transportSeq[1:]
		if old, ok := c.transports[oldest]; ok {
			delete(c.transports, oldest)
			old.CloseIdleConnections()
		}
	}
	c.transports[key] = tr
	c.transportSeq = append(c.transportSeq, key)
	return tr
}

// newHTTPClient 按模型配置构建 HTTP 客户端（共享代理 Transport，独立超时）。
// 未配置超时（<=0）时使用默认上限，避免端点挂起让回合无限等待。
func newHTTPClient(cfg config.ModelConfig) *http.Client {
	timeout := config.DefaultModelTimeoutSeconds * time.Second
	if cfg.TimeoutSeconds > 0 {
		timeout = time.Duration(cfg.TimeoutSeconds) * time.Second
	}
	return &http.Client{Transport: transportFor(cfg.ProxyURL), Timeout: timeout}
}

// modelClientCacheKey 描述影响 OpenAI 兼容客户端连接行为的字段。
// 采样参数与 ExtraBody 属于请求参数，不进缓存键。
type modelClientCacheKey struct {
	BaseURL        string            `json:"baseUrl"`
	APIKey         string            `json:"apiKey"`
	APIKind        string            `json:"apiKind"`
	APIVersion     string            `json:"apiVersion"`
	ProxyURL       string            `json:"proxyUrl"`
	TimeoutSeconds int               `json:"timeoutSeconds"`
	Headers        map[string]string `json:"headers"`
}

// NewModelClient 按模型完整配置构建 OpenAI 兼容客户端。
// 支持自定义请求头、超时、代理、Azure api-key/api-version 与自定义 BaseURL。
// 连接配置相同的客户端复用同一实例与底层连接池。
func NewModelClient(cfg config.ModelConfig) openai.Client {
	base := strings.TrimSpace(cfg.BaseURL)
	kind := strings.ToLower(strings.TrimSpace(cfg.APIKind))
	version := strings.TrimSpace(cfg.APIVersion)
	if kind == config.APIKindAnthropic && base == "" {
		base = "https://api.anthropic.com/v1"
	}
	if kind == config.APIKindAzure {
		if base != "" && !strings.Contains(base, "/deployments/") {
			base = strings.TrimRight(base, "/") + "/openai/deployments/" + url.PathEscape(cfg.RequestModel())
		}
		if version == "" {
			version = "2024-06-01"
		}
	}
	headers := make(map[string]string, len(cfg.Headers))
	for k, v := range cfg.Headers {
		if strings.TrimSpace(k) != "" {
			headers[k] = v
		}
	}
	keyBytes, _ := json.Marshal(modelClientCacheKey{
		BaseURL: base, APIKey: cfg.APIKey, APIKind: kind, APIVersion: version,
		ProxyURL: strings.TrimSpace(cfg.ProxyURL), TimeoutSeconds: cfg.TimeoutSeconds, Headers: headers,
	})
	key := string(keyBytes)
	c := sharedModelClientCache
	c.mu.Lock()
	if client, ok := c.clients[key]; ok {
		c.mu.Unlock()
		return client
	}
	c.mu.Unlock()

	opts := []option.RequestOption{
		option.WithAPIKey(cfg.APIKey),
		option.WithHTTPClient(newHTTPClient(cfg)),
	}
	if kind == config.APIKindAzure {
		opts = append(opts, option.WithHeader("api-key", cfg.APIKey))
		opts = append(opts, option.WithQuery("api-version", version))
	}
	if base != "" {
		opts = append(opts, option.WithBaseURL(base))
	}
	for k, v := range headers {
		opts = append(opts, option.WithHeader(k, v))
	}
	client := openai.NewClient(opts...)

	c.mu.Lock()
	if existing, ok := c.clients[key]; ok {
		c.mu.Unlock()
		return existing
	}
	if len(c.clients) >= maxCachedClients {
		oldest := c.clientSeq[0]
		c.clientSeq = c.clientSeq[1:]
		delete(c.clients, oldest)
	}
	c.clients[key] = client
	c.clientSeq = append(c.clientSeq, key)
	c.mu.Unlock()
	return client
}

// limitState 是单个模型的动态并发状态：limit 可随配置变更，
// notify 在释放或容量变化时关闭并替换，唤醒全部等待者重新检查条件。
type limitState struct {
	active int
	limit  int
	notify chan struct{}
}

func (st *limitState) wakeLocked() {
	close(st.notify)
	st.notify = make(chan struct{})
}

// modelLimiter 是每模型并发限制管理器（支持运行时调整 limit）。
type modelLimiter struct {
	mu    sync.Mutex
	state map[string]*limitState
}

func newModelLimiter() *modelLimiter {
	return &modelLimiter{state: make(map[string]*limitState)}
}

func (l *modelLimiter) acquire(ctx context.Context, name string, limit int) (func(), error) {
	if l == nil {
		return func() {}, nil
	}
	l.mu.Lock()
	st := l.state[name]
	if st == nil {
		st = &limitState{limit: limit, notify: make(chan struct{})}
		l.state[name] = st
	} else if st.limit != limit {
		st.limit = limit
		st.wakeLocked()
	}
	for {
		if st.limit <= 0 {
			l.mu.Unlock()
			return func() {}, nil
		}
		if st.active < st.limit {
			st.active++
			l.mu.Unlock()
			released := false
			return func() {
				l.mu.Lock()
				defer l.mu.Unlock()
				if released {
					return
				}
				released = true
				st.active--
				st.wakeLocked()
			}, nil
		}
		ch := st.notify
		l.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ch:
		}
		l.mu.Lock()
	}
}

// modelCandidate 是一次模型调用尝试的目标。
type modelCandidate struct {
	cfg    config.ModelConfig
	client openai.Client
}

// modelCandidates 构造当前回合的候选模型链：主模型 + 配置的回退模型，
// 跳过处于冷却期且仍有其它可用候选的模型。
func (a *Agent) modelCandidates(st *turnState) []modelCandidate {
	primary := modelCandidate{cfg: st.modelConfig, client: st.client}
	if primary.client.Options == nil {
		primary.client = NewModelClient(primary.cfg)
	}
	all := []modelCandidate{primary}
	if a.cfg != nil {
		info := a.cfg.LLMInfo()
		for _, name := range a.cfg.ModelRoutingInfo().FallbackModels {
			if name == primary.cfg.Name {
				continue
			}
			for _, m := range info.Models {
				if m.Name == name && !m.Disabled {
					all = append(all, modelCandidate{cfg: m, client: NewModelClient(m)})
					break
				}
			}
		}
	}
	if a.cfg == nil {
		return all
	}
	usable := make([]modelCandidate, 0, len(all))
	for _, c := range all {
		if !a.health.IsModelUnavailable(c.cfg.Name) {
			usable = append(usable, c)
		}
	}
	if len(usable) == 0 {
		return all[:1] // 全部冷却时仍尝试主模型
	}
	return usable
}

// streamDisabled 按模型名记录端点不支持流式。
func (m *ModelSelector) streamDisabledFor(name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.streamDisabled[name]
}

func (m *ModelSelector) disableStreamingFor(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.streamDisabled == nil {
		m.streamDisabled = make(map[string]bool)
	}
	m.streamDisabled[name] = true
}

// errNoModel 表示没有可用模型候选。
var errNoModel = errors.New("no available model")

// requestModel 返回候选实际请求的模型 ID。
func candidateModel(c modelCandidate) string { return c.cfg.RequestModel() }

func formatModelError(model string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("model %s: %w", model, err)
}
