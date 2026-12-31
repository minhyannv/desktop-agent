package frontend

import (
	"desktop-agent/backend"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components/chat"
)

// 子代理事件序列：progress 挂到触发它的 task 卡下，sub_end 收敛起始行。
func TestSubagentProgressAttachedToTaskCard(t *testing.T) {
	app, _ := newTestApp("chat")
	app.entries = append(app.entries, convEntry{turn: &turnRecord{
		id: "turn-1", items: []turnItem{{kind: backend.TurnItemKindUser, text: "并行处理"}}, status: chat.Running,
	}})
	app.currentTurn = app.entries[0].turn

	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolStart, Tool: "spawn_subagent", Detail: `{"description":"做个事"}`})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventSubStart, Tool: "spawn_subagent", RunID: "sub-1", Text: "做个事"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventSubTurn, Tool: "spawn_subagent", RunID: "sub-1", Detail: "第 1/30 轮", Text: "先看看"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventSubToolStart, Tool: "spawn_subagent", RunID: "sub-1", Detail: "read_file a.go"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventSubToolEnd, Tool: "spawn_subagent", RunID: "sub-1", Text: "文件内容"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventSubEnd, Tool: "spawn_subagent", RunID: "sub-1", Status: "completed", Text: "已完成"})

	tr := app.entries[0].turn
	if len(tr.tools) != 1 || tr.tools[0].runID != "sub-1" {
		t.Fatalf("task 卡未绑定 runID: tools=%+v", tr.tools)
	}
	subs := tr.tools[0].subs
	if len(subs) != 3 {
		t.Fatalf("子步骤数 = %d, want 3（start/turn/tool；end 收敛到 start 行）", len(subs))
	}
	if subs[0].status != chat.Completed || subs[0].output != "已完成" {
		t.Errorf("子代理汇总行未收敛: %+v", subs[0])
	}
	if subs[2].status != chat.Completed || subs[2].output != "文件内容" {
		t.Errorf("工具行未收敛: %+v", subs[2])
	}
	if !tr.tools[0].state.Expanded {
		t.Error("子代理开始后 task 行应自动展开")
	}
}

// 同回合两次 task：各自的 sub_* 事件不能串到另一张卡。
func TestSubagentEventsDoNotCrossRuns(t *testing.T) {
	app, _ := newTestApp("chat")
	app.entries = append(app.entries, convEntry{turn: &turnRecord{
		id: "turn-1", items: []turnItem{{kind: backend.TurnItemKindUser, text: "两件事"}}, status: chat.Running,
	}})
	app.currentTurn = app.entries[0].turn

	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolStart, Tool: "spawn_subagent", Detail: "A"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventSubStart, Tool: "spawn_subagent", RunID: "sub-A", Text: "任务A"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventSubEnd, Tool: "spawn_subagent", RunID: "sub-A", Status: "completed", Text: "A 完成"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolEnd, Tool: "spawn_subagent", Text: "A"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolStart, Tool: "spawn_subagent", Detail: "B"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventSubStart, Tool: "spawn_subagent", RunID: "sub-B", Text: "任务B"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventSubTurn, Tool: "spawn_subagent", RunID: "sub-B", Detail: "第 2/30 轮", Text: "B 进度"})

	tr := app.entries[0].turn
	if len(tr.tools) != 2 {
		t.Fatalf("工具卡 = %d, want 2", len(tr.tools))
	}
	if tr.tools[0].runID != "sub-A" || tr.tools[1].runID != "sub-B" {
		t.Fatalf("runID 串号: A=%q B=%q", tr.tools[0].runID, tr.tools[1].runID)
	}
	if len(tr.tools[0].subs) != 1 || tr.tools[0].subs[0].output != "A 完成" {
		t.Errorf("A 子步骤被污染: %+v", tr.tools[0].subs)
	}
	if len(tr.tools[1].subs) != 2 {
		t.Errorf("B 子步骤 = %d, want 2: %+v", len(tr.tools[1].subs), tr.tools[1].subs)
	}
}

// 回合中断时子步骤不得永久停在 Running。
func TestFinishTurnSettlesSubagentSteps(t *testing.T) {
	app, _ := newTestApp("chat")
	app.entries = append(app.entries, convEntry{turn: &turnRecord{
		id: "turn-1", items: []turnItem{{kind: backend.TurnItemKindUser, text: "长任务"}}, status: chat.Running,
	}})
	app.currentTurn = app.entries[0].turn

	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolStart, Tool: "spawn_subagent", Detail: "长任务"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventSubStart, Tool: "spawn_subagent", RunID: "sub-1", Text: "长任务"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventSubToolStart, Tool: "spawn_subagent", RunID: "sub-1", Detail: "bash sleep"})

	app.finishTurn()
	subs := app.entries[0].turn.tools[0].subs
	for i, ss := range subs {
		if ss.status == chat.Running {
			t.Errorf("子步骤 %d 仍在 Running: %+v", i, ss)
		}
	}
}

