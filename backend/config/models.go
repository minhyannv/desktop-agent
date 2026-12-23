package config

import (
	"fmt"
	"math"
	"net/url"
	"strings"
)

// ModelConfig 描述列表里的一个可切换模型。Name 既是显示名，也是发给 API 的
// model 参数。BaseURL / APIKey 必填：每个模型独占自己的连接参数，
// 同一个列表可以混用不同供应商的模型，互不共享。
// 可选生成参数为空（nil / 空串）时不发送，使用端点默认值。
type ModelConfig struct {
	Name    string `json:"name"`              // 显示名与配置引用键（唯一）
	ModelID string `json:"modelId,omitempty"` // 发给 API 的模型 ID；留空使用 Name
	BaseURL string `json:"baseUrl"`
	APIKey  string `json:"apiKey"`

	// 协议与连接选项。
	APIKind        string            `json:"apiKind,omitempty"`        // chat（默认）/ responses / azure / anthropic
	APIVersion     string            `json:"apiVersion,omitempty"`     // Azure OpenAI api-version
	Headers        map[string]string `json:"headers,omitempty"`        // 自定义请求头
	ExtraBody      map[string]any    `json:"extraBody,omitempty"`      // 额外 JSON 请求体字段
	TimeoutSeconds int               `json:"timeoutSeconds,omitempty"` // 单次请求超时（秒，0=默认）
	ProxyURL       string            `json:"proxyUrl,omitempty"`       // HTTP/SOCKS5 代理
	Stream         *bool             `json:"stream,omitempty"`         // 是否使用流式（nil=true）
	MaxConcurrency int               `json:"maxConcurrency,omitempty"` // 每模型并发上限（0=不限）
	Disabled       bool              `json:"disabled,omitempty"`       // 从模型选择器/回退链中停用

	Temperature      *float64 `json:"temperature,omitempty"`      // 0-2，采样温度
	TopP             *float64 `json:"topP,omitempty"`             // 0-1，核采样
	MaxTokens        *int     `json:"maxTokens,omitempty"`        // 单次输出上限；留空走内置 8192/65536 恢复
	FrequencyPenalty *float64 `json:"frequencyPenalty,omitempty"` // -2~2，重复惩罚
	PresencePenalty  *float64 `json:"presencePenalty,omitempty"`  // -2~2，话题惩罚
	Seed             *int64   `json:"seed,omitempty"`             // 随机种子
	ReasoningEffort  string   `json:"reasoningEffort,omitempty"`  // 思考强度：留空不传，none/minimal/low/medium/high/xhigh/max

	// 能力声明：上下文窗口、工具调用、视觉输入与计价（每百万 token 美元）。
	ContextWindow   int     `json:"contextWindow,omitempty"`   // 0 = 使用内置默认值
	Vision          bool    `json:"vision,omitempty"`          // 是否支持图片输入
	SupportsTools   *bool   `json:"supportsTools,omitempty"`   // nil = 支持工具调用
	InputPrice      float64 `json:"inputPrice,omitempty"`      // 输入单价（每 1M tokens）
	OutputPrice     float64 `json:"outputPrice,omitempty"`     // 输出单价（每 1M tokens）
	CacheInputPrice float64 `json:"cacheInputPrice,omitempty"` // 缓存输入单价（每 1M tokens；0=沿用输入单价）
	Currency        string  `json:"currency,omitempty"`        // 计价货币（默认 USD）
	Keychain        bool    `json:"keychain,omitempty"`        // APIKey 存入系统钥匙串，config.json 不落明文

	// 请求体可选参数。
	Stop            []string `json:"stop,omitempty"`
	ResponseFormat  string   `json:"responseFormat,omitempty"`  // "" | text | json_object
	ToolChoice      string   `json:"toolChoice,omitempty"`      // "" | auto | none | required
	ReasoningBudget *int     `json:"reasoningBudget,omitempty"` // 推理预算 tokens（可选）
}

