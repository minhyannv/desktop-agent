package frontend

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"

	"github.com/oneo-me/onevra/source/components"

	"desktop-agent/backend"
)

// cfgDraft 是设置页「模型列表」的编辑草稿。
// 字段所见即所得：初始化带入当前值（含密钥，界面掩码显示），提交时空值即最终值。
type cfgDraft struct {
	models         []modelDraftRow
	utilityModel   string // 辅助/压缩模型（空=当前模型）
	subagentModel  string // 默认子代理模型（空=当前模型）
	fallbackModels string // 回退模型链（逗号/换行分隔）
}

// modelDraftRow 是一行模型编辑草稿。current 标记哪一行是当前选中模型，
// 跟着行走：即使把当前模型改名，保存时也能用新名字作为 active。
// 可选参数以字符串保存表单原值，保存时统一解析校验。
type modelDraftRow struct {
	id               uint64 // 稳定行标识：行移动/增删后异步状态仍绑定到同一行
	name             string
	modelID          string
	baseURL          string
	apiKey           string
	temperature      string
	topP             string
	maxTokens        string
	frequencyPenalty string
	presencePenalty  string
	seed             string
	reasoningEffort  string
	contextWindow    string
	vision           bool
	supportsTools    bool
	streamEnabled    bool
	disabled         bool
	apiKind          string
	apiVersion       string
	headers          string
	extraBody        string
	timeoutSeconds   string
	proxyURL         string
	maxConcurrency   string
	stop             string
	responseFormat   string
	toolChoice       string
	reasoningBudget  string
	preset           string
	keychain         bool // 该模型密钥由后端钥匙串托管
	current          bool
}

// modelPreset 是常见 OpenAI 兼容服务的模型能力模板。
type modelPreset struct {
	ID            string
	Label         string
	ModelID       string
	BaseURL       string
	ContextWindow int
	Vision        bool
	SupportsTools bool
}

