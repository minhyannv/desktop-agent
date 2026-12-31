package frontend

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"desktop-agent/backend"
)

// 模型按 Provider 归类：连接参数由 Provider 共享，模型名称与模型 ID 由用户填写，
// 添加 Provider 只预填地址与协议，不自动生成模型名称/模型 ID。
func TestModelConfigGroupedByProvider(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg = backend.ConfigInfo{
		Models: []backend.ModelEntry{
			{Provider: "openai", Name: "gpt-a", ModelID: "gpt-4o", BaseURL: "https://api.openai.com/v1", APIKey: "sk-1"},
			{Provider: "openai", Name: "gpt-b", ModelID: "gpt-4o-mini", BaseURL: "https://api.openai.com/v1", APIKey: "sk-1"},
		},
		ActiveModel: "gpt-a",
	}
	app.initCfgDraft(fake.cfg)
	if len(app.settings.draft.providers) != 1 || app.settings.draft.providers[0].id != "openai" {
		t.Fatalf("同 Provider 模型应归入一个分组: %+v", app.settings.draft.providers)
	}
	if len(app.settings.draft.models) != 2 {
		t.Fatalf("模型数 = %d, want 2", len(app.settings.draft.models))
	}

	app.addProvider("deepseek")
	if len(app.settings.draft.providers) != 2 {
		t.Fatalf("添加 Provider 后分组数 = %d, want 2", len(app.settings.draft.providers))
	}
	ds := app.settings.draft.providers[1]
	if ds.id != "deepseek" || ds.baseURL != "https://api.deepseek.com/v1" || ds.apiKind != "chat" {
		t.Fatalf("DeepSeek 模板预填不对: %+v", ds)
	}
	if ds.apiKey != "" {
		t.Errorf("新 Provider 密钥应由用户填写，got %q", ds.apiKey)
	}
	if len(app.settings.draft.models) != 3 {
		t.Fatalf("添加 Provider 应附带一行空白模型: %d", len(app.settings.draft.models))
	}
	newRow := app.settings.draft.models[2]
	if newRow.provider != "deepseek" || newRow.name != "" || newRow.modelID != "" {
		t.Errorf("模型名称与模型 ID 应留空由用户填写: %+v", newRow)
	}

	// 同一 Provider 下可继续添加模型；删除后 Provider 仍保留。
	app.addModelRow("deepseek")
	if len(app.settings.draft.models) != 4 || app.settings.draft.models[3].provider != "deepseek" {
		t.Fatalf("添加模型未归入指定 Provider: %+v", app.settings.draft.models)
	}
	if len(app.settings.draft.providers) != 2 {
		t.Errorf("追加模型不应新建 Provider: %+v", app.settings.draft.providers)
	}
	app.removeModelRow(3)
	if len(app.settings.draft.models) != 3 || len(app.settings.draft.providers) != 2 {
		t.Fatalf("删除一个模型后应保留 Provider: providers=%d models=%d", len(app.settings.draft.providers), len(app.settings.draft.models))
	}

	// 修改 Provider 级连接参数会写入该 Provider 下所有模型；模型名称/ID 原样保存。
	app.settings.draft.providers[0].baseURL = "https://proxy.example/v1"
	app.settings.draft.models[2].name = "deepseek-v3"
	app.settings.draft.models[2].modelID = "deepseek-chat"
	app.settings.draft.providers[1].apiKey = "sk-ds"
	app.setCurrentRow(2)
	app.saveConfig()
	if !app.settings.statusOK {
		t.Fatalf("保存失败: %q", app.settings.status)
	}
	got := fake.cfg.Models
	if len(got) != 3 {
		t.Fatalf("保存后模型数 = %d", len(got))
	}
	if got[0].Provider != "openai" || got[1].Provider != "openai" ||
		got[0].BaseURL != "https://proxy.example/v1" || got[1].BaseURL != "https://proxy.example/v1" {
		t.Errorf("同 Provider 模型应共享并写入新的连接参数: %+v", got)
	}
	if got[2].Provider != "deepseek" || got[2].Name != "deepseek-v3" || got[2].ModelID != "deepseek-chat" ||
		got[2].BaseURL != "https://api.deepseek.com/v1" || got[2].APIKey != "sk-ds" {
		t.Errorf("DeepSeek 模型保存结果不对: %+v", got[2])
	}
	if fake.cfg.ActiveModel != "deepseek-v3" {
		t.Errorf("当前模型 = %q", fake.cfg.ActiveModel)
	}
}

