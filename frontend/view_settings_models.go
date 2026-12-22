package frontend

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"

	"desktop-agent/backend"
)

// cfgDraft 是设置页「模型列表」的编辑草稿。
// 字段所见即所得：初始化带入当前值（含密钥，界面掩码显示），提交时空值即最终值。
type cfgDraft struct {
	models []modelDraftRow
}

// modelDraftRow 是一行模型编辑草稿。current 标记哪一行是当前选中模型，
// 跟着行走：即使把当前模型改名，保存时也能用新名字作为 active。
// 可选参数以字符串保存表单原值，保存时统一解析校验。
type modelDraftRow struct {
	name             string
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
	vision           bool
	supportsTools    bool
	preset           string
	current          bool
}

// modelPreset 是常见 OpenAI 兼容服务的模型能力模板。
type modelPreset struct {
	ID            string
	Label         string
	BaseURL       string
	ContextWindow int
	Vision        bool
	SupportsTools bool
	InputPrice    float64
	OutputPrice   float64
}

var modelPresets = []modelPreset{
	{ID: "openai", Label: "OpenAI（GPT-4o / 兼容）", BaseURL: "https://api.openai.com/v1", ContextWindow: 128000, Vision: true, SupportsTools: true, InputPrice: 2.5, OutputPrice: 10},
	{ID: "openai-o", Label: "OpenAI（o3 / 推理）", BaseURL: "https://api.openai.com/v1", ContextWindow: 200000, Vision: true, SupportsTools: true, InputPrice: 2, OutputPrice: 8},
	{ID: "deepseek", Label: "DeepSeek", BaseURL: "https://api.deepseek.com/v1", ContextWindow: 64000, Vision: false, SupportsTools: true, InputPrice: 0.27, OutputPrice: 1.1},
	{ID: "openrouter", Label: "OpenRouter", BaseURL: "https://openrouter.ai/api/v1", ContextWindow: 128000, Vision: true, SupportsTools: true},
	{ID: "gemini", Label: "Google Gemini（OpenAI 兼容）", BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai/", ContextWindow: 1000000, Vision: true, SupportsTools: true, InputPrice: 0.15, OutputPrice: 0.6},
	{ID: "qwen", Label: "通义千问（DashScope 兼容）", BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1", ContextWindow: 128000, Vision: false, SupportsTools: true},
	{ID: "moonshot", Label: "Moonshot Kimi", BaseURL: "https://api.moonshot.cn/v1", ContextWindow: 128000, Vision: false, SupportsTools: true},
	{ID: "siliconflow", Label: "SiliconFlow", BaseURL: "https://api.siliconflow.cn/v1", ContextWindow: 64000, Vision: false, SupportsTools: true},
	{ID: "groq", Label: "Groq", BaseURL: "https://api.groq.com/openai/v1", ContextWindow: 128000, Vision: false, SupportsTools: true},
	{ID: "ollama", Label: "Ollama（本地）", BaseURL: "http://localhost:11434/v1", ContextWindow: 8192, Vision: false, SupportsTools: true},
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
		rows = append(rows, modelDraftRow{
			name:             m.Name,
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
			vision:           m.Vision,
			supportsTools:    m.SupportsTools == nil || *m.SupportsTools,
			current:          m.Name == cfg.ActiveModel,
		})
	}
	if len(rows) == 0 { // 防御：配置被手工改坏时至少给一行可编辑
		rows = append(rows, modelDraftRow{name: cfg.ActiveModel, supportsTools: true, current: true})
	}
	if !hasCurrentRow(rows) {
		rows[0].current = true
	}
	a.settings.draft = cfgDraft{models: rows}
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
	a.settings.draft.models = append(a.settings.draft.models, modelDraftRow{supportsTools: true})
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

// modelsPanel 渲染模型列表面板：逐行编辑（连接信息 + 采样参数 + 思考强度）、
// 设为当前、删除与添加，以及保存/重置操作行与回执。
// 列表编辑动作延迟到面板渲染结束后执行，避免在遍历切片时增删元素。
func (a *chatApp) modelsPanel(c *ui.Context) {
	t := c.Theme()
	pendingAdd, pendingRemove, pendingCurrent := false, -1, -1

	settingsCard(c, func() {
		components.Text(c, fmt.Sprintf("模型（%d）", len(a.settings.draft.models))).FontSize(fontBody).Bold()
		components.Text(c, "API 地址与密钥须兼容 OpenAI；留空项使用默认值，思考留空不发送。").
			FontSize(fontCaption).TextColor(t.TextMuted)

		for i := range a.settings.draft.models {
			i := i
			r := &a.settings.draft.models[i]
			advancedOpen := a.settings.modelAdvanced[i]
			ui.Box(c).FillWidth().Padding(space12, space14).Radius(radiusMD).Border(1, t.Border).Gap(space6).Children(func() {
				// 预设模板：一键填入常见服务地址与能力参数。
				ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
					components.Text(c, "预设").FontSize(fontCaption).TextColor(t.TextMuted).Width(40)
					sel := components.NativeSelect(c, &r.preset, modelPresetOptions)
					sel.Trigger.Label("模型预设 " + r.name).Width(260)
					if r.preset != "" {
						if mp := findModelPreset(r.preset); mp != nil {
							if strings.TrimSpace(r.name) == "" {
								r.name = mp.ID
							}
							r.baseURL = mp.BaseURL
							if mp.ContextWindow > 0 {
								r.contextWindow = strconv.Itoa(mp.ContextWindow)
							}
							r.vision = mp.Vision
							r.supportsTools = mp.SupportsTools
							r.inputPrice = formatPriceValue(mp.InputPrice)
							r.outputPrice = formatPriceValue(mp.OutputPrice)
						}
						r.preset = ""
					}
				})
				// 常显连接信息：名称 / 地址 / 密钥。
				ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
					components.Text(c, "名称").FontSize(fontCaption).TextColor(t.TextMuted).Width(40)
					components.TextBox(c, &r.name, components.TextBoxOptions{}).
						Placeholder("模型 ID").Width(190)
					components.Text(c, "地址").FontSize(fontCaption).TextColor(t.TextMuted).Width(40)
					components.TextBox(c, &r.baseURL, components.TextBoxOptions{}).
						Placeholder("不填默认 OpenAI 官方地址").Grow(1).MinWidth(180)
					components.Text(c, "密钥").FontSize(fontCaption).TextColor(t.TextMuted).Width(40)
					components.TextBox(c, &r.apiKey, components.TextBoxOptions{}).
						Placeholder("该模型的 API Key").Password().Grow(1).MinWidth(180)
				})
				// 操作行：当前状态 + 高级参数摘要与折叠开关 + 删除。
				ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
					if r.current {
						components.Text(c, "● 当前模型").FontSize(fontCaption).TextColor(t.Accent)
					} else if btn := components.Button(c, "设为当前", components.ButtonGhost).
						Disabled(strings.TrimSpace(r.name) == ""); btn.Clicked() {
						// 名称未填时禁用：current 标记先行会让用户误以为设置成功，
						// 实际保存时才被「模型名称不能为空」拦下。
						pendingCurrent = i
					}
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
					if btn := components.Button(c, "删除", components.ButtonGhost); btn.Clicked() {
						pendingRemove = i
					}
				})
				if advancedOpen {
					// 高级采样参数：默认折叠，避免每个模型三行常驻撑爆列表。
					ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
						components.Text(c, "温度").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.temperature, components.TextBoxOptions{}).
							Placeholder("默认").Width(72)
						components.Text(c, "Top P").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.topP, components.TextBoxOptions{}).
							Placeholder("默认").Width(72)
						components.Text(c, "最大 tokens").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.maxTokens, components.TextBoxOptions{}).
							Placeholder("默认 8192").Width(96)
						components.Text(c, "种子").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.seed, components.TextBoxOptions{}).
							Placeholder("默认").Width(76)
					})
					ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
						components.Text(c, "频率惩罚").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.frequencyPenalty, components.TextBoxOptions{}).
							Placeholder("默认").Width(72)
						components.Text(c, "存在惩罚").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.presencePenalty, components.TextBoxOptions{}).
							Placeholder("默认").Width(72)
						components.Text(c, "思考").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						sel := components.NativeSelect(c, &r.reasoningEffort, reasoningEffortOptions)
						sel.Trigger.Label("思考强度 " + r.name).Width(156)
					})
					// 能力声明与计价：上下文窗口、视觉、工具调用与每百万 token 单价。
					ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
						components.Text(c, "上下文窗口").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.contextWindow, components.TextBoxOptions{}).
							Placeholder("默认").Width(96)
						components.Text(c, "输入单价").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.inputPrice, components.TextBoxOptions{}).
							Placeholder("$/1M").Width(72)
						components.Text(c, "输出单价").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.outputPrice, components.TextBoxOptions{}).
							Placeholder("$/1M").Width(72)
					})
					ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
						components.Text(c, "能力").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.Switch(c, &r.vision, "支持图片输入", components.SwitchOptions{HideLabel: true, Compact: true})
						components.Text(c, "视觉输入").FontSize(fontCaption).TextColor(t.TextMuted)
						components.Switch(c, &r.supportsTools, "支持工具调用", components.SwitchOptions{HideLabel: true, Compact: true})
						components.Text(c, "工具调用").FontSize(fontCaption).TextColor(t.TextMuted)
					})
				}
			})
		}
		if btn := components.Button(c, "+ 添加模型", components.ButtonOutline); btn.Clicked() {
			pendingAdd = true
		}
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

	// 面板渲染结束后再改草稿切片，下一帧重新绑定控件指针。
	if pendingRemove >= 0 {
		a.removeModelRow(pendingRemove)
	} else if pendingCurrent >= 0 {
		a.setCurrentRow(pendingCurrent)
	}
	if pendingAdd {
		a.addModelRow()
	}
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
		// API 地址可选：不填默认 OpenAI 官方地址。
		if strings.TrimSpace(r.apiKey) == "" {
			return nil, "模型 " + name + " 缺少 API Key"
		}
		temperature, msg := parseOptionalFloat(r.temperature, "temperature", 0, 2)
		if msg != "" {
			return nil, "模型 " + name + "：" + msg
		}
		topP, msg := parseOptionalFloat(r.topP, "top_p", 0, 1)
		if msg != "" {
			return nil, "模型 " + name + "：" + msg
		}
		maxTokens, msg := parseOptionalPositiveInt(r.maxTokens, "max_tokens")
		if msg != "" {
			return nil, "模型 " + name + "：" + msg
		}
		frequencyPenalty, msg := parseOptionalFloat(r.frequencyPenalty, "frequency_penalty", -2, 2)
		if msg != "" {
			return nil, "模型 " + name + "：" + msg
		}
		presencePenalty, msg := parseOptionalFloat(r.presencePenalty, "presence_penalty", -2, 2)
		if msg != "" {
			return nil, "模型 " + name + "：" + msg
		}
		seed, msg := parseOptionalSeed(r.seed, "seed")
		if msg != "" {
			return nil, "模型 " + name + "：" + msg
		}
		effort := strings.ToLower(strings.TrimSpace(r.reasoningEffort))
		if !validReasoningEffortOption(effort) {
			return nil, "模型 " + name + "：思考强度取值无效"
		}
		ctxWindow := 0
		if raw := strings.TrimSpace(r.contextWindow); raw != "" {
			v, err := strconv.Atoi(raw)
			if err != nil || v <= 0 {
				return nil, "模型 " + name + "：上下文窗口必须是正整数"
			}
			ctxWindow = v
		}
		inPrice, msg := parseOptionalNonNegative(r.inputPrice, "输入单价")
		if msg != "" {
			return nil, "模型 " + name + "：" + msg
		}
		outPrice, msg := parseOptionalNonNegative(r.outputPrice, "输出单价")
		if msg != "" {
			return nil, "模型 " + name + "：" + msg
		}
		var supportsTools *bool
		if !r.supportsTools {
			f := false
			supportsTools = &f
		}
		models = append(models, backend.ModelEntry{
			Name:             name,
			BaseURL:          r.baseURL,
			APIKey:           r.apiKey,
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
		})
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
	return a.Name == b.Name && a.BaseURL == b.BaseURL && a.APIKey == b.APIKey &&
		optFloatEqual(a.Temperature, b.Temperature) &&
		optFloatEqual(a.TopP, b.TopP) &&
		optIntEqual(a.MaxTokens, b.MaxTokens) &&
		optFloatEqual(a.FrequencyPenalty, b.FrequencyPenalty) &&
		optFloatEqual(a.PresencePenalty, b.PresencePenalty) &&
		optSeedEqual(a.Seed, b.Seed) &&
		a.ReasoningEffort == b.ReasoningEffort &&
		a.ContextWindow == b.ContextWindow && a.Vision == b.Vision &&
		optBoolEqual(a.SupportsTools, b.SupportsTools) &&
		a.InputPrice == b.InputPrice && a.OutputPrice == b.OutputPrice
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
