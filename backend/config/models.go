package config

import (
	"math"
	"net/url"
	"strings"

	"desktop-agent/backend/errcode"
)

// DefaultModelTimeoutSeconds 是模型单次请求未配置超时（0）时的默认上限，避免端点挂起长期占用回合。
const DefaultModelTimeoutSeconds = 300

// ModelConfig 描述列表里的一个可切换模型。Name 既是显示名，也是发给 API 的
// model 参数。BaseURL / APIKey 必填：每个模型独占自己的连接参数，
// 同一个列表可以混用不同供应商的模型，互不共享。
// 可选生成参数为空（nil / 空串）时不发送，使用端点默认值。
type ModelConfig struct {
	Provider string `json:"provider,omitempty"` // 所属 Provider 分组标识（界面归类用）
	Name     string `json:"name"`               // 显示名与配置引用键（唯一）
	ModelID  string `json:"modelId,omitempty"`  // 发给 API 的模型 ID；留空使用 Name
	BaseURL  string `json:"baseUrl"`
	APIKey   string `json:"apiKey"`

	// 协议与连接选项。
	APIKind        string            `json:"apiKind,omitempty"`        // chat（默认）/ responses / azure / anthropic
	APIVersion     string            `json:"apiVersion,omitempty"`     // Azure OpenAI api-version
	Headers        map[string]string `json:"headers,omitempty"`        // 自定义请求头
	ExtraBody      map[string]any    `json:"extraBody,omitempty"`      // 额外 JSON 请求体字段
	TimeoutSeconds int               `json:"timeoutSeconds,omitempty"` // 单次请求超时（秒，0=默认 300 秒）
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

	// 能力声明：上下文窗口、工具调用与视觉输入。
	ContextWindow int   `json:"contextWindow,omitempty"` // 0 = 使用内置默认值
	Vision        bool  `json:"vision,omitempty"`        // 是否支持图片输入
	SupportsTools *bool `json:"supportsTools,omitempty"` // nil = 支持工具调用
	Keychain      bool  `json:"keychain,omitempty"`      // APIKey 存入系统钥匙串，config.json 不落明文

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

// ValidResponseFormat 报告响应格式取值是否合法（大小写/空白不敏感）。
func ValidResponseFormat(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "text", "json_object":
		return true
	}
	return false
}

// ValidToolChoice 报告工具选择取值是否合法（大小写/空白不敏感）。
func ValidToolChoice(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "auto", "none", "required":
		return true
	}
	return false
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

// NormalizeModelConfig 校验并规范化单条模型配置：去首尾空白、补齐默认值
// 并校验各可选参数的取值区间。前端表单与配置保存共用同一套规则。
func NormalizeModelConfig(m ModelConfig) (ModelConfig, error) {
	m.Provider = strings.TrimSpace(m.Provider)
	m.Name = strings.TrimSpace(m.Name)
	if m.Name == "" {
		return ModelConfig{}, errcode.Errorf(errcode.ErrModelNameIsRequired)
	}
	m.BaseURL = strings.TrimSpace(m.BaseURL)
	m.APIKey = strings.TrimSpace(m.APIKey)
	if m.APIKey == "" && !m.Keychain {
		return ModelConfig{}, errcode.Errorf(errcode.ErrModelIsMissingAnApiKey, m.Name)
	}
	if !finiteFloat(m.Temperature) || (m.Temperature != nil && (*m.Temperature < 0 || *m.Temperature > 2)) {
		return ModelConfig{}, errcode.Errorf(errcode.ErrModelTemperatureMustBeANumberFrom0To2, m.Name)
	}
	if !finiteFloat(m.TopP) || (m.TopP != nil && (*m.TopP < 0 || *m.TopP > 1)) {
		return ModelConfig{}, errcode.Errorf(errcode.ErrModelTopPMustBeANumberFrom0To1, m.Name)
	}
	if m.MaxTokens != nil && *m.MaxTokens <= 0 {
		return ModelConfig{}, errcode.Errorf(errcode.ErrModelMaxTokensMustBeAPositiveInteger, m.Name)
	}
	if !finiteFloat(m.FrequencyPenalty) || (m.FrequencyPenalty != nil && (*m.FrequencyPenalty < -2 || *m.FrequencyPenalty > 2)) {
		return ModelConfig{}, errcode.Errorf(errcode.ErrModelFrequencyPenaltyMustBeANumberFrom2To2, m.Name)
	}
	if !finiteFloat(m.PresencePenalty) || (m.PresencePenalty != nil && (*m.PresencePenalty < -2 || *m.PresencePenalty > 2)) {
		return ModelConfig{}, errcode.Errorf(errcode.ErrModelPresencePenaltyMustBeANumberFrom2To2, m.Name)
	}
	m.ReasoningEffort = strings.ToLower(strings.TrimSpace(m.ReasoningEffort))
	if !ValidReasoningEffort(m.ReasoningEffort) {
		return ModelConfig{}, errcode.Errorf(errcode.ErrModelHasAnInvalidReasoningEffort, m.Name, m.ReasoningEffort)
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
		return ModelConfig{}, errcode.Errorf(errcode.ErrModelHasAnInvalidApiProtocol, m.Name, m.APIKind)
	}
	m.APIVersion = strings.TrimSpace(m.APIVersion)
	m.ProxyURL = strings.TrimSpace(m.ProxyURL)
	if m.ProxyURL != "" {
		u, err := url.Parse(m.ProxyURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5") || u.Host == "" {
			return ModelConfig{}, errcode.Errorf(errcode.ErrModelHasAnInvalidProxyUrl, m.Name, m.ProxyURL)
		}
	}
	if m.TimeoutSeconds < 0 || m.TimeoutSeconds > 3600 {
		return ModelConfig{}, errcode.Errorf(errcode.ErrModelTimeoutMustBeBetween0And3600Seconds, m.Name)
	}
	if m.MaxConcurrency < 0 {
		return ModelConfig{}, errcode.Errorf(errcode.ErrModelConcurrencyLimitCannotBeNegative, m.Name)
	}
	if len(m.Headers) > 0 {
		cleanHeaders := make(map[string]string, len(m.Headers))
		for k, v := range m.Headers {
			k = strings.TrimSpace(k)
			if k == "" || strings.ContainsAny(k, "\r\n") || strings.ContainsAny(v, "\r\n") {
				return ModelConfig{}, errcode.Errorf(errcode.ErrModelHasAnInvalidHeader, m.Name, k)
			}
			cleanHeaders[k] = strings.TrimSpace(v)
		}
		m.Headers = cleanHeaders
	}
	m.ResponseFormat = strings.ToLower(strings.TrimSpace(m.ResponseFormat))
	if !ValidResponseFormat(m.ResponseFormat) {
		return ModelConfig{}, errcode.Errorf(errcode.ErrModelHasAnInvalidResponseFormat, m.Name, m.ResponseFormat)
	}
	m.ToolChoice = strings.ToLower(strings.TrimSpace(m.ToolChoice))
	if !ValidToolChoice(m.ToolChoice) {
		return ModelConfig{}, errcode.Errorf(errcode.ErrModelHasAnInvalidToolChoice, m.Name, m.ToolChoice)
	}
	if m.ReasoningBudget != nil && *m.ReasoningBudget < 0 {
		return ModelConfig{}, errcode.Errorf(errcode.ErrModelReasoningBudgetCannotBeNegative, m.Name)
	}
	if m.ContextWindow < 0 {
		return ModelConfig{}, errcode.Errorf(errcode.ErrModelContextWindowCannotBeNegative, m.Name)
	}
	return cloneModelConfig(m), nil
}

