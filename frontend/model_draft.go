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

// cfgDraft 是设置页「模型」的编辑草稿：模型按 Provider 归类，
// 连接参数（地址、密钥、协议等）归属 Provider，模型只管自己的名称、ID 与生成参数。
// 字段所见即所得：初始化带入当前值（含密钥，界面掩码显示），提交时空值即最终值。
type cfgDraft struct {
	providers    []providerDraft
	models       []modelDraftRow
	utilityRow   uint64   // 辅助/压缩模型行 ID（0=跟随默认模型）
	subagentRow  uint64   // 默认子代理模型行 ID（0=跟随默认模型）
	fallbackRows []uint64 // 回退模型链：模型行 ID，按尝试顺序排列
}

// providerDraft 是一组共享连接参数的 Provider 草稿。
type providerDraft struct {
	id             string // 分组标识：预设 kind（openai 等）或 custom / custom-N
	kind           string // 模板类型：与预设 ID 对应；custom 表示自定义
	label          string // 展示名
	baseURL        string
	apiKey         string
	apiKind        string
	apiVersion     string
	headers        string
	extraBody      string
	timeoutSeconds string
	proxyURL       string
}

// modelDraftRow 是一行模型编辑草稿，通过 provider 归属到某个 Provider 分组。
// current 标记哪一行是当前选中模型，跟着行走：即使把当前模型改名，保存时也能用新名字作为 active。
// 可选参数以字符串保存表单原值，保存时统一解析校验。
type modelDraftRow struct {
	id               uint64 // 稳定行标识：行移动/增删后异步状态仍绑定到同一行
	provider         string // 所属 Provider 的 id
	name             string // 显示名/配置引用键（用户填写）
	modelID          string // 发给 API 的模型 ID（用户填写）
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
	maxConcurrency   string
	stop             string
	responseFormat   string
	toolChoice       string
	reasoningBudget  string
	keychain         bool // 该模型密钥由后端钥匙串托管
	current          bool
}

// providerPreset 是 Provider 的连接模板：只预填地址与协议，不预填模型名称/ID。
type providerPreset struct {
	ID      string
	Label   string
	BaseURL string
	APIKind string
}