var modelPresets = []modelPreset{
	{ID: "openai", Label: "OpenAI（GPT-4o / 兼容）", ModelID: "gpt-4o", BaseURL: "https://api.openai.com/v1", ContextWindow: 128000, Vision: true, SupportsTools: true},
	{ID: "openai-o", Label: "OpenAI（o3 / 推理）", ModelID: "o3", BaseURL: "https://api.openai.com/v1", ContextWindow: 200000, Vision: true, SupportsTools: true},
	{ID: "deepseek", Label: "DeepSeek", ModelID: "deepseek-chat", BaseURL: "https://api.deepseek.com/v1", ContextWindow: 64000, Vision: false, SupportsTools: true},
	{ID: "openrouter", Label: "OpenRouter", ModelID: "openai/gpt-4o", BaseURL: "https://openrouter.ai/api/v1", ContextWindow: 128000, Vision: true, SupportsTools: true},
	{ID: "gemini", Label: "Google Gemini（OpenAI 兼容）", ModelID: "gemini-2.0-flash", BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai/", ContextWindow: 1000000, Vision: true, SupportsTools: true},
	{ID: "qwen", Label: "通义千问（DashScope 兼容）", ModelID: "qwen-plus", BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1", ContextWindow: 128000, Vision: false, SupportsTools: true},
	{ID: "moonshot", Label: "Moonshot Kimi", ModelID: "moonshot-v1-8k", BaseURL: "https://api.moonshot.cn/v1", ContextWindow: 128000, Vision: false, SupportsTools: true},
	{ID: "siliconflow", Label: "SiliconFlow", ModelID: "deepseek-ai/DeepSeek-V3", BaseURL: "https://api.siliconflow.cn/v1", ContextWindow: 64000, Vision: false, SupportsTools: true},
	{ID: "groq", Label: "Groq", ModelID: "llama-3.3-70b-versatile", BaseURL: "https://api.groq.com/openai/v1", ContextWindow: 128000, Vision: false, SupportsTools: true},
	{ID: "ollama", Label: "Ollama（本地）", ModelID: "llama3.2", BaseURL: "http://localhost:11434/v1", ContextWindow: 8192, Vision: false, SupportsTools: true},
	{ID: "anthropic", Label: "Anthropic（原生 Messages API）", ModelID: "claude-sonnet-4-5", BaseURL: "https://api.anthropic.com/v1", ContextWindow: 200000, Vision: true, SupportsTools: true},
	{ID: "azure", Label: "Azure OpenAI", ModelID: "gpt-4o", BaseURL: "https://YOUR-RESOURCE.openai.azure.com", ContextWindow: 128000, Vision: true, SupportsTools: true},
}

var apiKindOptions = []components.NativeSelectOption[string]{
	{Value: "chat", Label: "OpenAI Chat Completions"},
	{Value: "responses", Label: "OpenAI Responses API"},
	{Value: "azure", Label: "Azure OpenAI"},
	{Value: "anthropic", Label: "Anthropic Messages"},
}

var responseFormatOptions = []components.NativeSelectOption[string]{
	{Value: "", Label: "默认"},
	{Value: "text", Label: "text"},
	{Value: "json_object", Label: "json_object"},
}

var toolChoiceOptions = []components.NativeSelectOption[string]{
	{Value: "", Label: "默认"},
	{Value: "auto", Label: "auto"},
	{Value: "none", Label: "none"},
	{Value: "required", Label: "required"},
}

var modelPresetOptions = func() []components.NativeSelectOption[string] {
	opts := []components.NativeSelectOption[string]{{Value: "", Label: "选择预设模板（可选）"}}
	for _, p := range modelPresets {
		opts = append(opts, components.NativeSelectOption[string]{Value: p.ID, Label: p.Label})
	}
	return opts
}()

// reasoningEffortOptions 是模型思考强度的下拉选项；值需与后端
// config.ValidReasoningEffort 保持一致，留空表示不发送思考参数。
var reasoningEffortOptions = []components.NativeSelectOption[string]{
	{Value: "", Label: "默认"},
	{Value: "none", Label: "关闭"},
	{Value: "minimal", Label: "极低"},
	{Value: "low", Label: "低"},
	{Value: "medium", Label: "中"},
	{Value: "high", Label: "高"},
	{Value: "xhigh", Label: "很高"},
	{Value: "max", Label: "最高"},
}

func formatOptionalFloat(v *float64) string {
	if v == nil {
		return ""
	}
	return strconv.FormatFloat(*v, 'f', -1, 64)
}

func formatOptionalInt(v *int) string {
	if v == nil {
		return ""
	}
	return strconv.Itoa(*v)
}

func formatOptionalSeed(v *int64) string {
	if v == nil {
		return ""
	}
	return strconv.FormatInt(*v, 10)
}

func formatOptionalPositive(v int) string {
	if v <= 0 {
		return ""
	}
	return strconv.Itoa(v)
}

func findModelPreset(id string) *modelPreset {
	for i := range modelPresets {
		if modelPresets[i].ID == id {
			return &modelPresets[i]
		}
	}
	return nil
}

// newModelDraftRow 返回带连接默认值与稳定行 ID 的新模型草稿行。
func (a *chatApp) newModelDraftRow() modelDraftRow {
	return modelDraftRow{id: a.newModelRowID(), supportsTools: true, streamEnabled: true, apiKind: "chat"}
}

// initModelDraft 从配置快照重建模型列表草稿（initCfgDraft 的 models 面板）。
func (a *chatApp) initModelDraft(cfg backend.ConfigInfo) {
	rows := make([]modelDraftRow, 0, len(cfg.Models))
	for _, m := range cfg.Models {
		streamOn := m.Stream == nil || *m.Stream
		apiKind := m.APIKind
		if apiKind == "" {
			apiKind = "chat"
		}
		rows = append(rows, modelDraftRow{
			name:             m.Name,
			modelID:          m.ModelID,
			baseURL:          m.BaseURL,
			apiKey:           m.APIKey,
			temperature:      formatOptionalFloat(m.Temperature),
			topP:             formatOptionalFloat(m.TopP),
			maxTokens:        formatOptionalInt(m.MaxTokens),
			frequencyPenalty: formatOptionalFloat(m.FrequencyPenalty),
			presencePenalty:  formatOptionalFloat(m.PresencePenalty),
			seed:             formatOptionalSeed(m.Seed),
			reasoningEffort:  m.ReasoningEffort,
			contextWindow:    formatOptionalPositive(m.ContextWindow),
			vision:           m.Vision,
			supportsTools:    m.SupportsTools == nil || *m.SupportsTools,
			streamEnabled:    streamOn,
			disabled:         m.Disabled,
			apiKind:          apiKind,
			apiVersion:       m.APIVersion,
			headers:          formatHeadersText(m.Headers),
			extraBody:        formatExtraBody(m.ExtraBody),
			timeoutSeconds:   formatOptionalPositive(m.TimeoutSeconds),
			proxyURL:         m.ProxyURL,
			maxConcurrency:   formatOptionalPositive(m.MaxConcurrency),
			stop:             strings.Join(m.Stop, ", "),
			responseFormat:   m.ResponseFormat,
			toolChoice:       m.ToolChoice,
			reasoningBudget:  formatOptionalIntPtr(m.ReasoningBudget),
			keychain:         m.Keychain,
			current:          m.Name == cfg.ActiveModel,
		})
	}
	if len(rows) == 0 { // 防御：配置被手工改坏时至少给一行可编辑
		row := a.newModelDraftRow()
		row.name = cfg.ActiveModel
		row.current = true
		rows = append(rows, row)
	}
	if !hasCurrentRow(rows) {
		rows[0].current = true
	}
	a.settings.draft = cfgDraft{
		models:         rows,
		utilityModel:   cfg.UtilityModel,
		subagentModel:  cfg.SubagentModel,
		fallbackModels: strings.Join(cfg.FallbackModels, ", "),
	}
	a.ensureModelRowIDs()
	// 重建草稿时清空按行异步状态（旧行 ID 不回收，在途回包会因找不到行被丢弃）。
	a.settings.modelTest = map[uint64]string{}
	a.settings.modelFetch = map[uint64][]string{}
	a.settings.modelAdvanced = map[uint64]bool{}
	a.settings.modelActions.reset()
}

// newModelRowID 分配进程内单调递增的行 ID，永不复用。
func (a *chatApp) newModelRowID() uint64 {
	a.settings.modelRowSeq++
	return a.settings.modelRowSeq
}

// ensureModelRowIDs 为手工构造/测试注入的零 ID 行补齐稳定 ID。
func (a *chatApp) ensureModelRowIDs() {
	for i := range a.settings.draft.models {
		if a.settings.draft.models[i].id == 0 {
			a.settings.draft.models[i].id = a.newModelRowID()
		}
	}
}

// modelRowIndex 按稳定 ID 查找当前草稿行索引，不存在返回 -1。
func (a *chatApp) modelRowIndex(id uint64) int {
	for i := range a.settings.draft.models {
		if a.settings.draft.models[i].id == id {
			return i
		}
	}
	return -1
}

// beginModelAction 为指定行开启一次异步操作并返回请求序号，旧序号回包将被丢弃。
func (a *chatApp) beginModelAction(id uint64) uint64 {
	return a.settings.modelActions.next(id)
}

// modelActionCurrent 判断异步回包是否仍属于当前草稿中同一行的最新请求。
func (a *chatApp) modelActionCurrent(id, seq uint64) bool {
	if a.modelRowIndex(id) < 0 {
		return false
	}
	return a.settings.modelActions.current(id, seq)
}

func (a *chatApp) applyModelTestResult(id, seq uint64, status string) bool {
	if !a.modelActionCurrent(id, seq) {
		return false
	}
	if a.settings.modelTest == nil {
		a.settings.modelTest = map[uint64]string{}
	}
	a.settings.modelTest[id] = status
	return true
}

func (a *chatApp) applyModelFetchResult(id, seq uint64, ids []string, status string) bool {
	if !a.modelActionCurrent(id, seq) {
		return false
	}
	if a.settings.modelFetch == nil {
		a.settings.modelFetch = map[uint64][]string{}
	}
	if a.settings.modelTest == nil {
		a.settings.modelTest = map[uint64]string{}
	}
	a.settings.modelFetch[id] = ids
	a.settings.modelTest[id] = status
	return true
}

func hasCurrentRow(rows []modelDraftRow) bool {
	for _, r := range rows {
		if r.current {
			return true
		}
	}
	return false
}

// currentDraftName 返回草稿里被标记为当前的模型名（保存时的 active）。
func (a *chatApp) currentDraftName() string {
	for _, r := range a.settings.draft.models {
		if r.current {
			return r.name
		}
	}
	if len(a.settings.draft.models) > 0 {
		return a.settings.draft.models[0].name
	}
	return ""
}

// addModelRow 追加一行空模型草稿（名称由用户填写）。
func (a *chatApp) addModelRow() {
	a.settings.draft.models = append(a.settings.draft.models, a.newModelDraftRow())
}

// copyModelRow 复制一行模型草稿（名称自动加 -copy 后缀并保证唯一）。
func (a *chatApp) copyModelRow(i int) {
	if i < 0 || i >= len(a.settings.draft.models) {
		return
	}
	src := a.settings.draft.models[i]
	used := map[string]bool{}
	for _, r := range a.settings.draft.models {
		used[strings.TrimSpace(r.name)] = true
	}
	base := strings.TrimSpace(src.name)
	if base == "" {
		base = "model"
	}
	name := base + "-copy"
	for n := 2; used[name]; n++ {
		name = fmt.Sprintf("%s-copy%d", base, n)
	}
	src.name = name
	src.current = false
	src.id = a.newModelRowID()
	// 插入到原行之后。
	next := make([]modelDraftRow, 0, len(a.settings.draft.models)+1)
	next = append(next, a.settings.draft.models[:i+1]...)
	next = append(next, src)
	next = append(next, a.settings.draft.models[i+1:]...)
	a.settings.draft.models = next
}

// moveModelRow 上移/下移一行（delta=-1/+1）；行状态按稳定 ID 绑定，无需搬移索引。
func (a *chatApp) moveModelRow(i, delta int) {
	j := i + delta
	rows := a.settings.draft.models
	if i < 0 || j < 0 || i >= len(rows) || j >= len(rows) {
		return
	}
	rows[i], rows[j] = rows[j], rows[i]
}

func formatOptionalIntPtr(v *int) string {
	if v == nil || *v <= 0 {
		return ""
	}
	return strconv.Itoa(*v)
}

func formatHeadersText(headers map[string]string) string {
	if len(headers) == 0 {
		return ""
	}
	keys := make([]string, 0, len(headers))
	for k := range headers {
		keys = append(keys, k)
	}
	sortStrings(keys)
	lines := make([]string, 0, len(keys))
	for _, k := range keys {
		lines = append(lines, k+": "+headers[k])
	}
	return strings.Join(lines, "\n")
}

func formatExtraBody(v map[string]any) string {
	if len(v) == 0 {
		return ""
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return ""
	}
	return string(data)
}

func parseHeadersText(raw string) (map[string]string, string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, ""
	}
	out := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		idx := strings.Index(line, ":")
		if idx <= 0 {
			return nil, "请求头格式应为每行一条 Key: Value"
		}
		k := strings.TrimSpace(line[:idx])
		v := strings.TrimSpace(line[idx+1:])
		if k == "" || strings.ContainsAny(k, "\r\n") || strings.ContainsAny(v, "\r\n") {
			return nil, "请求头包含非法字符"
		}
		out[k] = v
	}
	if len(out) == 0 {
		return nil, ""
	}
	return out, ""
}