// 英文界面下子代理步骤同样按稳定 kind 收敛：状态匹配不得依赖翻译后的展示文案。
func TestSubagentProgressSettlesInEnglishUI(t *testing.T) {
	t.Cleanup(func() { setUILang("zh") })
	setUILang("en")
	app, _ := newTestApp("chat")
	app.entries = append(app.entries, convEntry{turn: &turnRecord{
		id: "turn-1", items: []turnItem{{kind: backend.TurnItemKindUser, text: "并行处理"}}, status: chat.Running,
	}})
	app.currentTurn = app.entries[0].turn

	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolStart, Tool: "spawn_subagent", Detail: "做个事"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventSubStart, Tool: "spawn_subagent", RunID: "sub-1", Text: "做个事"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventSubToolStart, Tool: "spawn_subagent", RunID: "sub-1", Detail: "read_file a.go"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventSubToolEnd, Tool: "spawn_subagent", RunID: "sub-1", Text: "文件内容"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventSubEnd, Tool: "spawn_subagent", RunID: "sub-1", Status: "completed", Text: "已完成"})

	subs := app.entries[0].turn.tools[0].subs
	if len(subs) != 2 {
		t.Fatalf("子步骤数 = %d, want 2", len(subs))
	}
	for i, ss := range subs {
		if ss.status == chat.Running {
			t.Errorf("英文界面下子步骤 %d 未收敛: %+v", i, ss)
		}
	}
	if subs[0].action != "Subagent" || subs[1].action != "Tool call" {
		t.Errorf("英文步骤文案 = %q / %q, want Subagent / Tool call", subs[0].action, subs[1].action)
	}
}

// 渲染冒烟：含子步骤的 task 卡能渲染，不 panic。
func TestSubagentProgressRenders(t *testing.T) {
	app, _ := newTestApp("chat")
	app.entries = append(app.entries, convEntry{turn: &turnRecord{
		id: "turn-1", items: []turnItem{{kind: backend.TurnItemKindUser, text: "任务"}}, status: chat.Completed, final: "完成",
	}})
	tr := app.entries[0].turn
	tr.tools = []toolCall{{
		id: "tool-1", action: "spawn_subagent", detail: "做事", status: chat.Completed,
		runID: "sub-1", output: "摘要",
		subs: []subStep{
			{id: "sub-1-start", action: "子代理", detail: "做事", status: chat.Completed, output: "已完成"},
			{id: "sub-1-tool-0", action: "工具", detail: "read_file a.go", status: chat.Completed, output: "ok"},
		},
	}}
	tr.items = append(tr.items, turnItem{kind: backend.TurnItemKindTool, toolIndex: 0})
	tt := ui.NewTester(app.view, 800, 600)
	tt.Frame() // 冒烟：含子步骤的回合渲染不 panic
}

// 完成后「task 工具行」可点开查看子代理步骤，步骤作为 task 活动行的展开内容呈现。
func TestSubagentProgressReopensAfterCompletion(t *testing.T) {
	app, _ := newTestApp("chat")
	app.entries = append(app.entries, convEntry{turn: &turnRecord{
		id: "turn-1", items: []turnItem{{kind: backend.TurnItemKindUser, text: "任务"}}, status: chat.Completed, final: "完成",
	}})
	tr := app.entries[0].turn
	tr.tools = []toolCall{{
		id: "tool-1", action: "spawn_subagent", detail: "做事", status: chat.Completed,
		runID: "sub-1", output: "摘要",
		subs: []subStep{
			{id: "sub-1-start", action: "子代理", detail: "做事", status: chat.Completed, output: "已完成"},
			{id: "sub-1-tool-0", action: "工具", detail: "read_file a.go", status: chat.Completed, output: "ok"},
		},
	}}
	tr.items = append(tr.items, turnItem{kind: backend.TurnItemKindTool, toolIndex: 0})

	// 完成态工具组默认折叠，点击摘要展开工具组。
	tt := ui.NewTester(app.view, 800, 600)
	tt.Frame()
	// 完成态步骤区整体折叠，先点顶部摘要展开。
	if err := tt.Click("执行了 1 个工具"); err != nil {
		t.Fatalf("展开步骤区失败: %v", err)
	}
	if tt.HasText("read_file a.go") {
		t.Fatal("子步骤应在 task 行折叠时隐藏")
	}
	if err := tt.Click("spawn_subagent 做事"); err != nil {
		t.Fatalf("点击 task 工具行失败: %v", err)
	}
	tt.Frame()
	if !tt.HasText("read_file a.go") {
		t.Fatal("点击 task 工具行后子步骤未展开")
	}
	if tt.HasText("子代理进度") {
		t.Fatal("子代理不应再渲染为独立步骤组")
	}
}