// RequestModel 返回实际发给 API 的模型 ID（未单独设置时回退 Name）。
func (m ModelConfig) RequestModel() string {
	if id := strings.TrimSpace(m.ModelID); id != "" {
		return id
	}
	return m.Name
}

// StreamEnabled 报告是否允许流式输出（未配置时默认开启）。
func (m ModelConfig) StreamEnabled() bool {
	return m.Stream == nil || *m.Stream
}

// 支持的 API 协议类型。
const (
	APIKindChat      = "chat"
	APIKindResponses = "responses"
	APIKindAzure     = "azure"
	APIKindAnthropic = "anthropic"
)

// ValidAPIKind 报告 API 协议类型是否合法（空串按 chat 处理）。
func ValidAPIKind(kind string) bool {
	switch kind {
	case "", APIKindChat, APIKindResponses, APIKindAzure, APIKindAnthropic:
		return true
	}
	return false
}

// SupportsToolCalls 报告模型是否声明支持工具调用（未声明时默认支持）。
func (m ModelConfig) SupportsToolCalls() bool {
	return m.SupportsTools == nil || *m.SupportsTools
}

// reasoningEffortValues 是允许的思考强度取值（规范化小写）。
var reasoningEffortValues = map[string]bool{
	"": true, "none": true, "minimal": true, "low": true,
	"medium": true, "high": true, "xhigh": true, "max": true,
}

// ValidReasoningEffort 报告思考强度取值是否合法（大小写/空白不敏感）。
func ValidReasoningEffort(s string) bool {
	return reasoningEffortValues[strings.ToLower(strings.TrimSpace(s))]
}

// cloneModelConfig 深拷贝可选指针字段，避免配置快照与调用方共享可变指针。
func cloneModelConfig(m ModelConfig) ModelConfig {
	if m.Temperature != nil {
		v := *m.Temperature
		m.Temperature = &v
	}
	if m.TopP != nil {
		v := *m.TopP
		m.TopP = &v
	}
	if m.MaxTokens != nil {
		v := *m.MaxTokens
		m.MaxTokens = &v
	}
	if m.FrequencyPenalty != nil {
		v := *m.FrequencyPenalty
		m.FrequencyPenalty = &v
	}
	if m.PresencePenalty != nil {
		v := *m.PresencePenalty
		m.PresencePenalty = &v
	}
	if m.Seed != nil {
		v := *m.Seed
		m.Seed = &v
	}
	if m.SupportsTools != nil {
		v := *m.SupportsTools
		m.SupportsTools = &v
	}
	if m.Stream != nil {
		v := *m.Stream
		m.Stream = &v
	}
	if m.ReasoningBudget != nil {
		v := *m.ReasoningBudget
		m.ReasoningBudget = &v
	}
	if len(m.Headers) > 0 {
		headers := make(map[string]string, len(m.Headers))
		for k, v := range m.Headers {
			headers[k] = v
		}
		m.Headers = headers
	}
	if len(m.ExtraBody) > 0 {
		m.ExtraBody = cloneAnyMap(m.ExtraBody)
	}
	if len(m.Stop) > 0 {
		m.Stop = append([]string(nil), m.Stop...)
	}
	return m
}

func cloneAnyMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = cloneAnyValue(v)
	}
	return out
}

func cloneAnyValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		return cloneAnyMap(x)
	case []any:
		out := make([]any, len(x))
		for i := range x {
			out[i] = cloneAnyValue(x[i])
		}
		return out
	default:
		return v
	}
}

func finiteFloat(p *float64) bool {
	return p == nil || (!math.IsNaN(*p) && !math.IsInf(*p, 0))
}

// modelFileConfig 是 config.json 中 model 段落的磁盘结构。
type modelFileConfig struct {
	Active string        `json:"active"`
	Models []ModelConfig `json:"models"`
}

// hasModel 判断 name 是否存在于模型列表。
func hasModel(models []ModelConfig, name string) bool {
	for _, m := range models {
		if m.Name == name {
			return true
		}
	}
	return false
}