// 已添加的预设 Provider 不再出现在「添加 Provider」下拉里；自定义 Provider 每次生成唯一分组。
func TestProviderAddOptionsAndCustomIDs(t *testing.T) {
	opts := providerAddOptionsFor([]providerDraft{{id: "openai", kind: "openai"}})
	hasOpenAI, hasDeepSeek, hasCustom := false, false, false
	for _, o := range opts {
		switch o.Value {
		case "openai":
			hasOpenAI = true
		case "deepseek":
			hasDeepSeek = true
		case "custom":
			hasCustom = true
		}
	}
	if hasOpenAI || !hasDeepSeek || !hasCustom {
		t.Errorf("选项过滤不对: openai=%v deepseek=%v custom=%v", hasOpenAI, hasDeepSeek, hasCustom)
	}

	app, _ := newTestApp("settings")
	app.settings.draft = cfgDraft{}
	app.addProvider("custom")
	app.addProvider("custom")
	if len(app.settings.draft.providers) != 2 {
		t.Fatalf("自定义 Provider 数 = %d", len(app.settings.draft.providers))
	}
	one, two := app.settings.draft.providers[0], app.settings.draft.providers[1]
	if one.id != "custom" || one.label != "自定义" || two.id != "custom-2" || two.label != "自定义 2" {
		t.Errorf("自定义 Provider 标识/名称不对: %+v / %+v", one, two)
	}
	if len(app.settings.draft.models) != 2 || app.settings.draft.models[0].provider == app.settings.draft.models[1].provider {
		t.Errorf("自定义 Provider 应各自附带独立模型行: %+v", app.settings.draft.models)
	}
}

// 未记录 Provider 的配置按协议/地址推断分组；自定义端点按连接参数拆分，不丢失各自配置。
func TestLegacyModelsInferProviders(t *testing.T) {
	app, _ := newTestApp("settings")
	cfg := backend.ConfigInfo{
		Models: []backend.ModelEntry{
			{Name: "p1", BaseURL: "https://api.openai.com/v1", APIKey: "sk-1"},
			{Name: "p2", BaseURL: "https://api.openai.com/v1/", APIKey: "sk-1"},
			{Name: "c1", BaseURL: "https://one.example/v1", APIKey: "k1"},
			{Name: "c2", BaseURL: "https://two.example/v1", APIKey: "k2"},
			{Name: "claude", BaseURL: "https://api.anthropic.com/v1", APIKey: "k3", APIKind: "anthropic"},
		},
		ActiveModel: "p1",
	}
	app.initCfgDraft(cfg)
	providers := app.settings.draft.providers
	if len(providers) != 4 {
		t.Fatalf("应推断出 4 个 Provider（openai/2 个自定义/anthropic）: %+v", providers)
	}
	byID := map[string]providerDraft{}
	for _, p := range providers {
		byID[p.id] = p
	}
	if openai, ok := byID["openai"]; !ok || openai.baseURL != "https://api.openai.com/v1" || openai.apiKey != "sk-1" {
		t.Errorf("OpenAI 旧配置归组不对: %+v", byID)
	}
	if custom, ok := byID["custom"]; !ok || custom.baseURL != "https://one.example/v1" || custom.apiKey != "k1" {
		t.Errorf("自定义旧配置 1 不对: %+v", byID)
	}
	if custom2, ok := byID["custom-2"]; !ok || custom2.baseURL != "https://two.example/v1" || custom2.apiKey != "k2" {
		t.Errorf("自定义旧配置 2 不对: %+v", byID)
	}
	if anthropic, ok := byID["anthropic"]; !ok || anthropic.apiKind != "anthropic" {
		t.Errorf("Anthropic 旧配置归组不对: %+v", byID)
	}
	rowProvider := map[string]string{}
	for _, r := range app.settings.draft.models {
		rowProvider[r.name] = r.provider
	}
	if rowProvider["p1"] != "openai" || rowProvider["p2"] != "openai" ||
		rowProvider["c1"] != "custom" || rowProvider["c2"] != "custom-2" || rowProvider["claude"] != "anthropic" {
		t.Errorf("模型归属不对: %+v", rowProvider)
	}
}

