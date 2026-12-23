package frontend

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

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
	inputPrice       string
	outputPrice      string
	cacheInputPrice  string
	currency         string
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
	InputPrice    float64
	OutputPrice   float64
}

var modelPresets = []modelPreset{
	{ID: "openai", Label: "OpenAI（GPT-4o / 兼容）", ModelID: "gpt-4o", BaseURL: "https://api.openai.com/v1", ContextWindow: 128000, Vision: true, SupportsTools: true, InputPrice: 2.5, OutputPrice: 10},
	{ID: "openai-o", Label: "OpenAI（o3 / 推理）", ModelID: "o3", BaseURL: "https://api.openai.com/v1", ContextWindow: 200000, Vision: true, SupportsTools: true, InputPrice: 2, OutputPrice: 8},
	{ID: "deepseek", Label: "DeepSeek", ModelID: "deepseek-chat", BaseURL: "https://api.deepseek.com/v1", ContextWindow: 64000, Vision: false, SupportsTools: true, InputPrice: 0.27, OutputPrice: 1.1},
	{ID: "openrouter", Label: "OpenRouter", ModelID: "openai/gpt-4o", BaseURL: "https://openrouter.ai/api/v1", ContextWindow: 128000, Vision: true, SupportsTools: true},
	{ID: "gemini", Label: "Google Gemini（OpenAI 兼容）", ModelID: "gemini-2.0-flash", BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai/", ContextWindow: 1000000, Vision: true, SupportsTools: true, InputPrice: 0.15, OutputPrice: 0.6},
	{ID: "qwen", Label: "通义千问（DashScope 兼容）", ModelID: "qwen-plus", BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1", ContextWindow: 128000, Vision: false, SupportsTools: true},
	{ID: "moonshot", Label: "Moonshot Kimi", ModelID: "moonshot-v1-8k", BaseURL: "https://api.moonshot.cn/v1", ContextWindow: 128000, Vision: false, SupportsTools: true},
	{ID: "siliconflow", Label: "SiliconFlow", ModelID: "deepseek-ai/DeepSeek-V3", BaseURL: "https://api.siliconflow.cn/v1", ContextWindow: 64000, Vision: false, SupportsTools: true},
	{ID: "groq", Label: "Groq", ModelID: "llama-3.3-70b-versatile", BaseURL: "https://api.groq.com/openai/v1", ContextWindow: 128000, Vision: false, SupportsTools: true},
	{ID: "ollama", Label: "Ollama（本地）", ModelID: "llama3.2", BaseURL: "http://localhost:11434/v1", ContextWindow: 8192, Vision: false, SupportsTools: true},
	{ID: "anthropic", Label: "Anthropic（原生 Messages API）", ModelID: "claude-sonnet-4-5", BaseURL: "https://api.anthropic.com/v1", ContextWindow: 200000, Vision: true, SupportsTools: true, InputPrice: 3, OutputPrice: 15},
	{ID: "azure", Label: "Azure OpenAI", ModelID: "gpt-4o", BaseURL: "https://YOUR-RESOURCE.openai.azure.com", ContextWindow: 128000, Vision: true, SupportsTools: true, InputPrice: 2.5, OutputPrice: 10},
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

func formatOptionalPrice(v float64) string {
	if v <= 0 {
		return ""
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func formatPriceValue(v float64) string {
	if v <= 0 {
		return ""
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func findModelPreset(id string) *modelPreset {
	for i := range modelPresets {
		if modelPresets[i].ID == id {
			return &modelPresets[i]
		}
	}
	return nil
}

func validReasoningEffortOption(v string) bool {
	for _, o := range reasoningEffortOptions {
		if o.Value == v {
			return true
		}
	}
	return false
}

// initModelDraft 从配置快照重建模型列表草稿（initCfgDraft 的 models 面板）。
func (a *chatApp) initModelDraft(cfg backend.ConfigInfo) {
	rows := make([]modelDraftRow, 0, len(cfg.Models))
	for _, m := range cfg.Models {
		streamOn := m.Stream == nil || *m.Stream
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
			inputPrice:       formatOptionalPrice(m.InputPrice),
			outputPrice:      formatOptionalPrice(m.OutputPrice),
			cacheInputPrice:  formatOptionalPrice(m.CacheInputPrice),
			currency:         m.Currency,
			vision:           m.Vision,
			supportsTools:    m.SupportsTools == nil || *m.SupportsTools,
			streamEnabled:    streamOn,
			disabled:         m.Disabled,
			apiKind:          m.APIKind,
			apiVersion:       m.APIVersion,
			headers:          formatHeadersText(m.Headers),
			extraBody:        formatExtraBody(m.ExtraBody),
			timeoutSeconds:   formatOptionalIntValue(m.TimeoutSeconds),
			proxyURL:         m.ProxyURL,
			maxConcurrency:   formatOptionalIntValue(m.MaxConcurrency),
			stop:             strings.Join(m.Stop, ", "),
			responseFormat:   m.ResponseFormat,
			toolChoice:       m.ToolChoice,
			reasoningBudget:  formatOptionalIntPtr(m.ReasoningBudget),
			current:          m.Name == cfg.ActiveModel,
		})
	}
	if len(rows) == 0 { // 防御：配置被手工改坏时至少给一行可编辑
		rows = append(rows, modelDraftRow{name: cfg.ActiveModel, supportsTools: true, streamEnabled: true, apiKind: "chat", currency: "USD", current: true})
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
	a.settings.modelAdvanced = nil // 重建草稿时高级参数默认折叠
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
	a.settings.draft.models = append(a.settings.draft.models, modelDraftRow{
		supportsTools: true, streamEnabled: true, apiKind: "chat", currency: "USD",
	})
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
	// 插入到原行之后。
	next := make([]modelDraftRow, 0, len(a.settings.draft.models)+1)
	next = append(next, a.settings.draft.models[:i+1]...)
	next = append(next, src)
	next = append(next, a.settings.draft.models[i+1:]...)
	a.settings.draft.models = next
}

// moveModelRow 上移/下移一行（delta=-1/+1），同时调整高级参数展开态索引。
func (a *chatApp) moveModelRow(i, delta int) {
	j := i + delta
	rows := a.settings.draft.models
	if i < 0 || j < 0 || i >= len(rows) || j >= len(rows) {
		return
	}
	rows[i], rows[j] = rows[j], rows[i]
	if len(a.settings.modelAdvanced) > 0 {
		oi, oj := a.settings.modelAdvanced[i], a.settings.modelAdvanced[j]
		if oj {
			a.settings.modelAdvanced[i] = true
		} else {
			delete(a.settings.modelAdvanced, i)
		}
		if oi {
			a.settings.modelAdvanced[j] = true
		} else {
			delete(a.settings.modelAdvanced, j)
		}
	}
}

func formatOptionalIntValue(v int) string {
	if v <= 0 {
		return ""
	}
	return strconv.Itoa(v)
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
func (a *chatApp) removeModelRow(i int) {
	if i < 0 || i >= len(a.settings.draft.models) {
		return
	}
	wasCurrent := a.settings.draft.models[i].current
	a.settings.draft.models = append(a.settings.draft.models[:i], a.settings.draft.models[i+1:]...)
	if wasCurrent && len(a.settings.draft.models) > 0 {
		a.settings.draft.models[0].current = true
	}
	// 高级参数折叠状态按行索引记录：删除后把后续行的展开态前移。
	if len(a.settings.modelAdvanced) > 0 {
		next := make(map[int]bool, len(a.settings.modelAdvanced))
		for idx, open := range a.settings.modelAdvanced {
			if !open || idx == i {
				continue
			}
			if idx > i {
				idx--
			}
			next[idx] = true
		}
		a.settings.modelAdvanced = next
	}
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
	if strings.TrimSpace(r.inputPrice) != "" || strings.TrimSpace(r.outputPrice) != "" {
		parts = append(parts, "单价 "+strings.TrimSpace(r.inputPrice)+"/"+strings.TrimSpace(r.outputPrice))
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

// modelsPanel 渲染模型列表面板：逐行编辑连接信息、协议、采样参数、能力与计价，
// 支持预设、复制、停用、排序、测试连接、拉取模型列表以及路由/回退配置。
func (a *chatApp) modelsPanel(c *ui.Context) {
	t := c.Theme()
	pendingAdd, pendingRemove, pendingCurrent := false, -1, -1
	pendingCopy, pendingUp, pendingDown := -1, -1, -1
	health := make(map[string]backend.ModelHealthInfo, len(a.snapshots.modelHealth))
	for _, h := range a.snapshots.modelHealth {
		health[h.Name] = h
	}

	settingsCard(c, func() {
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, fmt.Sprintf("模型（%d）", len(a.settings.draft.models))).FontSize(fontBody).Bold().Grow(1)
			if btn := components.Button(c, "+ 添加模型", components.ButtonOutline); btn.Clicked() {
				pendingAdd = true
			}
		})
		components.Text(c, "支持 OpenAI Chat Completions / Responses API、Azure OpenAI 与 Anthropic 原生协议；留空项使用默认值。").
			FontSize(fontCaption).TextColor(t.TextMuted)

		for i := range a.settings.draft.models {
			i := i
			r := &a.settings.draft.models[i]
			advancedOpen := a.settings.modelAdvanced[i]
			h, hasHealth := health[r.name]
			ui.Box(c).FillWidth().Padding(space12, space14).Radius(radiusMD).Border(1, t.Border).Gap(space6).Children(func() {
				// 预设与行操作。
				ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
					components.Text(c, "预设").FontSize(fontCaption).TextColor(t.TextMuted).Width(40)
					sel := components.NativeSelect(c, &r.preset, modelPresetOptions)
					sel.Trigger.Label("模型预设 " + r.name).Width(230)
					if r.preset != "" {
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
							r.inputPrice = formatPriceValue(mp.InputPrice)
							r.outputPrice = formatPriceValue(mp.OutputPrice)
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
					if r.current {
						components.Text(c, "● 当前模型").FontSize(fontCaption).TextColor(t.Accent)
					} else if btn := components.Button(c, "设为当前", components.ButtonGhost).
						Disabled(strings.TrimSpace(r.name) == "" || r.disabled); btn.Clicked() {
						pendingCurrent = i
					}
					components.Text(c, "停用").FontSize(fontCaption).TextColor(t.TextMuted)
					components.Switch(c, &r.disabled, "停用模型 "+r.name, components.SwitchOptions{HideLabel: true, Compact: true})
					if btn := components.Button(c, "复制", components.ButtonGhost); btn.Clicked() {
						pendingCopy = i
					}
					if btn := components.Button(c, "上移", components.ButtonGhost).Disabled(i == 0); btn.Clicked() {
						pendingUp = i
					}
					if btn := components.Button(c, "下移", components.ButtonGhost).Disabled(i == len(a.settings.draft.models)-1); btn.Clicked() {
						pendingDown = i
					}
					if btn := components.Button(c, "删除", components.ButtonGhost); btn.Clicked() {
						pendingRemove = i
					}
				})
				// 连接信息：显示名 / API 模型 ID / 地址 / 密钥。
				ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
					components.Text(c, "名称").FontSize(fontCaption).TextColor(t.TextMuted).Width(40)
					components.TextBox(c, &r.name, components.TextBoxOptions{}).
						Placeholder("显示名/引用键").Width(150)
					components.Text(c, "模型 ID").FontSize(fontCaption).TextColor(t.TextMuted).Width(50)
					components.TextBox(c, &r.modelID, components.TextBoxOptions{}).
						Placeholder("发给 API 的 model").Width(170)
					components.Text(c, "地址").FontSize(fontCaption).TextColor(t.TextMuted).Width(40)
					components.TextBox(c, &r.baseURL, components.TextBoxOptions{}).
						Placeholder("留空默认 OpenAI 官方地址").Grow(1).MinWidth(180)
					components.Text(c, "密钥").FontSize(fontCaption).TextColor(t.TextMuted).Width(40)
					components.TextBox(c, &r.apiKey, components.TextBoxOptions{}).
						Placeholder("该模型的 API Key").Password().Grow(1).MinWidth(160)
				})
				// 测试连接与拉取模型列表。
				ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
					if btn := components.Button(c, "测试连接", components.ButtonOutline); btn.Clicked() {
						a.testModelRow(i)
					}
					if btn := components.Button(c, "拉取模型", components.ButtonOutline); btn.Clicked() {
						a.fetchModelsRow(i)
					}
					if status := a.settings.modelTest[i]; status != "" {
						components.Text(c, status).FontSize(fontCaption).TextColor(t.TextMuted).Selectable()
					}
					if hasHealth && h.Unavailable {
						components.Badge(c, fmt.Sprintf("暂不可用（%d 次失败）", h.Failures), components.BadgeOptions{Tone: components.BadgeDanger})
						if h.LastError != "" {
							components.Text(c, h.LastError).FontSize(fontCaption).TextColor(t.Danger).SingleLine().Ellipsis("…")
						}
					}
				})
				if fetched := a.settings.modelFetch[i]; len(fetched) > 0 {
					ui.Row(c).FillWidth().Wrap().Gap(space4).AlignItems(ui.Center).Children(func() {
						components.Text(c, "拉取结果：").FontSize(fontCaption).TextColor(t.TextMuted)
						limit := len(fetched)
						if limit > 16 {
							limit = 16
						}
						for _, id := range fetched[:limit] {
							id := id
							if btn := components.Button(c, id, components.ButtonGhost); btn.Clicked() {
								r.modelID = id
								delete(a.settings.modelFetch, i)
							}
						}
						if len(fetched) > limit {
							components.Text(c, fmt.Sprintf("…共 %d 个", len(fetched))).FontSize(fontCaption).TextColor(t.TextMuted)
						}
					})
				}
				// 高级参数摘要与折叠开关。
				ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
					components.Text(c, "高级参数："+modelAdvancedSummary(*r)).
						FontSize(fontCaption).TextColor(t.TextMuted).Grow(1).MinWidth(0)
					toggleLabel := "高级参数"
					if advancedOpen {
						toggleLabel = "收起高级参数"
					}
					if btn := components.Button(c, toggleLabel, components.ButtonGhost); btn.Clicked() {
						if a.settings.modelAdvanced == nil {
							a.settings.modelAdvanced = make(map[int]bool)
						}
						a.settings.modelAdvanced[i] = !advancedOpen
					}
				})
				if advancedOpen {
					ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
						components.Text(c, "温度").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.temperature, components.TextBoxOptions{}).Placeholder("默认").Width(72)
						components.Text(c, "Top P").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.topP, components.TextBoxOptions{}).Placeholder("默认").Width(72)
						components.Text(c, "最大 tokens").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.maxTokens, components.TextBoxOptions{}).Placeholder("默认 8192").Width(96)
						components.Text(c, "种子").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.seed, components.TextBoxOptions{}).Placeholder("默认").Width(76)
					})
					ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
						components.Text(c, "频率惩罚").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.frequencyPenalty, components.TextBoxOptions{}).Placeholder("默认").Width(72)
						components.Text(c, "存在惩罚").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.presencePenalty, components.TextBoxOptions{}).Placeholder("默认").Width(72)
						components.Text(c, "思考").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						sel := components.NativeSelect(c, &r.reasoningEffort, reasoningEffortOptions)
						sel.Trigger.Label("思考强度 " + r.name).Width(156)
					})
					ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
						components.Text(c, "上下文窗口").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.contextWindow, components.TextBoxOptions{}).Placeholder("默认").Width(96)
						components.Text(c, "输入单价").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.inputPrice, components.TextBoxOptions{}).Placeholder("每 1M").Width(72)
						components.Text(c, "输出单价").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.outputPrice, components.TextBoxOptions{}).Placeholder("每 1M").Width(72)
						components.Text(c, "缓存单价").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.cacheInputPrice, components.TextBoxOptions{}).Placeholder("同输入").Width(72)
						components.Text(c, "货币").FontSize(fontCaption).TextColor(t.TextMuted).Width(40)
						components.TextBox(c, &r.currency, components.TextBoxOptions{}).Placeholder("USD").Width(64)
					})
					ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
						components.Text(c, "能力").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.Switch(c, &r.vision, "支持图片输入", components.SwitchOptions{HideLabel: true, Compact: true})
						components.Text(c, "视觉输入").FontSize(fontCaption).TextColor(t.TextMuted)
						components.Switch(c, &r.supportsTools, "支持工具调用", components.SwitchOptions{HideLabel: true, Compact: true})
						components.Text(c, "工具调用").FontSize(fontCaption).TextColor(t.TextMuted)
						components.Switch(c, &r.streamEnabled, "启用流式输出", components.SwitchOptions{HideLabel: true, Compact: true})
						components.Text(c, "流式输出").FontSize(fontCaption).TextColor(t.TextMuted)
					})
					ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
						components.Text(c, "协议").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						sel := components.NativeSelect(c, &r.apiKind, apiKindOptions)
						sel.Trigger.Label("API 协议 " + r.name).Width(200)
						components.Text(c, "Azure 版本").FontSize(fontCaption).TextColor(t.TextMuted).Width(72)
						components.TextBox(c, &r.apiVersion, components.TextBoxOptions{}).Placeholder("2024-06-01").Width(110)
						components.Text(c, "超时(秒)").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.timeoutSeconds, components.TextBoxOptions{}).Placeholder("默认").Width(72)
						components.Text(c, "并发上限").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.maxConcurrency, components.TextBoxOptions{}).Placeholder("不限").Width(72)
					})
					ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
						components.Text(c, "代理").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.proxyURL, components.TextBoxOptions{}).Placeholder("http://127.0.0.1:7890").Grow(1).MinWidth(180)
						components.Text(c, "停止词").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.stop, components.TextBoxOptions{}).Placeholder("逗号分隔").Width(160)
					})
					ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
						components.Text(c, "响应格式").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						sel := components.NativeSelect(c, &r.responseFormat, responseFormatOptions)
						sel.Trigger.Label("响应格式 " + r.name).Width(130)
						components.Text(c, "工具选择").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						sel2 := components.NativeSelect(c, &r.toolChoice, toolChoiceOptions)
						sel2.Trigger.Label("工具选择 " + r.name).Width(120)
						components.Text(c, "推理预算").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.reasoningBudget, components.TextBoxOptions{}).Placeholder("tokens").Width(90)
					})
					components.Text(c, "自定义请求头（每行 Key: Value）").FontSize(fontCaption).TextColor(t.TextMuted)
					components.TextBox(c, &r.headers, components.TextBoxOptions{Multiline: true}).
						Placeholder("Authorization: Bearer ...").FillWidth().Height(48)
					components.Text(c, "额外请求体（JSON 对象）").FontSize(fontCaption).TextColor(t.TextMuted)
					components.TextBox(c, &r.extraBody, components.TextBoxOptions{Multiline: true}).
						Placeholder(`{"chat_template_kwargs": {"enable_thinking": false}}`).FillWidth().Height(48)
				}
			})
		}

		// 模型路由与回退链。
		components.Text(c, "路由与回退").FontSize(fontSmall).Bold().Margin(space8, 0, 0, 0)
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, "辅助模型").FontSize(fontCaption).TextColor(t.TextMuted).Width(80)
			components.TextBox(c, &a.settings.draft.utilityModel, components.TextBoxOptions{}).
				Placeholder("留空跟随当前模型（用于压缩/摘要）").Width(200)
			components.Text(c, "子代理模型").FontSize(fontCaption).TextColor(t.TextMuted).Width(80)
			components.TextBox(c, &a.settings.draft.subagentModel, components.TextBoxOptions{}).
				Placeholder("留空跟随当前模型").Width(200)
		})
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, "回退链").FontSize(fontCaption).TextColor(t.TextMuted).Width(80)
			components.TextBox(c, &a.settings.draft.fallbackModels, components.TextBoxOptions{}).
				Placeholder("失败时依次尝试的模型名（逗号分隔）").Grow(1).MinWidth(260)
		})

		settingsActionRow(c, a.settings.status, a.settings.statusOK, func() {
			if btn := components.Button(c, "重置", components.ButtonOutline); btn.Clicked() {
				a.settings.loaded = false
				setStatus(&a.settings.status, &a.settings.statusOK, "已恢复为当前生效配置", true)
			}
			if btn := components.Button(c, "保存", components.ButtonPrimary); btn.Clicked() {
				a.saveConfig()
			}
		})
	})

	if pendingRemove >= 0 {
		a.removeModelRow(pendingRemove)
	} else if pendingCopy >= 0 {
		a.copyModelRow(pendingCopy)
	} else if pendingUp >= 0 {
		a.moveModelRow(pendingUp, -1)
	} else if pendingDown >= 0 {
		a.moveModelRow(pendingDown, 1)
	} else if pendingCurrent >= 0 {
		a.setCurrentRow(pendingCurrent)
	}
	if pendingAdd {
		a.addModelRow()
	}
}