// normalizeModels 校验并规范化整份列表：禁空名、禁重名、逐条规范化；
// active 为空时取第一个，active 不在列表里直接报错（避免选中一个无法调用的模型）。
// 返回新切片，不修改入参。
func normalizeModels(models []ModelConfig, active string) ([]ModelConfig, string, error) {
	out := make([]ModelConfig, 0, len(models))
	seen := make(map[string]bool, len(models))
	for _, raw := range models {
		name := strings.TrimSpace(raw.Name)
		if name == "" {
			return nil, "", errcode.Errorf(errcode.ErrModelNameIsRequired)
		}
		if seen[name] {
			return nil, "", errcode.Errorf(errcode.ErrDuplicateModelName, name)
		}
		seen[name] = true
		m, err := NormalizeModelConfig(raw)
		if err != nil {
			return nil, "", err
		}
		out = append(out, m)
	}
	if len(out) == 0 {
		return nil, "", errcode.Errorf(errcode.ErrKeepAtLeastOneModel)
	}
	if active == "" {
		active = out[0].Name
	}
	if !seen[active] {
		return nil, "", errcode.Errorf(errcode.ErrCurrentModelIsNotInTheList, active)
	}
	for _, m := range out {
		if m.Name == active && m.Disabled {
			return nil, "", errcode.Errorf(errcode.ErrModelIsDisabledAndCannotBeSetAsTheCurrentModel, active)
		}
	}
	return out, active, nil
}

// hydrateModelKeysFrom 用外部密钥存储回填运行时 API Key：
// Keychain=true 且内存中 Key 为空时调用 get("model:"+name) 取值。
// 取不到时保留空串，不阻断启动（调用时会在请求前报错）。调用方须已持锁。
func (c *Config) hydrateModelKeysFrom(get func(account string) (string, error)) {
	if get == nil {
		return
	}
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
	snap := c.snapshotLocked()
	defer c.mu.Unlock()
	found := false
	for _, m := range c.models {
		if m.Name != name {
			continue
		}
		if m.Disabled {
			return errcode.Errorf(errcode.ErrModelIsDisabledAndCannotBeSetAsTheCurrentModel3, name)
		}
		found = true
		break
	}
	if !found {
		return errcode.Errorf(errcode.ErrModelIsNotInTheConfiguredList, name)
	}
	c.active = name
	return c.saveOrRestore(snap)
}

// ValidateModels 校验并规范化一份模型列表（不修改配置），供调用方在
// 写入钥匙串等副作用前提前发现非法配置。
func ValidateModels(models []ModelConfig, active string) error {
	_, _, err := normalizeModels(models, active)
	return err
}

// SetModels 整体替换模型列表并指定当前模型并持久化。
// 注入 SecretStore 后由领域统一保证密钥写入密钥存储、config.json 不落明文；
// 未注入密钥存储（单元测试/裸配置对象）时按 Keychain 标记原样落盘。
func (c *Config) SetModels(models []ModelConfig, active string) error {
	return c.setModels(models, active)
}