func parseExtraBody(raw string) (map[string]any, string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, ""
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil, "额外请求体必须是 JSON 对象"
	}
	if len(m) == 0 {
		return nil, ""
	}
	return m, ""
}

func splitListText(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '\n' || r == '\r'
	})
	out := make([]string, 0, len(fields))
	seen := map[string]bool{}
	for _, f := range fields {
		f = strings.TrimSpace(f)
		if f == "" || seen[f] {
			continue
		}
		seen[f] = true
		out = append(out, f)
	}
	return out
}

// removeModelRow 删除一行；删掉当前行时把「当前」标记移到第一行。
// 按稳定行 ID 清理该行的异步状态，其余行状态不受索引变化影响。
func (a *chatApp) removeModelRow(i int) {
	if i < 0 || i >= len(a.settings.draft.models) {
		return
	}
	removedID := a.settings.draft.models[i].id
	wasCurrent := a.settings.draft.models[i].current
	a.settings.draft.models = append(a.settings.draft.models[:i], a.settings.draft.models[i+1:]...)
	if wasCurrent && len(a.settings.draft.models) > 0 {
		a.settings.draft.models[0].current = true
	}
	delete(a.settings.modelTest, removedID)
	delete(a.settings.modelFetch, removedID)
	delete(a.settings.modelAdvanced, removedID)
	a.settings.modelActions.forget(removedID)
}