var providerPresets = []providerPreset{
	{ID: "openai", Label: "OpenAI", BaseURL: "https://api.openai.com/v1", APIKind: "chat"},
	{ID: "deepseek", Label: "DeepSeek", BaseURL: "https://api.deepseek.com/v1", APIKind: "chat"},
	{ID: "openrouter", Label: "OpenRouter", BaseURL: "https://openrouter.ai/api/v1", APIKind: "chat"},
	{ID: "gemini", Label: "Google Gemini", BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai/", APIKind: "chat"},
	{ID: "qwen", Label: "通义千问", BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1", APIKind: "chat"},
	{ID: "moonshot", Label: "Moonshot Kimi", BaseURL: "https://api.moonshot.cn/v1", APIKind: "chat"},
	{ID: "siliconflow", Label: "SiliconFlow", BaseURL: "https://api.siliconflow.cn/v1", APIKind: "chat"},
	{ID: "groq", Label: "Groq", BaseURL: "https://api.groq.com/openai/v1", APIKind: "chat"},
	{ID: "ollama", Label: "Ollama（本地）", BaseURL: "http://localhost:11434/v1", APIKind: "chat"},
	{ID: "anthropic", Label: "Anthropic", BaseURL: "https://api.anthropic.com/v1", APIKind: "anthropic"},
	{ID: "azure", Label: "Azure OpenAI", BaseURL: "https://YOUR-RESOURCE.openai.azure.com", APIKind: "azure"},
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

// providerAddOptionsFor 返回「添加 Provider」下拉选项：尚未添加的 Provider 模板 + 自定义。
// 已存在的预设 Provider 不再出现在列表里，添加模型走该 Provider 卡片内的「+ 添加模型」。
func providerAddOptionsFor(providers []providerDraft) []components.NativeSelectOption[string] {
	exists := map[string]bool{}
	for _, p := range providers {
		if p.kind != "custom" {
			exists[p.id] = true
		}
	}
	opts := make([]components.NativeSelectOption[string], 0, len(providerPresets)+1)
	for _, p := range providerPresets {
		if exists[p.ID] {
			continue
		}
		opts = append(opts, components.NativeSelectOption[string]{Value: p.ID, Label: p.Label})
	}
	opts = append(opts, components.NativeSelectOption[string]{Value: "custom", Label: "自定义 Provider"})
	return opts
}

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

func findProviderPreset(id string) *providerPreset {
	for i := range providerPresets {
		if providerPresets[i].ID == id {
			return &providerPresets[i]
		}
	}
	return nil
}

// providerKindAndLabel 把持久化/草稿中的 Provider 标识解析为模板类型与展示名。
func providerKindAndLabel(id string) (string, string) {
	id = strings.TrimSpace(id)
	if p := findProviderPreset(id); p != nil {
		return p.ID, p.Label
	}
	if id == "" || id == "custom" {
		return "custom", "自定义"
	}
	if strings.HasPrefix(id, "custom-") {
		if suffix := strings.TrimPrefix(id, "custom-"); suffix != "" {
			return "custom", "自定义 " + suffix
		}
	}
	return "custom", id
}

// inferProviderID 用于旧配置（未记录 provider）：按协议与 BaseURL 推断所属 Provider。
func inferProviderID(m backend.ModelEntry) string {
	switch strings.ToLower(strings.TrimSpace(m.APIKind)) {
	case "anthropic":
		return "anthropic"
	case "azure":
		return "azure"
	}
	norm := strings.TrimRight(strings.TrimSpace(m.BaseURL), "/")
	if norm != "" {
		for _, p := range providerPresets {
			if strings.TrimRight(p.BaseURL, "/") == norm {
				return p.ID
			}
		}
	}
	return "custom"
}

// newModelDraftRow 返回带默认能力与稳定行 ID 的新模型草稿行（名称与模型 ID 留给用户填写）。
func (a *chatApp) newModelDraftRow(providerID string) modelDraftRow {
	return modelDraftRow{id: a.newModelRowID(), provider: providerID, supportsTools: true, streamEnabled: true}
}

// findProvider 返回草稿中指定 id 的 Provider 指针；不存在返回 nil。
func (a *chatApp) findProvider(id string) *providerDraft {
	for i := range a.settings.draft.providers {
		if a.settings.draft.providers[i].id == id {
			return &a.settings.draft.providers[i]
		}
	}
	return nil
}

// initModelDraft 从配置快照重建 Provider 与模型列表草稿（initCfgDraft 的 models 面板）。
func (a *chatApp) initModelDraft(cfg backend.ConfigInfo) {
	providers := make([]providerDraft, 0)
	providerIdx := map[string]int{}
	rows := make([]modelDraftRow, 0, len(cfg.Models))
	// 未记录 provider 的旧配置：预设端点归到同一 Provider；自定义端点按连接参数
	// 拆成独立 Provider，避免不同地址/密钥的模型被合并而丢失配置。
	legacyCustom := map[string]string{}
	nextCustomSeq := 1
	newCustomID := func() string {
		if nextCustomSeq == 1 {
			nextCustomSeq = 2
			return "custom"
		}
		id := fmt.Sprintf("custom-%d", nextCustomSeq)
		nextCustomSeq++
		return id
	}
	for _, m := range cfg.Models {
		pid := strings.TrimSpace(m.Provider)
		if pid == "" {
			inferred := inferProviderID(m)
			if inferred != "custom" {
				pid = inferred
			} else {
				key := strings.ToLower(strings.TrimSpace(m.APIKind)) + "\x00" +
					strings.TrimRight(strings.TrimSpace(m.BaseURL), "/") + "\x00" + strings.TrimSpace(m.APIKey)
				if existing, ok := legacyCustom[key]; ok {
					pid = existing
				} else {
					pid = newCustomID()
					legacyCustom[key] = pid
				}
			}
		}
		if _, ok := providerIdx[pid]; !ok {
			kind, label := providerKindAndLabel(pid)
			apiKind := strings.ToLower(strings.TrimSpace(m.APIKind))
			if apiKind == "" {
				apiKind = "chat"
			}
			providers = append(providers, providerDraft{
				id:             pid,
				kind:           kind,
				label:          label,
				baseURL:        m.BaseURL,
				apiKey:         m.APIKey,
				apiKind:        apiKind,
				apiVersion:     m.APIVersion,
				headers:        formatHeadersText(m.Headers),
				extraBody:      formatExtraBody(m.ExtraBody),
				timeoutSeconds: formatOptionalPositive(m.TimeoutSeconds),
				proxyURL:       m.ProxyURL,
			})
			providerIdx[pid] = len(providers) - 1
		}
		streamOn := m.Stream == nil || *m.Stream
		rows = append(rows, modelDraftRow{
			provider:         pid,
			name:             m.Name,
			modelID:          m.ModelID,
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
			maxConcurrency:   formatOptionalPositive(m.MaxConcurrency),
			stop:             strings.Join(m.Stop, ", "),
			responseFormat:   m.ResponseFormat,
			toolChoice:       m.ToolChoice,
			reasoningBudget:  formatOptionalIntPtr(m.ReasoningBudget),
			keychain:         m.Keychain,
			current:          m.Name == cfg.ActiveModel,
		})
	}
	if len(rows) > 0 && !hasCurrentRow(rows) {
		rows[0].current = true
	}
	a.settings.draft = cfgDraft{
		providers: providers,
		models:    rows,
	}
	a.ensureModelRowIDs()
	// 路由引用按「模型名称」映射为行 ID（之后改名不影响引用，删行时同步清理）；
	// 配置加载时后端已清理失效引用，这里找不到的忽略。
	nameToID := make(map[string]uint64, len(rows))
	for _, r := range a.settings.draft.models {
		if name := strings.TrimSpace(r.name); name != "" {
			if _, ok := nameToID[name]; !ok {
				nameToID[name] = r.id
			}
		}
	}
	a.settings.draft.utilityRow = nameToID[strings.TrimSpace(cfg.UtilityModel)]
	a.settings.draft.subagentRow = nameToID[strings.TrimSpace(cfg.SubagentModel)]
	for _, raw := range cfg.FallbackModels {
		id := nameToID[strings.TrimSpace(raw)]
		if id == 0 {
			continue
		}
		dup := false
		for _, seen := range a.settings.draft.fallbackRows {
			if seen == id {
				dup = true
				break
			}
		}
		if !dup {
			a.settings.draft.fallbackRows = append(a.settings.draft.fallbackRows, id)
		}
	}
	// 重建草稿时清空按行异步状态（旧行 ID 不回收，在途回包会因找不到行被丢弃）。
	a.settings.modelTest = map[uint64]string{}
	a.settings.modelFetch = map[uint64][]string{}
	a.settings.modelAdvanced = map[uint64]bool{}
	a.settings.providerAdvanced = map[string]bool{}
	a.settings.routingOpen = false
	a.settings.fallbackPick = 0
	a.settings.modelActions.reset()
	if a.settings.newProviderKind == "" {
		a.settings.newProviderKind = providerPresets[0].ID
	}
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

// currentDraftName 返回草稿里被标记为当前（默认）的模型名（保存时的 active）。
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

// routingRowName 返回草稿中指定行 ID 的模型名称（已去首尾空白）；不存在返回空串。
func (a *chatApp) routingRowName(id uint64) string {
	if id == 0 {
		return ""
	}
	for _, r := range a.settings.draft.models {
		if r.id == id {
			return strings.TrimSpace(r.name)
		}
	}
	return ""
}

// fallbackRowNames 按顺序返回回退链引用的模型名称（跳过已失效或未命名的行）。
func (a *chatApp) fallbackRowNames() []string {
	out := make([]string, 0, len(a.settings.draft.fallbackRows))
	for _, id := range a.settings.draft.fallbackRows {
		if name := a.routingRowName(id); name != "" {
			out = append(out, name)
		}
	}
	return out
}

// routingModelOptions 返回辅助/子代理模型下拉选项：0 = 跟随默认模型，其后是各个模型行。
// 未填写名称的行置灰但仍显示当前选中标签，避免改名/清空后下拉显示空白。
func (a *chatApp) routingModelOptions() []components.NativeSelectOption[uint64] {
	defaultName := strings.TrimSpace(a.currentDraftName())
	followLabel := "跟随默认模型"
	if defaultName != "" {
		followLabel += "（" + defaultName + "）"
	}
	opts := make([]components.NativeSelectOption[uint64], 0, len(a.settings.draft.models)+1)
	opts = append(opts, components.NativeSelectOption[uint64]{Value: 0, Label: followLabel})
	for _, r := range a.settings.draft.models {
		name := strings.TrimSpace(r.name)
		label := name
		if label == "" {
			label = "（未填写名称）"
		}
		opts = append(opts, components.NativeSelectOption[uint64]{
			Value:    r.id,
			Label:    label,
			Disabled: name == "",
		})
	}
	return opts
}

// fallbackCandidateOptions 返回可加入回退链的模型行：已填写名称、不是默认模型、尚未在回退链中。
func (a *chatApp) fallbackCandidateOptions() []components.NativeSelectOption[uint64] {
	inFallback := make(map[uint64]bool, len(a.settings.draft.fallbackRows))
	for _, id := range a.settings.draft.fallbackRows {
		inFallback[id] = true
	}
	defaultName := strings.TrimSpace(a.currentDraftName())
	opts := make([]components.NativeSelectOption[uint64], 0, len(a.settings.draft.models))
	for _, r := range a.settings.draft.models {
		name := strings.TrimSpace(r.name)
		if name == "" || r.current || inFallback[r.id] {
			continue
		}
		if defaultName != "" && name == defaultName {
			continue
		}
		opts = append(opts, components.NativeSelectOption[uint64]{Value: r.id, Label: name})
	}
	return opts
}

// routingSummary 汇总折叠状态下的高级路由：辅助/子代理未指定时显示「跟随默认」，回退链按顺序用箭头连接。
func (a *chatApp) routingSummary() string {
	util := "跟随默认"
	if name := a.routingRowName(a.settings.draft.utilityRow); name != "" {
		util = name
	}
	sub := "跟随默认"
	if name := a.routingRowName(a.settings.draft.subagentRow); name != "" {
		sub = name
	}
	fb := "未设置"
	if names := a.fallbackRowNames(); len(names) > 0 {
		fb = strings.Join(names, " → ")
	}
	return "辅助 " + util + " · 子代理 " + sub + " · 回退 " + fb
}

// addFallbackRow 把指定模型行追加到回退链末尾（忽略默认模型、未命名、重复或无效行）。
func (a *chatApp) addFallbackRow(id uint64) {
	if id == 0 {
		return
	}
	idx := a.modelRowIndex(id)
	if idx < 0 {
		return
	}
	r := a.settings.draft.models[idx]
	name := strings.TrimSpace(r.name)
	if name == "" {
		return
	}
	if defaultName := strings.TrimSpace(a.currentDraftName()); r.current || defaultName == name {
		return
	}
	for _, fb := range a.settings.draft.fallbackRows {
		if fb == id {
			return
		}
	}
	a.settings.draft.fallbackRows = append(a.settings.draft.fallbackRows, id)
}

// removeFallbackRow 从回退链移除指定位置的一项。
func (a *chatApp) removeFallbackRow(i int) {
	rows := a.settings.draft.fallbackRows
	if i < 0 || i >= len(rows) {
		return
	}
	a.settings.draft.fallbackRows = append(rows[:i], rows[i+1:]...)
}

// moveFallbackRow 把回退链中的一项上移/下移（delta=-1/+1）。
func (a *chatApp) moveFallbackRow(i, delta int) {
	rows := a.settings.draft.fallbackRows
	j := i + delta
	if i < 0 || i >= len(rows) || j < 0 || j >= len(rows) {
		return
	}
	rows[i], rows[j] = rows[j], rows[i]
}

// addProvider 追加一个 Provider 分组并附带一行空白模型草稿；
// 预设 Provider 已存在时改为给它追加一个模型，自定义 Provider 每次生成唯一 id。
func (a *chatApp) addProvider(kind string) {
	kind = strings.TrimSpace(kind)
	if kind == "" || kind == "custom" {
		used := map[string]bool{}
		for _, p := range a.settings.draft.providers {
			used[p.id] = true
		}
		id := "custom"
		if used[id] {
			for n := 2; ; n++ {
				cand := fmt.Sprintf("custom-%d", n)
				if !used[cand] {
					id = cand
					break
				}
			}
		}
		_, label := providerKindAndLabel(id)
		a.settings.draft.providers = append(a.settings.draft.providers, providerDraft{
			id: id, kind: "custom", label: label, apiKind: "chat",
		})
		row := a.newModelDraftRow(id)
		if len(a.settings.draft.models) == 0 {
			row.current = true
		}
		a.settings.draft.models = append(a.settings.draft.models, row)
		return
	}
	if a.findProvider(kind) != nil {
		a.addModelRow(kind)
		return
	}
	if p := findProviderPreset(kind); p != nil {
		apiKind := p.APIKind
		if apiKind == "" {
			apiKind = "chat"
		}
		a.settings.draft.providers = append(a.settings.draft.providers, providerDraft{
			id: p.ID, kind: p.ID, label: p.Label, baseURL: p.BaseURL, apiKind: apiKind,
		})
		row := a.newModelDraftRow(p.ID)
		if len(a.settings.draft.models) == 0 {
			row.current = true
		}
		a.settings.draft.models = append(a.settings.draft.models, row)
		return
	}
	a.addProvider("custom")
}

// addModelRow 在指定 Provider 下追加一行空模型草稿（名称与模型 ID 由用户填写）。
// providerID 为空时落到第一个 Provider；没有任何 Provider 时自动补一个自定义 Provider。
func (a *chatApp) addModelRow(providerID string) {
	if providerID == "" {
		if len(a.settings.draft.providers) == 0 {
			a.addProvider("custom")
			return
		}
		providerID = a.settings.draft.providers[0].id
	}
	if a.findProvider(providerID) == nil {
		return
	}
	row := a.newModelDraftRow(providerID)
	if len(a.settings.draft.models) == 0 {
		row.current = true
	}
	a.settings.draft.models = append(a.settings.draft.models, row)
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

// removeModelRow 删除一行；删掉默认模型行时把「默认」标记移到第一行。
// 其他模型对它的路由引用同步清理（辅助/子代理回到跟随默认，回退链移出该项）。
// 某 Provider 的最后一行被删掉时同时移除该 Provider 分组及其折叠状态。
func (a *chatApp) removeModelRow(i int) {
	if i < 0 || i >= len(a.settings.draft.models) {
		return
	}
	removed := a.settings.draft.models[i]
	removedID, pid := removed.id, removed.provider
	a.settings.draft.models = append(a.settings.draft.models[:i], a.settings.draft.models[i+1:]...)
	if removed.current && len(a.settings.draft.models) > 0 {
		a.settings.draft.models[0].current = true
	}
	if a.settings.draft.utilityRow == removedID {
		a.settings.draft.utilityRow = 0
	}
	if a.settings.draft.subagentRow == removedID {
		a.settings.draft.subagentRow = 0
	}
	kept := a.settings.draft.fallbackRows[:0]
	for _, fb := range a.settings.draft.fallbackRows {
		if fb != removedID {
			kept = append(kept, fb)
		}
	}
	a.settings.draft.fallbackRows = kept
	delete(a.settings.modelTest, removedID)
	delete(a.settings.modelFetch, removedID)
	delete(a.settings.modelAdvanced, removedID)
	a.settings.modelActions.forget(removedID)

	stillUsed := false
	for _, r := range a.settings.draft.models {
		if r.provider == pid {
			stillUsed = true
			break
		}
	}
	if !stillUsed {
		for j := 0; j < len(a.settings.draft.providers); j++ {
			if a.settings.draft.providers[j].id == pid {
				a.settings.draft.providers = append(a.settings.draft.providers[:j], a.settings.draft.providers[j+1:]...)
				break
			}
		}
		delete(a.settings.providerAdvanced, pid)
	}
}

// providerAdvancedSummary 汇总折叠状态下的 Provider 连接参数：只列已填写的项，
// 全部留空时显示「全部默认」。
func providerAdvancedSummary(p providerDraft) string {
	var parts []string
	if k := strings.ToLower(strings.TrimSpace(p.apiKind)); k != "" && k != "chat" {
		parts = append(parts, "协议 "+k)
	}
	if s := strings.TrimSpace(p.apiVersion); s != "" {
		parts = append(parts, "版本 "+s)
	}
	if s := strings.TrimSpace(p.timeoutSeconds); s != "" {
		parts = append(parts, "超时 "+s+"s")
	}
	if strings.TrimSpace(p.proxyURL) != "" {
		parts = append(parts, "代理")
	}
	if strings.TrimSpace(p.headers) != "" {
		parts = append(parts, "请求头")
	}
	if strings.TrimSpace(p.extraBody) != "" {
		parts = append(parts, "额外参数")
	}
	if len(parts) == 0 {
		return "全部默认"
	}
	return strings.Join(parts, " · ")
}

// modelAdvancedSummary 汇总折叠状态下的模型参数：只列已填写的项，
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

// setCurrentRow 把「默认模型」标记移到指定行；该行若在回退链中则同步移出
// （默认模型不能是自己的回退项，后端校验也会跳过）。
// 名称未填的行不能作为默认模型：保存校验会拦，但标记先行会让用户
// 误以为设置成功（「● 默认模型」亮了），这里提前不给点。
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
	id := a.settings.draft.models[i].id
	kept := a.settings.draft.fallbackRows[:0]
	for _, fb := range a.settings.draft.fallbackRows {
		if fb != id {
			kept = append(kept, fb)
		}
	}
	a.settings.draft.fallbackRows = kept
}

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

// buildModelEntryFromRow 把单行模型草稿及其 Provider 解析为后端条目：
// 表单只负责数字/JSON 语法解析，取值区间与选项合法性统一交给 backend.NormalizeModelConfig。
func buildModelEntryFromRow(r modelDraftRow, p providerDraft) (backend.ModelEntry, string) {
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
	timeout, msg := parseOptionalInt(p.timeoutSeconds, "timeoutSeconds")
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
	headers, msg := parseHeadersText(p.headers)
	if msg != "" {
		return fail(msg)
	}
	extraBody, msg := parseExtraBody(p.extraBody)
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
		Provider:         p.id,
		Name:             name,
		ModelID:          r.modelID,
		BaseURL:          p.baseURL,
		APIKey:           p.apiKey,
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
		APIKind:          p.apiKind,
		APIVersion:       p.apiVersion,
		Headers:          headers,
		ExtraBody:        extraBody,
		TimeoutSeconds:   tmo,
		ProxyURL:         p.proxyURL,
		Stream:           stream,
		MaxConcurrency:   conc,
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
		p := a.findProvider(r.provider)
		if p == nil {
			return nil, "模型 " + name + " 未归属有效的 Provider"
		}
		entry, reason := buildModelEntryFromRow(r, *p)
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
