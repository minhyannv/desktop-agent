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
	if tr.reasoningStream != "" || len(tr.items) != 2 ||
		tr.items[1].kind != backend.TurnItemKindThinking || tr.items[1].text != "先想再想" {
		t.Fatalf("思考定稿应落入时间线: items=%+v stream=%q", tr.items, tr.reasoningStream)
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

// TestThinkingRendersBeforeRelatedToolCalls 断言思考按时间线排在对应工具调用前：
// 第一轮思考 → 工具组 → 第二轮思考 → 最终回复；各思考块独立折叠。
func TestThinkingRendersBeforeRelatedToolCalls(t *testing.T) {
	app, _ := newTestApp("chat")
	tr := app.appendTurn("问题", chat.Running)
	app.handleEvent(backend.AgentEvent{Kind: backend.EventReasoningDelta, StreamID: "s1", Text: "第一轮思考"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventReasoningCommit, StreamID: "s1", Text: "第一轮思考"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolStart, Tool: "read_file", Detail: "main.go", CallID: "t1"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolEnd, Tool: "read_file", Status: "completed", Text: "ok", CallID: "t1"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventReasoningDelta, StreamID: "s2", Text: "第二轮思考"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventReasoningCommit, StreamID: "s2", Text: "第二轮思考"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTextCommit, StreamID: "s2", Text: "最终答案"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnEnd})
	if len(tr.items) != 4 ||
		tr.items[1].kind != backend.TurnItemKindThinking || tr.items[2].kind != backend.TurnItemKindTool ||
		tr.items[3].kind != backend.TurnItemKindThinking {
		t.Fatalf("时间线顺序不符: %+v", tr.items)
	}

	tt := ui.NewTester(app.view, 900, 900)
	first, ok1 := tt.Find("第一轮思考")
	tool, ok2 := tt.Find("执行了 1 个工具")
	second, ok3 := tt.Find("第二轮思考")
	final, ok4 := tt.Find("最终答案")
	if !ok1 || !ok2 || !ok3 || !ok4 {
		t.Fatalf("渲染内容缺失: ok=(%v,%v,%v,%v) texts=%v", ok1, ok2, ok3, ok4, tt.Texts())
	}
	if !(first.Y < tool.Y && tool.Y < second.Y && second.Y < final.Y) {
		t.Errorf("应显示为思考→工具→思考→最终回复: y=%v,%v,%v,%v", first.Y, tool.Y, second.Y, final.Y)
	}

	// 折叠第一块思考不影响第二块。
	if err := tt.Click("收起"); err != nil {
		t.Fatalf("点击收起第一块思考: %v", err)
	}
	expectLabel(t, tt, "第一轮思考", false)
	expectLabel(t, tt, "第二轮思考", true)
}

func TestRestoreHistoryRestoresThinking(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.history = []backend.TurnSummary{{
		Items: []backend.TurnItem{
			{Kind: backend.TurnItemKindUser, Text: "问题"},
			{Kind: backend.TurnItemKindThinking, Text: "历史思考内容"},
			{Kind: backend.TurnItemKindTool, Step: &backend.TurnStep{Action: "read_file", Status: "completed"}},
		},
		Final: "答复", Result: "done",
	}}
	app.restoreHistory()
	tr := app.chat.entries[0].turn
	if tr == nil || len(tr.items) != 3 || tr.items[1].kind != backend.TurnItemKindThinking ||
		tr.items[1].text != "历史思考内容" || tr.items[2].kind != backend.TurnItemKindTool {
		t.Fatalf("恢复的思考时间线 = %+v", tr)
	}
	tt := ui.NewTester(app.view, 900, 700)
	expectLabel(t, tt, "思考过程", true)
	expectLabel(t, tt, "历史思考内容", true)
	thinking, ok1 := tt.Find("历史思考内容")
	tool, ok2 := tt.Find("执行了 1 个工具")
	if !ok1 || !ok2 || thinking.Y >= tool.Y {
		t.Errorf("恢复后思考应排在工具之前: y=%v,%v ok=%v,%v", thinking.Y, tool.Y, ok1, ok2)
	}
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
	// 展开后每个数值输入框都用占位符写明实际默认值，避免只显示模糊的「默认」。
	placeholders := map[string]bool{}
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleTextField && info.Placeholder != "" {
			placeholders[info.Placeholder] = true
		}
	}
	for _, want := range []string{"默认 1", "默认 8192", "默认随机", "默认 0", "默认 65536", "默认不限", "默认不设置", "默认不设"} {
		if !placeholders[want] {
			t.Errorf("高级参数输入框缺少明确默认值占位符 %q，现有: %v", want, placeholders)
		}
	}
}