// 删除 Provider 的最后一个模型会一并移除该 Provider 分组及其折叠状态。
func TestDeletingLastModelRemovesProvider(t *testing.T) {
	app, _ := newTestApp("settings")
	app.initModelDraft(backend.ConfigInfo{
		Models: []backend.ModelEntry{
			{Provider: "openai", Name: "a", BaseURL: "https://api.openai.com/v1", APIKey: "k1"},
			{Provider: "deepseek", Name: "b", BaseURL: "https://api.deepseek.com/v1", APIKey: "k2"},
		},
		ActiveModel: "a",
	})
	app.settings.providerAdvanced["deepseek"] = true
	app.removeModelRow(1)
	if len(app.settings.draft.providers) != 1 || app.settings.draft.providers[0].id != "openai" {
		t.Fatalf("删除最后一行应移除 Provider 分组: %+v", app.settings.draft.providers)
	}
	if _, ok := app.settings.providerAdvanced["deepseek"]; ok {
		t.Error("删除 Provider 应清理其折叠状态")
	}
	app.removeModelRow(0)
	if len(app.settings.draft.providers) != 0 || len(app.settings.draft.models) != 0 {
		t.Errorf("删空后 providers=%+v models=%+v", app.settings.draft.providers, app.settings.draft.models)
	}
}

// 设置页按 Provider 分块渲染，模型名称与模型 ID 输入框均展示在各自模型行里。
func TestSettingsRendersProviderGroups(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg.Models = []backend.ModelEntry{
		{Provider: "openai", Name: "gpt-a", ModelID: "gpt-4o", BaseURL: "https://api.openai.com/v1", APIKey: "sk-1"},
		{Provider: "deepseek", Name: "ds", ModelID: "deepseek-chat", BaseURL: "https://api.deepseek.com/v1", APIKey: "sk-2"},
	}
	fake.cfg.ActiveModel = "gpt-a"
	app.openSettings()
	tt := ui.NewTester(app.view, 900, 700)
	expectLabel(t, tt, "模型（2）", true)
	expectLabel(t, tt, "OpenAI", true)
	expectLabel(t, tt, "DeepSeek", true)
	expectLabel(t, tt, "模型名称", true)
	expectLabel(t, tt, "模型 ID", true)
	expectLabel(t, tt, "高级连接：全部默认", true)
	expectLabel(t, tt, "+ 添加 Provider", true)
	// 模型行只保留设为默认/删除，不再提供复制、上移、下移。
	expectLabel(t, tt, "复制", false)
	expectLabel(t, tt, "上移", false)
	expectLabel(t, tt, "下移", false)
}