// applyModelPreset 把预设模板能力与连接默认值写入目标模型行（选择预设时调用）。
func applyModelPreset(r *modelDraftRow) {
	if r == nil || r.preset == "" {
		return
	}
	if mp := findModelPreset(r.preset); mp != nil {
		if strings.TrimSpace(r.name) == "" {
			r.name = mp.ID
		}
		if mp.ModelID != "" {
			r.modelID = mp.ModelID
		}
		r.baseURL = mp.BaseURL
		if mp.ContextWindow > 0 {
			r.contextWindow = strconv.Itoa(mp.ContextWindow)
		}
		r.vision = mp.Vision
		r.supportsTools = mp.SupportsTools
		if mp.ID == "anthropic" {
			r.apiKind = "anthropic"
		} else if mp.ID == "azure" {
			r.apiKind = "azure"
		} else {
			r.apiKind = "chat"
		}
	}
	r.preset = ""
}

// modelAdvancedSummary 汇总折叠状态下的高级参数：只列已填写的项，
// 全部留空时显示「全部默认」。
func modelAdvancedSummary(r modelDraftRow) string {
	var parts []string
	add := func(label, raw string) {
		if s := strings.TrimSpace(raw); s != "" {
			parts = append(parts, label+" "+s)
		}
	}
	add("温度", r.temperature)
	add("Top P", r.topP)
	add("最大 tokens", r.maxTokens)
	add("种子", r.seed)
	add("频率惩罚", r.frequencyPenalty)
	add("存在惩罚", r.presencePenalty)
	add("上下文窗口", r.contextWindow)
	if r.vision {
		parts = append(parts, "视觉")
	}
	if !r.supportsTools {
		parts = append(parts, "不支持工具")
	}
	if r.apiKind != "" && r.apiKind != "chat" {
		parts = append(parts, "协议 "+r.apiKind)
	}
	if r.disabled {
		parts = append(parts, "已停用")
	}
	if strings.TrimSpace(r.proxyURL) != "" {
		parts = append(parts, "代理")
	}
	if !r.streamEnabled {
		parts = append(parts, "非流式")
	}
	if effort := strings.ToLower(strings.TrimSpace(r.reasoningEffort)); effort != "" {
		for _, o := range reasoningEffortOptions {
			if o.Value == effort {
				parts = append(parts, "思考 "+o.Label)
				break
			}
		}
	}
	if len(parts) == 0 {
		return "全部默认"
	}
	return strings.Join(parts, " · ")
}