// normalizeModels 校验并规范化整份列表：去首尾空白、禁空名、禁重名，
// BaseURL 可选（不填默认 OpenAI 官方地址），APIKey 必填；
// active 为空时取第一个，active 不在列表里直接报错（避免选中一个无法调用的模型）。
// 返回新切片，不修改入参。
func normalizeModels(models []ModelConfig, active string) ([]ModelConfig, string, error) {
	out := make([]ModelConfig, 0, len(models))
	seen := make(map[string]bool, len(models))
	for _, m := range models {
		m.Name = strings.TrimSpace(m.Name)
		if m.Name == "" {
			return nil, "", fmt.Errorf("模型名称不能为空")
		}
		if seen[m.Name] {
			return nil, "", fmt.Errorf("模型名称重复：%s", m.Name)
		}
		seen[m.Name] = true
		m.BaseURL = strings.TrimSpace(m.BaseURL)
		m.APIKey = strings.TrimSpace(m.APIKey)
		if m.APIKey == "" && !m.Keychain {
			return nil, "", fmt.Errorf("模型 %s 缺少 API Key", m.Name)
		}
		if !finiteFloat(m.Temperature) || (m.Temperature != nil && (*m.Temperature < 0 || *m.Temperature > 2)) {
			return nil, "", fmt.Errorf("模型 %s 的 temperature 需为 0-2 的数字", m.Name)
		}
		if !finiteFloat(m.TopP) || (m.TopP != nil && (*m.TopP < 0 || *m.TopP > 1)) {
			return nil, "", fmt.Errorf("模型 %s 的 top_p 需为 0-1 的数字", m.Name)
		}
		if m.MaxTokens != nil && *m.MaxTokens <= 0 {
			return nil, "", fmt.Errorf("模型 %s 的 max_tokens 需为正整数", m.Name)
		}
		if !finiteFloat(m.FrequencyPenalty) || (m.FrequencyPenalty != nil && (*m.FrequencyPenalty < -2 || *m.FrequencyPenalty > 2)) {
			return nil, "", fmt.Errorf("模型 %s 的 frequency_penalty 需为 -2~2 的数字", m.Name)
		}
		if !finiteFloat(m.PresencePenalty) || (m.PresencePenalty != nil && (*m.PresencePenalty < -2 || *m.PresencePenalty > 2)) {
			return nil, "", fmt.Errorf("模型 %s 的 presence_penalty 需为 -2~2 的数字", m.Name)
		}
		m.ReasoningEffort = strings.ToLower(strings.TrimSpace(m.ReasoningEffort))
		if !ValidReasoningEffort(m.ReasoningEffort) {
			return nil, "", fmt.Errorf("模型 %s 的思考强度无效：%s", m.Name, m.ReasoningEffort)
		}
		m.ModelID = strings.TrimSpace(m.ModelID)
		if m.ModelID == "" {
			m.ModelID = m.Name
		}
		m.APIKind = strings.ToLower(strings.TrimSpace(m.APIKind))
		if m.APIKind == "" {
			m.APIKind = APIKindChat
		}
		if !ValidAPIKind(m.APIKind) {
			return nil, "", fmt.Errorf("模型 %s 的 API 协议类型无效：%s", m.Name, m.APIKind)
		}
		m.APIVersion = strings.TrimSpace(m.APIVersion)
		m.ProxyURL = strings.TrimSpace(m.ProxyURL)
		if m.ProxyURL != "" {
			u, err := url.Parse(m.ProxyURL)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5") || u.Host == "" {
				return nil, "", fmt.Errorf("模型 %s 的代理地址无效：%s", m.Name, m.ProxyURL)
			}
		}
		if m.TimeoutSeconds < 0 || m.TimeoutSeconds > 3600 {
			return nil, "", fmt.Errorf("模型 %s 的超时秒数需在 0-3600 之间", m.Name)
		}
		if m.MaxConcurrency < 0 {
			return nil, "", fmt.Errorf("模型 %s 的并发上限不能为负数", m.Name)
		}
		if len(m.Headers) > 0 {
			cleanHeaders := make(map[string]string, len(m.Headers))
			for k, v := range m.Headers {
				k = strings.TrimSpace(k)
				if k == "" || strings.ContainsAny(k, "\r\n") || strings.ContainsAny(v, "\r\n") {
					return nil, "", fmt.Errorf("模型 %s 的请求头 %q 非法", m.Name, k)
				}
				cleanHeaders[k] = strings.TrimSpace(v)
			}
			m.Headers = cleanHeaders
		}
		m.ResponseFormat = strings.ToLower(strings.TrimSpace(m.ResponseFormat))
		switch m.ResponseFormat {
		case "", "text", "json_object":
		default:
			return nil, "", fmt.Errorf("模型 %s 的 response_format 无效：%s", m.Name, m.ResponseFormat)
		}
		m.ToolChoice = strings.ToLower(strings.TrimSpace(m.ToolChoice))
		switch m.ToolChoice {
		case "", "auto", "none", "required":
		default:
			return nil, "", fmt.Errorf("模型 %s 的 tool_choice 无效：%s", m.Name, m.ToolChoice)
		}
		if m.ReasoningBudget != nil && *m.ReasoningBudget < 0 {
			return nil, "", fmt.Errorf("模型 %s 的推理预算不能为负数", m.Name)
		}
		m.Currency = strings.ToUpper(strings.TrimSpace(m.Currency))
		if m.Currency == "" {
			m.Currency = "USD"
		}
		if m.ContextWindow < 0 {
			return nil, "", fmt.Errorf("模型 %s 的上下文窗口不能为负数", m.Name)
		}
		if !finiteFloat(&m.InputPrice) || m.InputPrice < 0 {
			return nil, "", fmt.Errorf("模型 %s 的输入单价需为非负数字", m.Name)
		}
		if !finiteFloat(&m.OutputPrice) || m.OutputPrice < 0 {
			return nil, "", fmt.Errorf("模型 %s 的输出单价需为非负数字", m.Name)
		}
		if !finiteFloat(&m.CacheInputPrice) || m.CacheInputPrice < 0 {
			return nil, "", fmt.Errorf("模型 %s 的缓存输入单价需为非负数字", m.Name)
		}
		out = append(out, cloneModelConfig(m))
	}
	if len(out) == 0 {
		return nil, "", fmt.Errorf("至少保留一个模型")
	}
	if active == "" {
		active = out[0].Name
	}
	if !seen[active] {
		return nil, "", fmt.Errorf("当前模型 %q 不在列表中", active)
	}
	for _, m := range out {
		if m.Name == active && m.Disabled {
			return nil, "", fmt.Errorf("当前模型 %q 已被停用，无法设为当前模型", active)
		}
	}
	return out, active, nil
}