// 路由与回退在草稿里用行 ID 引用模型：保存时解析成当前模型名称，
// 模型改名后引用仍有效；清理引用发生在删行 / 改默认模型时。
func TestRoutingSelectorsUseRowIDsAndSaveNames(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg = backend.ConfigInfo{
		Models: []backend.ModelEntry{
			{Provider: "openai", Name: "a", BaseURL: "https://api.openai.com/v1", APIKey: "k1"},
			{Provider: "openai", Name: "b", BaseURL: "https://api.openai.com/v1", APIKey: "k1"},
			{Provider: "openai", Name: "c", BaseURL: "https://api.openai.com/v1", APIKey: "k1"},
		},
		ActiveModel:    "a",
		UtilityModel:   "b",
		SubagentModel:  "a",
		FallbackModels: []string{"b", "c"},
	}
	app.initCfgDraft(fake.cfg)
	ids := map[string]uint64{}
	for _, r := range app.settings.draft.models {
		ids[r.name] = r.id
	}
	d := &app.settings.draft
	if d.utilityRow != ids["b"] {
		t.Fatalf("辅助引用应映射到行 ID: utility=%d ids=%v", d.utilityRow, ids)
	}
	if app.model.subagentModel != "a" {
		t.Fatalf("默认子代理模型应从配置同步: model=%q", app.model.subagentModel)
	}
	if len(d.fallbackRows) != 2 || d.fallbackRows[0] != ids["b"] || d.fallbackRows[1] != ids["c"] {
		t.Fatalf("回退链应保持顺序映射到行 ID: %v", d.fallbackRows)
	}

	// 改名后保存：路由仍指向同一行，落盘为新名称。
	d.models[1].name = "b2"
	app.saveConfig()
	if !app.settings.statusOK {
		t.Fatalf("保存失败: %q", app.settings.status)
	}
	if fake.modelRoutingSet[0] != "b2" || fake.modelRoutingSet[1] != "a" {
		t.Errorf("路由保存名称不对（默认子代理模型应原样保留）: %+v", fake.modelRoutingSet)
	}
	fb, _ := fake.modelRoutingSet[2].([]string)
	if len(fb) != 2 || fb[0] != "b2" || fb[1] != "c" {
		t.Errorf("回退链保存名称不对: %+v", fb)
	}
}

// 删行与改默认模型会清理引用：被删的模型从路由与回退链移除，默认模型不能同时是回退项。
func TestRoutingReferencesCleanup(t *testing.T) {
	app, _ := newTestApp("settings")
	app.initModelDraft(backend.ConfigInfo{
		Models: []backend.ModelEntry{
			{Provider: "openai", Name: "a", BaseURL: "https://api.openai.com/v1", APIKey: "k1"},
			{Provider: "openai", Name: "b", BaseURL: "https://api.openai.com/v1", APIKey: "k1"},
			{Provider: "openai", Name: "c", BaseURL: "https://api.openai.com/v1", APIKey: "k1"},
		},
		ActiveModel:    "a",
		UtilityModel:   "b",
		SubagentModel:  "c",
		FallbackModels: []string{"b", "c"},
	})
	idx := map[string]int{}
	ids := map[string]uint64{}
	for i, r := range app.settings.draft.models {
		idx[r.name] = i
		ids[r.name] = r.id
	}
	// 设 b 为默认模型：b 应从回退链移出，辅助引用保留。
	app.setCurrentRow(idx["b"])
	if len(app.settings.draft.fallbackRows) != 1 || app.settings.draft.fallbackRows[0] != ids["c"] {
		t.Fatalf("默认模型应从回退链移出: %v", app.settings.draft.fallbackRows)
	}
	// 默认模型不能加入回退链；重复添加无效。
	app.addFallbackRow(ids["b"])
	if len(app.settings.draft.fallbackRows) != 1 {
		t.Fatalf("默认模型不应能加入回退链: %v", app.settings.draft.fallbackRows)
	}
	// 删除 c：回退链移除 c。
	app.removeModelRow(idx["c"])
	if len(app.settings.draft.fallbackRows) != 0 {
		t.Fatalf("删除模型应清理回退链引用: fallbacks=%v", app.settings.draft.fallbackRows)
	}
	// 删除 b（当前默认 + 辅助引用）：默认标记落到剩余首行，辅助引用清空。
	app.removeModelRow(idx["b"])
	if app.settings.draft.utilityRow != 0 || app.settings.draft.models[0].name != "a" || !app.settings.draft.models[0].current {
		t.Fatalf("删除默认模型后状态不对: %+v", app.settings.draft)
	}
}