// setCurrentRow 把「当前」标记移到指定行。
// 名称未填的行不能作为当前模型：保存校验会拦，但标记先行会让用户
// 误以为设置成功（「● 当前模型」亮了），这里提前不给点。
func (a *chatApp) setCurrentRow(i int) {
	if i < 0 || i >= len(a.settings.draft.models) {
		return
	}
	if strings.TrimSpace(a.settings.draft.models[i].name) == "" {
		return
	}
	for j := range a.settings.draft.models {
		a.settings.draft.models[j].current = j == i
	}
}

// modelsPanel 渲染模型列表面板：逐行编辑连接信息、协议、采样参数与能力，
// 支持预设、复制、停用、排序、测试连接、拉取模型列表以及路由/回退配置。

func parseOptionalFloat(raw, label string) (*float64, string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, ""
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return nil, label + " 必须是数字"
	}
	return &v, ""
}

func parseOptionalInt(raw, label string) (*int, string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, ""
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return nil, label + " 必须是整数"
	}
	return &v, ""
}

func parseOptionalSeed(raw, label string) (*int64, string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, ""
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return nil, label + " 必须是整数"
	}
	return &v, ""
}

// buildModelEntryFromRow 把单行模型草稿解析为后端条目：表单只负责数字/JSON
// 语法解析，取值区间与选项合法性统一交给 backend.NormalizeModelConfig。
func buildModelEntryFromRow(r modelDraftRow) (backend.ModelEntry, string) {
	name := strings.TrimSpace(r.name)
	prefix := "模型 " + name + "："
	fail := func(msg string) (backend.ModelEntry, string) {
		if name == "" {
			return backend.ModelEntry{}, msg
		}
		return backend.ModelEntry{}, prefix + msg
	}
	temperature, msg := parseOptionalFloat(r.temperature, "temperature")
	if msg != "" {
		return fail(msg)
	}
	topP, msg := parseOptionalFloat(r.topP, "top_p")
	if msg != "" {
		return fail(msg)
	}
	maxTokens, msg := parseOptionalInt(r.maxTokens, "max_tokens")
	if msg != "" {
		return fail(msg)
	}
	frequencyPenalty, msg := parseOptionalFloat(r.frequencyPenalty, "frequency_penalty")
	if msg != "" {
		return fail(msg)
	}
	presencePenalty, msg := parseOptionalFloat(r.presencePenalty, "presence_penalty")
	if msg != "" {
		return fail(msg)
	}
	seed, msg := parseOptionalSeed(r.seed, "seed")
	if msg != "" {
		return fail(msg)
	}
	ctxWindow, msg := parseOptionalInt(r.contextWindow, "contextWindow")
	if msg != "" {
		return fail(msg)
	}
	if ctxWindow != nil && *ctxWindow <= 0 {
		return fail("上下文窗口必须是正整数")
	}
	timeout, msg := parseOptionalInt(r.timeoutSeconds, "timeoutSeconds")
	if msg != "" {
		return fail(msg)
	}
	maxConc, msg := parseOptionalInt(r.maxConcurrency, "maxConcurrency")
	if msg != "" {
		return fail(msg)
	}
	reasoningBudget, msg := parseOptionalInt(r.reasoningBudget, "reasoningBudget")
	if msg != "" {
		return fail(msg)
	}
	var supportsTools *bool
	if !r.supportsTools {
		f := false
		supportsTools = &f
	}
	var stream *bool
	if !r.streamEnabled {
		f := false
		stream = &f
	}
	headers, msg := parseHeadersText(r.headers)
	if msg != "" {
		return fail(msg)
	}
	extraBody, msg := parseExtraBody(r.extraBody)
	if msg != "" {
		return fail(msg)
	}
	ctx := 0
	if ctxWindow != nil {
		ctx = *ctxWindow
	}
	tmo, conc := 0, 0
	if timeout != nil {
		tmo = *timeout
	}
	if maxConc != nil {
		conc = *maxConc
	}
	entry := backend.ModelEntry{
		Name:             name,
		ModelID:          r.modelID,
		BaseURL:          r.baseURL,
		APIKey:           r.apiKey,
		Temperature:      temperature,
		TopP:             topP,
		MaxTokens:        maxTokens,
		FrequencyPenalty: frequencyPenalty,
		PresencePenalty:  presencePenalty,
		Seed:             seed,
		ReasoningEffort:  r.reasoningEffort,
		ContextWindow:    ctx,
		Vision:           r.vision,
		SupportsTools:    supportsTools,
		APIKind:          r.apiKind,
		APIVersion:       r.apiVersion,
		Headers:          headers,
		ExtraBody:        extraBody,
		TimeoutSeconds:   tmo,
		ProxyURL:         r.proxyURL,
		Stream:           stream,
		MaxConcurrency:   conc,
		Disabled:         r.disabled,
		Stop:             splitListText(r.stop),
		ResponseFormat:   r.responseFormat,
		ToolChoice:       r.toolChoice,
		ReasoningBudget:  reasoningBudget,
		Keychain:         r.keychain,
	}
	normalized, err := backend.NormalizeModelConfig(entry)
	if err != nil {
		return backend.ModelEntry{}, err.Error()
	}
	return normalized, ""
}

