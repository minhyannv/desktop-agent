package agent

import (
	"context"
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

// NewModelHTTPClient 按模型配置构建 HTTP 客户端（代理与超时）。
func NewModelHTTPClient(cfg config.ModelConfig) *http.Client { return newHTTPClient(cfg) }

// newHTTPClient 按模型配置构建 HTTP 客户端（代理与超时）。
func newHTTPClient(cfg config.ModelConfig) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if cfg.ProxyURL != "" {
		if u, err := url.Parse(cfg.ProxyURL); err == nil {
			tr.Proxy = http.ProxyURL(u)
		}
	}
	hc := &http.Client{Transport: tr}
	if cfg.TimeoutSeconds > 0 {
		hc.Timeout = time.Duration(cfg.TimeoutSeconds) * time.Second
	}
	return hc
}

// NewModelClient 按模型完整配置构建 OpenAI 兼容客户端。
// 支持自定义请求头、超时、代理、Azure api-key/api-version 与自定义 BaseURL。
func NewModelClient(cfg config.ModelConfig) openai.Client {
	opts := []option.RequestOption{
		option.WithAPIKey(cfg.APIKey),
		option.WithHTTPClient(newHTTPClient(cfg)),
	}
	base := strings.TrimSpace(cfg.BaseURL)
	kind := strings.ToLower(strings.TrimSpace(cfg.APIKind))
	if kind == config.APIKindAnthropic && base == "" {
		base = "https://api.anthropic.com/v1"
	}
	if kind == config.APIKindAzure {
		if base != "" && !strings.Contains(base, "/deployments/") {
			base = strings.TrimRight(base, "/") + "/openai/deployments/" + url.PathEscape(cfg.RequestModel())
		}
		opts = append(opts, option.WithHeader("api-key", cfg.APIKey))
		ver := strings.TrimSpace(cfg.APIVersion)
		if ver == "" {
			ver = "2024-06-01"
		}
		opts = append(opts, option.WithQuery("api-version", ver))
	}
	if base != "" {
		opts = append(opts, option.WithBaseURL(base))
	}
	for k, v := range cfg.Headers {
		if strings.TrimSpace(k) != "" {
			opts = append(opts, option.WithHeader(k, v))
		}
	}
	return openai.NewClient(opts...)
}

// modelLimiter 是每模型并发信号量管理器。
type modelLimiter struct {
	mu   sync.Mutex
	sems map[string]chan struct{}
}

func newModelLimiter() *modelLimiter {
	return &modelLimiter{sems: make(map[string]chan struct{})}
}

func (l *modelLimiter) acquire(ctx context.Context, name string, limit int) (func(), error) {
	if l == nil || limit <= 0 {
		return func() {}, nil
	}
	l.mu.Lock()
	ch := l.sems[name]
	if ch == nil || cap(ch) != limit {
		ch = make(chan struct{}, limit)
		l.sems[name] = ch
	}
	l.mu.Unlock()
	select {
	case ch <- struct{}{}:
		return func() { <-ch }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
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
		if !a.cfg.IsModelUnavailable(c.cfg.Name) {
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