// testModelRow 异步测试某行模型配置（使用当前未保存草稿）。
func (a *chatApp) testModelRow(i int) {
	rows := a.settings.draft.models
	if i < 0 || i >= len(rows) {
		return
	}
	entry, reason := buildModelEntryFromRow(rows[i])
	if reason != "" {
		a.settings.modelTest[i] = "配置无效：" + reason
		return
	}
	a.settings.modelTest[i] = "测试中…"
	var err error
	runAsync(a, "ui.testModel", func() {
		err = a.backend.TestModel(entry)
	}, func() {
		if i >= len(a.settings.draft.models) {
			return
		}
		if err != nil {
			a.settings.modelTest[i] = "连接失败：" + err.Error()
		} else {
			a.settings.modelTest[i] = "连接正常"
		}
	})
}

// fetchModelsRow 异步拉取某行端点的模型列表，供点击选择模型 ID。
func (a *chatApp) fetchModelsRow(i int) {
	rows := a.settings.draft.models
	if i < 0 || i >= len(rows) {
		return
	}
	entry, reason := buildModelEntryFromRow(rows[i])
	if reason != "" {
		a.settings.modelTest[i] = "配置无效：" + reason
		return
	}
	a.settings.modelTest[i] = "拉取中…"
	var ids []string
	var err error
	runAsync(a, "ui.fetchModels", func() {
		ids, err = a.backend.FetchModelList(entry)
	}, func() {
		if i >= len(a.settings.draft.models) {
			return
		}
		if err != nil {
			a.settings.modelTest[i] = "拉取失败：" + err.Error()
			return
		}
		if len(ids) == 0 {
			a.settings.modelTest[i] = "端点返回空模型列表"
			return
		}
		a.settings.modelFetch[i] = ids
		a.settings.modelTest[i] = fmt.Sprintf("已拉取 %d 个模型", len(ids))
	})
}