// buildModelEntries 把编辑草稿解析校验为后端模型条目；失败返回面向用户的错误。
func (a *chatApp) buildModelEntries() ([]backend.ModelEntry, string) {
	rows := a.settings.draft.models
	if len(rows) == 0 {
		return nil, "至少保留一个模型"
	}
	seen := make(map[string]bool, len(rows))
	models := make([]backend.ModelEntry, 0, len(rows))
	for _, r := range rows {
		name := strings.TrimSpace(r.name)
		if name == "" {
			return nil, "模型名称不能为空"
		}
		if seen[name] {
			return nil, "模型名称重复：" + name
		}
		seen[name] = true
		entry, reason := buildModelEntryFromRow(r)
		if reason != "" {
			return nil, reason
		}
		models = append(models, entry)
	}
	if !hasCurrentRow(rows) {
		return nil, "请指定一个当前模型"
	}
	return models, ""
}

// sameModelEntry 比较两条模型配置是否等价：nil 与「默认开启」的流式/工具开关、空 APIKind 与 chat 视为相同。
func sameModelEntry(a, b backend.ModelEntry) bool {
	canon := func(e backend.ModelEntry) backend.ModelEntry {
		if e.Stream != nil && *e.Stream {
			e.Stream = nil
		}
		if e.SupportsTools != nil && *e.SupportsTools {
			e.SupportsTools = nil
		}
		if e.APIKind == "" {
			e.APIKind = "chat"
		}
		return e
	}
	return reflect.DeepEqual(canon(a), canon(b))
}
