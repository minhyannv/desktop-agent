package frontend

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components/chat"

	"desktop-agent/backend"
)

func TestReasoningEventsRenderAndCollapse(t *testing.T) {
	app, _ := newTestApp("chat")
	tr := app.appendTurn("问题", chat.Running)

	app.handleEvent(backend.AgentEvent{Kind: backend.EventReasoningDelta, StreamID: "s1", Text: "先想"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventReasoningDelta, StreamID: "s1", Text: "再想"})
	if tr.reasoningStream != "先想再想" {
		t.Fatalf("流式思考 = %q, want 先想再想", tr.reasoningStream)
	}
	live := ui.NewTester(app.view, 900, 700)
	expectLabel(t, live, "思考过程", true)
	expectLabel(t, live, "思考中…", true)
	expectLabel(t, live, "先想再想", true)

	app.handleEvent(backend.AgentEvent{Kind: backend.EventReasoningCommit, StreamID: "s1", Text: "先想再想"})
	if tr.thinking != "先想再想" || tr.reasoningStream != "" {
		t.Fatalf("思考定稿状态不符: thinking=%q stream=%q", tr.thinking, tr.reasoningStream)
	}
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTextCommit, StreamID: "s1", Text: "最终答案"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnEnd})

	tt := ui.NewTester(app.view, 900, 700)
	expectLabel(t, tt, "思考过程", true)
	expectLabel(t, tt, "先想再想", true)
	expectLabel(t, tt, "最终答案", true)
	if err := tt.Click("收起"); err != nil {
		t.Fatalf("点击收起思考: %v", err)
	}
	expectLabel(t, tt, "展开", true)
	expectLabel(t, tt, "先想再想", false)
	if err := tt.Click("展开"); err != nil {
		t.Fatalf("点击展开思考: %v", err)
	}
	expectLabel(t, tt, "先想再想", true)
}

func TestRestoreHistoryRestoresThinking(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.history = []backend.TurnSummary{{
		Items: []backend.TurnItem{{Kind: backend.TurnItemKindUser, Text: "问题"}}, Final: "答复", Result: "done", Thinking: "历史思考内容",
	}}
	app.restoreHistory()
	if len(app.entries) != 1 || app.entries[0].turn == nil || app.entries[0].turn.thinking != "历史思考内容" {
		t.Fatalf("恢复的思考内容 = %+v", app.entries)
	}
	tt := ui.NewTester(app.view, 900, 700)
	expectLabel(t, tt, "思考过程", true)
	expectLabel(t, tt, "历史思考内容", true)
}

func TestModelParamsDraftSaveAndValidation(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg = backend.ConfigInfo{Models: []backend.ModelEntry{{Name: "m1", BaseURL: "https://api.test/v1", APIKey: "sk-1"}}, ActiveModel: "m1"}
	app.initCfgDraft(fake.cfg)
	row := &app.settings.draft.models[0]
	row.temperature = "0.7"
	row.topP = "0.9"
	row.maxTokens = "2048"
	row.frequencyPenalty = "0.1"
	row.presencePenalty = "0.2"
	row.seed = "42"
	row.reasoningEffort = "high"
	app.saveConfig()
	if !app.settings.statusOK {
		t.Fatalf("合法参数保存失败: %s", app.settings.status)
	}
	got := fake.cfg.Models[0]
	if got.Temperature == nil || *got.Temperature != 0.7 ||
		got.TopP == nil || *got.TopP != 0.9 ||
		got.MaxTokens == nil || *got.MaxTokens != 2048 ||
		got.FrequencyPenalty == nil || *got.FrequencyPenalty != 0.1 ||
		got.PresencePenalty == nil || *got.PresencePenalty != 0.2 ||
		got.Seed == nil || *got.Seed != 42 || got.ReasoningEffort != "high" {
		t.Fatalf("保存后的模型参数 = %+v", got)
	}

	badCases := []struct {
		name  string
		apply func(r *modelDraftRow)
	}{
		{"温度越界", func(r *modelDraftRow) { r.temperature = "2.5" }},
		{"温度非数字", func(r *modelDraftRow) { r.temperature = "abc" }},
		{"TopP 越界", func(r *modelDraftRow) { r.topP = "1.5" }},
		{"最大 tokens 非正", func(r *modelDraftRow) { r.maxTokens = "0" }},
		{"频率惩罚越界", func(r *modelDraftRow) { r.frequencyPenalty = "-3" }},
		{"存在惩罚越界", func(r *modelDraftRow) { r.presencePenalty = "3" }},
		{"种子非整数", func(r *modelDraftRow) { r.seed = "x" }},
		{"思考强度非法", func(r *modelDraftRow) { r.reasoningEffort = "ultra" }},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			app.initCfgDraft(fake.cfg)
			tc.apply(&app.settings.draft.models[0])
			app.saveConfig()
			if app.settings.statusOK || !strings.Contains(app.settings.status, "保存失败") {
				t.Errorf("非法参数应保存失败: %q", app.settings.status)
			}
			if fake.cfg.Models[0].Temperature == nil || *fake.cfg.Models[0].Temperature != 0.7 {
				t.Errorf("校验失败不应写入后端: %+v", fake.cfg.Models[0])
			}
		})
	}
}

func TestSettingsRendersModelParamsFields(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg.Models = []backend.ModelEntry{{Name: "m1"}}
	fake.cfg.ActiveModel = "m1"
	app.openSettings()
	tt := ui.NewTester(app.view, 900, 700)
	// 高级参数默认折叠，只展示摘要。
	for _, label := range []string{"温度", "Top P", "最大 tokens", "种子", "频率惩罚", "存在惩罚", "思考"} {
		expectLabel(t, tt, label, false)
	}
	expectLabel(t, tt, "高级参数：全部默认", true)
	if err := tt.Click("高级参数"); err != nil {
		t.Fatalf("展开高级参数: %v", err)
	}
	for _, label := range []string{"温度", "Top P", "最大 tokens", "种子", "频率惩罚", "存在惩罚", "思考"} {
		expectLabel(t, tt, label, true)
	}
}