// parseOptionalFloat 等参数校验的区间与后端 backend/config/models.go
// normalizeModels 保持一致：前端即时给出行内错误，后端保存时再次兜底。
func parseOptionalFloat(raw, label string, minV, maxV float64) (*float64, string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, ""
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return nil, label + " 必须是数字"
	}
	if v < minV || v > maxV {
		return nil, fmt.Sprintf("%s 需在 %g-%g 之间", label, minV, maxV)
	}
	return &v, ""
}

func parseOptionalPositiveInt(raw, label string) (*int, string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, ""
	}
	v, err := strconv.Atoi(s)
	if err != nil || v <= 0 {
		return nil, label + " 必须是正整数"
	}
	return &v, ""
}

func parseOptionalNonNegative(raw, label string) (float64, string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, ""
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0, label + " 必须是非负数字"
	}
	return v, ""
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

// buildModelEntryFromRow 把单行模型草稿解析校验为后端条目（测试/拉取与保存共用）。
func buildModelEntryFromRow(r modelDraftRow) (backend.ModelEntry, string) {
	name := strings.TrimSpace(r.name)
	if name == "" {
		return backend.ModelEntry{}, "模型名称不能为空"
	}
	if strings.TrimSpace(r.apiKey) == "" {
		return backend.ModelEntry{}, "模型 " + name + " 缺少 API Key"
	}
	modelID := strings.TrimSpace(r.modelID)
	if modelID == "" {
		modelID = name
	}
	temperature, msg := parseOptionalFloat(r.temperature, "temperature", 0, 2)
	if msg != "" {
		return backend.ModelEntry{}, "模型 " + name + "：" + msg
	}
	topP, msg := parseOptionalFloat(r.topP, "top_p", 0, 1)
	if msg != "" {
		return backend.ModelEntry{}, "模型 " + name + "：" + msg
	}
	maxTokens, msg := parseOptionalPositiveInt(r.maxTokens, "max_tokens")
	if msg != "" {
		return backend.ModelEntry{}, "模型 " + name + "：" + msg
	}
	frequencyPenalty, msg := parseOptionalFloat(r.frequencyPenalty, "frequency_penalty", -2, 2)
	if msg != "" {
		return backend.ModelEntry{}, "模型 " + name + "：" + msg
	}
	presencePenalty, msg := parseOptionalFloat(r.presencePenalty, "presence_penalty", -2, 2)
	if msg != "" {
		return backend.ModelEntry{}, "模型 " + name + "：" + msg
	}
	seed, msg := parseOptionalSeed(r.seed, "seed")
	if msg != "" {
		return backend.ModelEntry{}, "模型 " + name + "：" + msg
	}
	effort := strings.ToLower(strings.TrimSpace(r.reasoningEffort))
	if !validReasoningEffortOption(effort) {
		return backend.ModelEntry{}, "模型 " + name + "：思考强度取值无效"
	}
	ctxWindow := 0
	if raw := strings.TrimSpace(r.contextWindow); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 {
			return backend.ModelEntry{}, "模型 " + name + "：上下文窗口必须是正整数"
		}
		ctxWindow = v
	}
	inPrice, msg := parseOptionalNonNegative(r.inputPrice, "输入单价")
	if msg != "" {
		return backend.ModelEntry{}, "模型 " + name + "：" + msg
	}
	outPrice, msg := parseOptionalNonNegative(r.outputPrice, "输出单价")
	if msg != "" {
		return backend.ModelEntry{}, "模型 " + name + "：" + msg
	}
	cachePrice, msg := parseOptionalNonNegative(r.cacheInputPrice, "缓存输入单价")
	if msg != "" {
		return backend.ModelEntry{}, "模型 " + name + "：" + msg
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
	apiKind := strings.ToLower(strings.TrimSpace(r.apiKind))
	if apiKind == "" {
		apiKind = "chat"
	}
	switch apiKind {
	case "chat", "responses", "azure", "anthropic":
	default:
		return backend.ModelEntry{}, "模型 " + name + "：API 协议类型无效"
	}
	timeout := 0
	if raw := strings.TrimSpace(r.timeoutSeconds); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 || v > 3600 {
			return backend.ModelEntry{}, "模型 " + name + "：超时秒数需在 0-3600 之间"
		}
		timeout = v
	}
	maxConc := 0
	if raw := strings.TrimSpace(r.maxConcurrency); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 {
			return backend.ModelEntry{}, "模型 " + name + "：并发上限不能为负数"
		}
		maxConc = v
	}
	var reasoningBudget *int
	if raw := strings.TrimSpace(r.reasoningBudget); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 {
			return backend.ModelEntry{}, "模型 " + name + "：推理预算不能为负数"
		}
		reasoningBudget = &v
	}
	headers, msg := parseHeadersText(r.headers)
	if msg != "" {
		return backend.ModelEntry{}, "模型 " + name + "：" + msg
	}
	extraBody, msg := parseExtraBody(r.extraBody)
	if msg != "" {
		return backend.ModelEntry{}, "模型 " + name + "：" + msg
	}
	responseFormat := strings.ToLower(strings.TrimSpace(r.responseFormat))
	switch responseFormat {
	case "", "text", "json_object":
	default:
		return backend.ModelEntry{}, "模型 " + name + "：响应格式无效"
	}
	toolChoice := strings.ToLower(strings.TrimSpace(r.toolChoice))
	switch toolChoice {
	case "", "auto", "none", "required":
	default:
		return backend.ModelEntry{}, "模型 " + name + "：工具选择取值无效"
	}
	currency := strings.ToUpper(strings.TrimSpace(r.currency))
	if currency == "" {
		currency = "USD"
	}
	proxy := strings.TrimSpace(r.proxyURL)
	return backend.ModelEntry{
		Name:             name,
		ModelID:          modelID,
		BaseURL:          strings.TrimSpace(r.baseURL),
		APIKey:           strings.TrimSpace(r.apiKey),
		Temperature:      temperature,
		TopP:             topP,
		MaxTokens:        maxTokens,
		FrequencyPenalty: frequencyPenalty,
		PresencePenalty:  presencePenalty,
		Seed:             seed,
		ReasoningEffort:  effort,
		ContextWindow:    ctxWindow,
		Vision:           r.vision,
		SupportsTools:    supportsTools,
		InputPrice:       inPrice,
		OutputPrice:      outPrice,
		CacheInputPrice:  cachePrice,
		Currency:         currency,
		APIKind:          apiKind,
		APIVersion:       strings.TrimSpace(r.apiVersion),
		Headers:          headers,
		ExtraBody:        extraBody,
		TimeoutSeconds:   timeout,
		ProxyURL:         proxy,
		Stream:           stream,
		MaxConcurrency:   maxConc,
		Disabled:         r.disabled,
		Stop:             splitListText(r.stop),
		ResponseFormat:   responseFormat,
		ToolChoice:       toolChoice,
		ReasoningBudget:  reasoningBudget,
	}, ""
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