// HydrateModelKeys 用外部密钥存储回填运行时 API Key：
// Keychain=true 且内存中 Key 为空时调用 get("model:"+name) 取值。
// 取不到时保留空串，不阻断启动（调用时会在请求前报错）。
func (c *Config) HydrateModelKeys(get func(account string) (string, error)) {
	if get == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.models {
		m := &c.models[i]
		if !m.Keychain || m.APIKey != "" {
			continue
		}
		if key, err := get("model:" + m.Name); err == nil && key != "" {
			m.APIKey = key
		}
	}
}

// SetActiveModel 切换当前模型；name 必须在列表中。
// 只改选中项，不动列表与密钥，供输入框左下角的模型选择器即时调用。
func (c *Config) SetActiveModel(name string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !hasModel(c.models, name) {
		return fmt.Errorf("模型 %q 不在配置列表中", name)
	}
	c.active = name
	return c.save()
}

// SetModels 整体替换模型列表并指定当前模型，落盘持久化。
// 「所见即所得」语义：前端草稿带完整值提交，APIKey 必填，
// BaseURL 可选（不填默认 OpenAI 官方地址）。
func (c *Config) SetModels(models []ModelConfig, active string) error {
	clean, wantActive, err := normalizeModels(models, active)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.models = clean
	c.active = wantActive
	c.cleanupModelRoutingLocked()
	return c.save()
}