// 设置页模型行用「默认模型」单选表达默认；无停用开关；
// 「高级路由」默认收起，展开后用下拉/列表管理辅助模型与回退链；
// 默认子代理模型已迁到子代理页，不再出现在高级路由里。
func TestSettingsRendersDefaultModelAndAdvancedRouting(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg.Models = []backend.ModelEntry{
		{Provider: "openai", Name: "a", ModelID: "a-id", BaseURL: "https://api.openai.com/v1", APIKey: "k1"},
		{Provider: "openai", Name: "b", ModelID: "b-id", BaseURL: "https://api.openai.com/v1", APIKey: "k1"},
	}
	fake.cfg.ActiveModel = "a"
	fake.cfg.UtilityModel = "b"
	app.openSettings()
	tt := ui.NewTester(app.view, 900, 700)
	expectLabel(t, tt, "● 默认模型", true)
	expectLabel(t, tt, "设为默认", true)
	expectLabel(t, tt, "停用", false)
	expectLabel(t, tt, "高级路由（可选）：辅助 b · 回退 未设置", true)
	expectLabel(t, tt, "辅助模型", false)

	// 展开高级路由（滚动区内的按钮在测试窗口外，直接置位后重建视图验证展开内容）。
	app.settings.routingOpen = true
	tt = ui.NewTester(app.view, 900, 700)
	expectLabel(t, tt, "辅助模型", true)
	expectLabel(t, tt, "子代理模型", false)
	expectLabel(t, tt, "回退链", true)
	expectLabel(t, tt, "辅助模型用于上下文压缩与摘要；回退链在当前模型调用失败时按顺序依次尝试；默认子代理模型在「子代理」页的默认子代理卡片中配置。", true)
	expectLabel(t, tt, "未设置回退模型", true)
	expectLabel(t, tt, "+ 添加回退", true)
	expectLabel(t, tt, "收起高级路由", true)

	// 唯一候选是可选的 b（a 是默认模型）；加入后摘要同步显示。
	if app.settings.fallbackPick == 0 {
		t.Fatal("回退候选下拉应默认选中可添加的模型")
	}
	app.addFallbackRow(app.settings.fallbackPick)
	if got := app.fallbackRowNames(); len(got) != 1 || got[0] != "b" {
		t.Fatalf("添加回退失败: %v", got)
	}
	tt = ui.NewTester(app.view, 900, 700)
	expectLabel(t, tt, "1. b", true)
}

// 当前会话单独切过模型时，输入区标出「本会话：xxx」；与默认模型一致时显示「模型：xxx」。
func TestComposerMarksSessionOverride(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.cfg.Models = []backend.ModelEntry{{Name: "m1"}, {Name: "m2"}}
	fake.cfg.ActiveModel = "m1"
	fake.cfg.SessionModel = "m2"
	app.syncConfigNow()
	tt := ui.NewTester(app.view, 900, 640)
	expectLabel(t, tt, "本会话：m2", true)
	expectLabel(t, tt, "模型：m1", false)

	// 去掉会话覆盖：回到显示默认模型。
	fake.cfg.SessionModel = ""
	app.syncConfigNow()
	tt = ui.NewTester(app.view, 900, 640)
	expectLabel(t, tt, "模型：m1", true)
	expectLabel(t, tt, "本会话：m2", false)
}

// 空配置打开设置页：不预置也不展开「自定义」Provider，直接显示空态；
// 添加 Provider 后首行模型自动成为默认模型。
func TestEmptyConfigShowsNoCustomProviderUntilAdded(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg = backend.ConfigInfo{}
	app.openSettings()
	if len(app.settings.draft.providers) != 0 || len(app.settings.draft.models) != 0 {
		t.Fatalf("空配置不应预建 Provider/模型: %+v / %+v", app.settings.draft.providers, app.settings.draft.models)
	}
	tt := ui.NewTester(app.view, 900, 700)
	expectLabel(t, tt, "模型（0）", true)
	expectLabel(t, tt, "尚未添加 Provider：在上方选择服务商后点击「+ 添加 Provider」。", true)
	expectLabel(t, tt, "模型名称", false)
	expectLabel(t, tt, "高级连接：全部默认", false)

	app.addProvider("openai")
	if len(app.settings.draft.providers) != 1 || app.settings.draft.providers[0].id != "openai" {
		t.Fatalf("添加 OpenAI 后分组不对: %+v", app.settings.draft.providers)
	}
	if len(app.settings.draft.models) != 1 || !app.settings.draft.models[0].current {
		t.Fatalf("首个模型行应自动成为默认模型: %+v", app.settings.draft.models)
	}
}