func optFloatEqual(a, b *float64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func optIntEqual(a, b *int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func optSeedEqual(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func optBoolEqual(a, b *bool) bool {
	av := a == nil || *a
	bv := b == nil || *b
	return av == bv
}

func sameModelEntry(a, b backend.ModelEntry) bool {
	streamEq := func(x, y *bool) bool {
		xv := x == nil || *x
		yv := y == nil || *y
		return xv == yv
	}
	return a.Name == b.Name && a.ModelID == b.ModelID && a.BaseURL == b.BaseURL && a.APIKey == b.APIKey &&
		a.APIKind == b.APIKind && a.APIVersion == b.APIVersion &&
		reflect.DeepEqual(a.Headers, b.Headers) && reflect.DeepEqual(a.ExtraBody, b.ExtraBody) &&
		a.TimeoutSeconds == b.TimeoutSeconds && a.ProxyURL == b.ProxyURL &&
		streamEq(a.Stream, b.Stream) && a.MaxConcurrency == b.MaxConcurrency && a.Disabled == b.Disabled &&
		optFloatEqual(a.Temperature, b.Temperature) &&
		optFloatEqual(a.TopP, b.TopP) &&
		optIntEqual(a.MaxTokens, b.MaxTokens) &&
		optFloatEqual(a.FrequencyPenalty, b.FrequencyPenalty) &&
		optFloatEqual(a.PresencePenalty, b.PresencePenalty) &&
		optSeedEqual(a.Seed, b.Seed) &&
		a.ReasoningEffort == b.ReasoningEffort &&
		a.ContextWindow == b.ContextWindow && a.Vision == b.Vision &&
		optBoolEqual(a.SupportsTools, b.SupportsTools) &&
		a.InputPrice == b.InputPrice && a.OutputPrice == b.OutputPrice &&
		a.CacheInputPrice == b.CacheInputPrice && a.Currency == b.Currency &&
		reflect.DeepEqual(a.Stop, b.Stop) && a.ResponseFormat == b.ResponseFormat &&
		a.ToolChoice == b.ToolChoice && optIntEqual(a.ReasoningBudget, b.ReasoningBudget)
}

// saveConfig 提交模型列表，校验写盘错误并回读比对。
// 后端 setter 返回真实写盘错误（内存可能已生效但配置文件没写成功），
// 叠加 Config() 回读比对，给用户明确的成功/失败回执。
func (a *chatApp) saveConfig() {
	a.settings.cfg = nil // 保存必然改配置：快照缓存失效
	models, reason := a.buildModelEntries()
	if reason != "" {
		setStatus(&a.settings.status, &a.settings.statusOK, "保存失败："+reason, false)
		return
	}

	wantActive := a.currentDraftName()
	if err := a.backend.SaveModels(models, wantActive); err != nil {
		setStatus(&a.settings.status, &a.settings.statusOK, "保存失败："+err.Error()+"（本进程内已生效，重启会丢失）", false)
		a.refreshCfgPanel("models")
		return
	}
	fallbacks := splitListText(a.settings.draft.fallbackModels)
	if err := a.backend.SetModelRouting(strings.TrimSpace(a.settings.draft.utilityModel),
		strings.TrimSpace(a.settings.draft.subagentModel), fallbacks); err != nil {
		setStatus(&a.settings.status, &a.settings.statusOK, "模型路由保存失败："+err.Error(), false)
		a.refreshCfgPanel("models")
		return
	}

	after := a.backend.Config()
	matched := after.ActiveModel == wantActive && len(after.Models) == len(models)
	if matched {
		for i := range models {
			if !sameModelEntry(after.Models[i], models[i]) {
				matched = false
				break
			}
		}
	}
	if !matched {
		setStatus(&a.settings.status, &a.settings.statusOK, "保存未生效：请检查配置文件是否可写", false)
	} else {
		setStatus(&a.settings.status, &a.settings.statusOK, "已保存并写入配置文件，下一回合完全生效", true)
	}
	// 回读不匹配只代表写盘失败：内存配置已生效，选择器仍需即时跟上
	// 实际生效的列表与选中项，与其他失败路径对齐。
	a.syncConfigNow()
	a.refreshCfgPanel("models")
}
