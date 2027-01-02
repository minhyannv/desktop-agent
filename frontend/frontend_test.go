package frontend

import (
	"context"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components/chat"

	"desktop-agent/backend"
)

// 发送按钮必须是可点击的真实按钮：点击后提交输入、清空草稿并追加 Waiting 回合。
func TestComposerSendButtonSubmits(t *testing.T) {
	app, fake := newTestApp("chat")
	app.draft = "你好"
	tt := ui.NewTester(app.view, 800, 600)
	if err := tt.Click("发送"); err != nil {
		t.Fatalf("点击发送按钮: %v", err)
	}
	if len(fake.submitted) != 1 || fake.submitted[0] != "你好" {
		t.Fatalf("提交内容 = %v, want [你好]", fake.submitted)
	}
	if app.draft != "" {
		t.Errorf("草稿 = %q, want 空", app.draft)
	}
	if len(app.chat.entries) != 1 || app.chat.entries[0].turn == nil {
		t.Fatalf("对话流 = %+v, want 1 个回合", app.chat.entries)
	}
	tr := app.chat.entries[0].turn
	if len(testUserTexts(tr)) != 1 || testUserTexts(tr)[0] != "你好" || tr.status != chat.Waiting || !app.runningNow() {
		t.Errorf("回合状态 = prompts %q status %v running %v", testUserTexts(tr), tr.status, app.runningNow())
	}
}

// 欢迎页建议按钮点击即发送：提交建议文案。
func TestWelcomeChipSends(t *testing.T) {
	app, fake := newTestApp("chat")
	tt := ui.NewTester(app.view, 800, 600)
	want := suggestions[0]
	if err := tt.Click(want); err != nil {
		t.Fatalf("点击建议按钮 %q: %v", want, err)
	}
	if len(fake.submitted) != 1 || fake.submitted[0] != want {
		t.Fatalf("提交内容 = %v, want [%s]", fake.submitted, want)
	}
}

// cron 事件不进对话流：EventCronFire/End 不追加任何对话流条目
// （运行结果只在定时任务面板展示）。
func TestCronEventsNotInConversation(t *testing.T) {
	app, _ := newTestApp("chat")
	app.handleEvent(backend.AgentEvent{Kind: backend.EventCronFire, Tool: "job-1", Text: "检查项目进度"})
	app.handleEvent(backend.AgentEvent{
		Kind: backend.EventCronEnd, Tool: "job-1", Status: "completed", Text: "项目进度正常",
	})

	if len(app.chat.entries) != 0 {
		t.Fatalf("对话流 = %d 项, want 0（cron 事件不进对话流）", len(app.chat.entries))
	}
}

// 主对话回合运行中插入系统行后，liveTurn 倒序遍历仍能找到主对话回合，
// 后续工具事件不丢失归属。
func TestLiveTurnSkipsSystemEntries(t *testing.T) {
	app, _ := newTestApp("chat")
	app.chat.entries = append(app.chat.entries, convEntry{turn: &turnRecord{
		id: "turn-1", items: []turnItem{{kind: backend.TurnItemKindUser, text: "查一下"}}, status: chat.Running,
	}})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventCompactStart})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolStart, Tool: "read_file", Detail: "读取结果"})

	main := app.chat.entries[0].turn
	if len(main.tools) != 1 {
		t.Fatalf("主回合工具卡 = %d, want 1（跨过系统行后仍归属主回合）", len(main.tools))
	}
}

// 工具事件归属当前回合：ToolStart 追加 Running 活动卡，
// ToolEnd 倒序匹配同名 Running 调用并置 Completed。
func TestToolEventsUpdateLiveTurn(t *testing.T) {
	app, _ := newTestApp("chat")
	app.chat.entries = append(app.chat.entries, convEntry{turn: &turnRecord{
		id: "turn-1", items: []turnItem{{kind: backend.TurnItemKindUser, text: "查一下"}}, status: chat.Running,
	}})
	// fake 事件字段与后端 emit 对齐：ToolStart 参数在 Detail，ToolEnd 输出在 Text。
	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolStart, Tool: "list_files", Detail: "列出文件"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolStart, Tool: "read_file", Detail: "读取 README"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolStart, Tool: "read_file", Detail: "读取 main.go"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolEnd, Tool: "read_file", Text: "ok"})

	tr := app.chat.entries[0].turn
	if len(tr.tools) != 3 {
		t.Fatalf("活动卡数量 = %d, want 3", len(tr.tools))
	}
	if tr.tools[0].status != chat.Running {
		t.Errorf("list_files 状态 = %v, want Running", tr.tools[0].status)
	}
	if tr.tools[1].status != chat.Running {
		t.Errorf("第一次 read_file 状态 = %v, want Running（倒序匹配应命中最后一次）", tr.tools[1].status)
	}
	if tr.tools[2].status != chat.Completed || tr.tools[2].output != "ok" {
		t.Errorf("第二次 read_file = %v %q, want Completed ok", tr.tools[2].status, tr.tools[2].output)
	}
}

// 无前置卡片的回合：EventTurnStart 找不到 liveTurn 时按事件输入创建回合卡，
// 后续工具事件归属该卡片。
func TestTurnStartCreatesCard(t *testing.T) {
	app, _ := newTestApp("chat")
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnStart, Text: "继续上次的任务"})

	if len(app.chat.entries) != 1 || app.chat.entries[0].turn == nil {
		t.Fatalf("对话流 = %d 项，want 回合卡片", len(app.chat.entries))
	}
	tr := app.chat.entries[0].turn
	if len(testUserTexts(tr)) != 1 || testUserTexts(tr)[0] != "继续上次的任务" || tr.status != chat.Running || !app.runningNow() {
		t.Errorf("回合卡 = %q %v running=%v", testUserTexts(tr), tr.status, app.runningNow())
	}

	// 工具事件应归属补建的卡片。
	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolStart, Tool: "read_file", Detail: "读取结果"})
	if len(tr.tools) != 1 || tr.tools[0].action != "read_file" {
		t.Fatalf("工具卡 = %+v, want 归属补建回合", tr.tools)
	}
	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolEnd, Tool: "read_file", Text: "done"})
	if tr.tools[0].status != chat.Completed || tr.tools[0].output != "done" {
		t.Errorf("工具完成 = %v %q, want Completed done", tr.tools[0].status, tr.tools[0].output)
	}
}

// 流式增量：同一 StreamID 连续追加；换 ID（失败重试/新轮）丢弃半截文本；
// Commit 把全文并入 final 并清空预览。
func TestStreamingDeltaAndCommit(t *testing.T) {
	app, _ := newTestApp("chat")
	app.appendTurn("问题", chat.Waiting)
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTextDelta, StreamID: "s1", Text: "你好"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTextDelta, StreamID: "s1", Text: "，世界"})
	tr := app.chat.entries[0].turn
	if tr.stream != "你好，世界" {
		t.Fatalf("流式预览 = %q, want 你好，世界", tr.stream)
	}
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTextDelta, StreamID: "s2", Text: "重试"})
	if tr.stream != "重试" {
		t.Errorf("换 StreamID 后预览 = %q, want 重试（失败轮半截文本应丢弃）", tr.stream)
	}
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTextCommit, StreamID: "s2", Text: "最终回复"})
	if tr.final != "最终回复" || tr.stream != "" {
		t.Errorf("定稿 = final %q preview %q", tr.final, tr.stream)
	}
}

// 用户主动停止是中性状态：不是红色失败，且 TurnEnd 仍能正常收尾。
// 同时验证取消回合不会借用上一回合的助手文本。
func TestCancelIsNotFailure(t *testing.T) {
	app, _ := newTestApp("chat")
	app.appendTurn("问题", chat.Waiting)
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnStart, Text: "问题"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnCancel, Text: "回合已被用户中断"})
	tr := app.chat.entries[0].turn
	if tr.status != chat.Cancelled || tr.errText != "" || tr.stopNote == "" {
		t.Fatalf("取消状态 = %v err=%q note=%q", tr.status, tr.errText, tr.stopNote)
	}
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnEnd})
	if app.runningNow() || tr.status != chat.Cancelled || tr.final != "" {
		t.Errorf("收尾后 running=%v status=%v final=%q", app.runningNow(), tr.status, tr.final)
	}
	if app.chat.currentTurn != nil {
		t.Error("回合结束后应清空活跃引用")
	}
}

// 取消只认后端显式 EventTurnCancel：错误文本含 "context canceled" 也不能按取消渲染，
// 避免真实失败被误判为用户停止。
func TestCancelErrorTextIsNotTreatedAsCancel(t *testing.T) {
	app, _ := newTestApp("chat")
	app.appendTurn("问题", chat.Waiting)
	app.handleEvent(backend.AgentEvent{Kind: backend.EventError, Text: "abort: context canceled"})
	tr := app.chat.entries[0].turn
	if tr.status != chat.Failed {
		t.Fatalf("错误文本不应被猜测为取消，status = %v", tr.status)
	}
	if tr.errText == "" {
		t.Error("失败回合应保留错误文本")
	}
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnEnd})
	if app.runningNow() {
		t.Error("回合结束后不应仍在运行")
	}
}

// 中途报错后仍持有回合引用，TurnEnd 可以正常收尾。
func TestTurnEndAfterErrorFinalizes(t *testing.T) {
	app, _ := newTestApp("chat")
	app.appendTurn("问题", chat.Waiting)
	app.handleEvent(backend.AgentEvent{Kind: backend.EventError, Text: "LLM 错误"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnEnd})
	tr := app.chat.entries[0].turn
	if tr.status != chat.Failed || tr.errText != "LLM 错误" {
		t.Errorf("失败回合 = %v %q", tr.status, tr.errText)
	}
	if tr.final != "" {
		t.Errorf("失败回合不应借用上一回合回复，final=%q", tr.final)
	}
	if app.chat.currentTurn != nil || app.runningNow() {
		t.Error("回合结束后应清空引用与运行态")
	}
}

// 历史恢复保留 Result/Error：失败与取消按原状态还原。
func TestRestoreHistoryPreservesResult(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.history = []backend.TurnSummary{
		{Items: []backend.TurnItem{{Kind: backend.TurnItemKindUser, Text: "成功"}}, Final: "ok", Result: "done"},
		{Items: []backend.TurnItem{{Kind: backend.TurnItemKindUser, Text: "失败"}}, Result: "error", Error: "超时"},
		{Items: []backend.TurnItem{{Kind: backend.TurnItemKindUser, Text: "停止"}}, Result: "cancelled"},
		{Items: []backend.TurnItem{{Kind: backend.TurnItemKindUser, Text: "空回复"}}, Final: "", Result: "done"},
	}
	app.restoreHistory()
	if len(app.chat.entries) != 4 {
		t.Fatalf("恢复条目 = %d, want 4", len(app.chat.entries))
	}
	if app.chat.entries[0].turn.status != chat.Completed {
		t.Errorf("done 回合状态 = %v", app.chat.entries[0].turn.status)
	}
	failed := app.chat.entries[1].turn
	if failed.status != chat.Failed || failed.errText != "超时" {
		t.Errorf("error 回合 = %v %q", failed.status, failed.errText)
	}
	if app.chat.entries[2].turn.status != chat.Cancelled || app.chat.entries[2].turn.stopNote == "" {
		t.Errorf("cancelled 回合 = %+v", app.chat.entries[2].turn)
	}
	if got := app.chat.entries[3].turn.final; got != emptyTurnFinalText {
		t.Errorf("空回复完成回合恢复应补占位，got %q", got)
	}
	if app.chat.currentTurn != nil {
		t.Error("恢复历史不应留下活跃回合引用")
	}
}

// 历史恢复保留插话前的助手中间答复，与最终回复按时间线顺序展示。
func TestRestoreHistoryKeepsIntermediateAssistant(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.history = []backend.TurnSummary{{
		Items: []backend.TurnItem{
			{Kind: backend.TurnItemKindUser, Text: "原始问题"},
			{Kind: backend.TurnItemKindAssistant, Text: "第一段答复"},
			{Kind: backend.TurnItemKindUser, Text: "插话补充"},
		},
		Final:  "第二段最终回答",
		Result: "done",
	}}
	app.restoreHistory()
	if len(app.chat.entries) != 1 {
		t.Fatalf("恢复条目 = %d, want 1", len(app.chat.entries))
	}
	tr := app.chat.entries[0].turn
	if len(tr.items) != 3 || tr.items[1].kind != backend.TurnItemKindAssistant || tr.items[1].text != "第一段答复" {
		t.Fatalf("恢复时间线缺少助手中间答复: %+v", tr.items)
	}
	if tr.final != "第二段最终回答" {
		t.Errorf("恢复最终回复 = %q", tr.final)
	}
	tt := ui.NewTester(app.view, 900, 700)
	expectLabel(t, tt, "第一段答复", true)
	expectLabel(t, tt, "第二段最终回答", true)
}

// 切换会话后使用该会话独立视图，不串写旧会话对话流。
func TestSessionSyncFollowsBackend(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.sessions = []backend.SessionMeta{
		{ID: "s1", UpdatedAt: 2, WorkspaceID: "ws-1", WorkDir: "/work/default"},
		{ID: "s2", UpdatedAt: 1, WorkspaceID: "ws-1", WorkDir: "/work/default"},
	}
	app.refreshSessions()
	app.openSessionByID("s1")
	if app.session.sessionID != "s1" {
		t.Fatalf("sessionID = %q, want s1", app.session.sessionID)
	}
	app.appendTurn("旧会话消息", chat.Completed)
	app.openSessionByID("s2")
	if app.session.sessionID != "s2" {
		t.Errorf("sessionID = %q, want s2", app.session.sessionID)
	}
	if len(app.chat.entries) != 0 {
		t.Errorf("切换会话后应显示新会话对话流，仍有 %d 条旧记录", len(app.chat.entries))
	}
	app.openSessionByID("s1")
	if len(app.chat.entries) != 1 {
		t.Errorf("切回原会话应保留其对话流，got %d 条", len(app.chat.entries))
	}
}

// 危险操作确认：取消不执行、确认执行一次、重复结算为空操作。
func TestConfirmResolution(t *testing.T) {
	app, _ := newTestApp("chat")
	ran := 0
	app.askConfirm("删除", "不可撤销", "删除", func() { ran++ })
	app.resolveConfirm(false)
	if ran != 0 || app.confirm.pending != nil || app.confirm.open {
		t.Fatalf("取消后 ran=%d pending=%v open=%v", ran, app.confirm.pending, app.confirm.open)
	}
	app.askConfirm("删除", "不可撤销", "删除", func() { ran++ })
	app.resolveConfirm(true)
	app.resolveConfirm(true)
	if ran != 1 {
		t.Errorf("确认应只执行一次回调，ran=%d", ran)
	}
}

// 工具卡不会永久停在「运行中」：ToolEnd 带结果状态（权限拒绝/解析失败≠完成），
// TurnEnd 对后端漏发的事件做兜底收敛，工具卡保留 Status。
func TestToolEndStatusAndTurnEndFallback(t *testing.T) {
	app, _ := newTestApp("chat")
	tr := app.appendTurn("问题", chat.Running)
	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolStart, Tool: "bash", Detail: "rm -rf"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolEnd, Tool: "bash", Status: "denied", Text: "权限被拒绝"})
	if tr.tools[0].status != chat.Failed || tr.tools[0].output != "权限被拒绝" {
		t.Fatalf("拒绝的工具卡 = %v %q, want Failed", tr.tools[0].status, tr.tools[0].output)
	}
	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolStart, Tool: "read_file", Detail: "main.go"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnEnd})
	if tr.tools[1].status != chat.Cancelled {
		t.Errorf("漏发 ToolEnd 的工具卡 = %v, want Cancelled", tr.tools[1].status)
	}
}

// todo_write 一完成就刷新待办条，不等 2 秒轮询。
func TestTodoRefreshesOnToolEnd(t *testing.T) {
	app, fake := newTestApp("chat")
	app.appendTurn("问题", chat.Running)
	fake.todos = []backend.Todo{{Content: "整理代码", Status: "completed"}}
	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolEnd, Tool: "todo_write",
		Status: "completed", Text: "Updated 1 tasks"})
	if len(app.chat.todos) != 1 || app.chat.todos[0].Status != "completed" {
		t.Fatalf("待办未即时刷新 = %+v", app.chat.todos)
	}
}

// 压缩事件即时更新 UI 状态，不依赖 2 秒轮询。
func TestCompactImmediate(t *testing.T) {
	app, _ := newTestApp("chat")
	app.handleEvent(backend.AgentEvent{Kind: backend.EventCompactStart})
	if !app.chat.compactingNow {
		t.Error("压缩开始应即时置位")
	}
	app.handleEvent(backend.AgentEvent{Kind: backend.EventCompactEnd})
	if app.chat.compactingNow {
		t.Error("压缩结束应即时清位")
	}
}

// 输入区左下角确实渲染了模型选择器（Composer.Accessory 插槽）。
func TestComposerRendersModelPicker(t *testing.T) {
	app, _ := newTestApp("chat")
	tt := ui.NewTester(app.view, 900, 640)
	if !tt.HasText("模型：m1 · 默认") {
		t.Errorf("输入区左下角应有模型选择器，texts=%v", tt.Texts())
	}
}

// 真实点击链路：展开选择器 → 选另一个模型 → 后端与 UI 同步切换。
func TestModelPickerClickSwitches(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.cfg.Models = []backend.ModelEntry{{Name: "m1"}, {Name: "m2"}}
	app.syncConfigNow()
	tt := ui.NewTester(app.view, 900, 640)
	if err := tt.Click("模型：m1 · 默认"); err != nil {
		t.Fatalf("点击模型选择器: %v, texts=%v", err, tt.Texts())
	}
	if !app.model.modelPicker.Open {
		t.Fatal("选择器未展开")
	}
	if err := tt.Click("m2"); err != nil {
		t.Fatalf("选择 m2: %v, texts=%v", err, tt.Texts())
	}
	if fake.cfg.ActiveModel != "m2" || app.model.activeModel != "m2" {
		t.Errorf("点击选择未生效：backend=%q ui=%q", fake.cfg.ActiveModel, app.model.activeModel)
	}
}

// 重启/切换会话后工具步骤、系统提示行与计划快照都要还原。
func TestRestoreHistoryRestoresContext(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.history = []backend.TurnSummary{{
		Items: []backend.TurnItem{
			{Kind: backend.TurnItemKindUser, Text: "问题"},
			{Kind: backend.TurnItemKindNotice, Text: "上下文已压缩"},
			{Kind: backend.TurnItemKindTool, Step: &backend.TurnStep{Action: "read_file", Detail: "main.go", Output: "ok", Status: "completed"}},
		},
		Final:  "答案",
		Result: "done",
		Todos:  []backend.Todo{{Content: "整理代码", Status: "completed"}},
	}}
	app.restoreHistory()
	if len(app.chat.entries) != 1 || app.chat.entries[0].turn == nil {
		t.Fatalf("恢复的对话流 = %+v", app.chat.entries)
	}
	tr := app.chat.entries[0].turn
	if len(tr.items) != 3 || tr.items[0].kind != backend.TurnItemKindUser || tr.items[1].kind != backend.TurnItemKindNotice || tr.items[2].kind != backend.TurnItemKindTool {
		t.Fatalf("恢复的时间线顺序不符 = %+v", tr.items)
	}
	if len(tr.tools) != 1 || tr.tools[0].action != "read_file" || tr.tools[0].status != chat.Completed {
		t.Errorf("工具步骤未还原 = %+v", tr.tools)
	}
	if len(app.chat.todos) != 1 || app.chat.todos[0].Content != "整理代码" {
		t.Errorf("计划快照未还原 = %+v", app.chat.todos)
	}
}

// Submit 忙时不能静默吞掉输入。
func TestSubmitBusyShowsNotice(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.submitBusy = true
	app.draft = "你好"
	app.send()
	if app.notice.notice == "" || len(fake.submitted) != 0 || app.draft != "你好" {
		t.Errorf("忙时反馈异常 notice=%q submitted=%v draft=%q", app.notice.notice, fake.submitted, app.draft)
	}
}

// 权限确认结算：清理待决状态并把决策经 perm.result 回传回合 goroutine。
func TestResolvePermissionClearsPending(t *testing.T) {
	app, _ := newTestApp("chat")
	ch := make(chan backend.PermissionDecision, 1)
	app.permPending[app.session.sessionID] = &pendingPermission{
		req:    backend.PermissionRequest{Tool: "bash", Reason: "需要执行命令"},
		result: ch,
	}
	app.perm.open = true

	app.resolvePermission(backend.PermissionAllowOnce)
	if dec := <-ch; !dec.Allowed() {
		t.Fatalf("批准决策未回传回合 goroutine: %v", dec)
	}
	if app.permPending[app.session.sessionID] != nil || app.perm.open {
		t.Error("决策后应清理待决状态")
	}
}

// 提问结算：回传选中项并清理待决状态。
func TestResolveUserQuestionReturnsChoice(t *testing.T) {
	app, _ := newTestApp("chat")
	ch := make(chan backend.UserAnswer, 1)
	app.askPending[app.session.sessionID] = &pendingAsk{
		q:      backend.UserQuestion{Question: "选哪个？", Options: []string{"甲", "乙"}},
		result: ch,
	}
	app.askUser.open = true

	app.resolveUserQuestion(backend.UserAnswer{Choice: "乙"})
	ans := <-ch
	if ans.Cancelled || ans.Choice != "乙" {
		t.Fatalf("答复 = %+v, want 选择乙", ans)
	}
	if app.askPending[app.session.sessionID] != nil || app.askUser.open {
		t.Error("结算后应清理提问待决状态")
	}
}

// Stop / Shutdown：ctx 取消时撤回弹窗并按未作答结算，绝不悬挂回合 goroutine。
func TestAskUserQuestionCancelClearsPending(t *testing.T) {
	app, _ := newTestApp("chat")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	ans := app.askUserQuestion(ctx, backend.UserQuestion{Question: "选哪个？", Options: []string{"甲", "乙"}})
	if !ans.Cancelled {
		t.Fatalf("取消后应按未作答结算，got %+v", ans)
	}
	if app.askPending[app.session.sessionID] != nil || app.askUser.open {
		t.Error("取消后应撤回提问弹窗状态")
	}
}

// 弹窗按钮必须真的把选项回传给回合 goroutine（不是只画了个样子）。
func TestUserQuestionDialogButtonAnswers(t *testing.T) {
	app, _ := newTestApp("chat")
	ch := make(chan backend.UserAnswer, 1)
	app.askPending[app.session.sessionID] = &pendingAsk{
		q:      backend.UserQuestion{Question: "选哪个？", Options: []string{"甲", "乙"}},
		result: ch,
	}
	app.askUser.open = true

	tt := ui.NewTester(app.view, 800, 600)
	if err := tt.Click("乙"); err != nil {
		t.Fatalf("点击选项按钮: %v", err)
	}
	ans := <-ch
	if ans.Cancelled || ans.Choice != "乙" {
		t.Fatalf("按钮答复 = %+v, want 选择乙", ans)
	}
}

// 自由文本输入：空白输入被忽略，Enter 回传 Text 并清理待决状态。
func TestUserQuestionDialogFreeTextAnswers(t *testing.T) {
	app, _ := newTestApp("chat")
	ch := make(chan backend.UserAnswer, 1)
	app.askPending[app.session.sessionID] = &pendingAsk{
		q:      backend.UserQuestion{Question: "想吃什么？"},
		result: ch,
		focus:  1,
	}
	app.askUser.open = true

	tt := ui.NewTester(app.userQuestionDialog, 480, 320)
	tt.Frame()
	tt.Type("  ")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	select {
	case ans := <-ch:
		t.Fatalf("空白输入不应提交，got %+v", ans)
	default:
	}
	if app.askPending[app.session.sessionID] == nil {
		t.Fatal("空白输入后弹窗应保持待作答")
	}

	tt.Type("清淡点，别太辣")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()

	ans := <-ch
	if ans.Cancelled || ans.Text != "清淡点，别太辣" || ans.Choice != "" {
		t.Fatalf("自由文本答复 = %+v, want Text=清淡点，别太辣", ans)
	}
	if app.askPending[app.session.sessionID] != nil {
		t.Error("结算后应清理待决状态")
	}
}

// 回合进行中发送作为引导消息插入当前回合（steering），不另起回合。
func TestSendWhileRunningSteersCurrentTurn(t *testing.T) {
	app, fake := newTestApp("chat")
	tr := app.appendTurn("问题", chat.Running)
	app.draft = "新消息"
	app.send()
	if len(fake.submitted) != 0 {
		t.Errorf("运行中发送不应提交新回合，submitted=%v", fake.submitted)
	}
	if len(fake.steerCalls) != 1 || fake.steerCalls[0] != "新消息" {
		t.Errorf("Steer 调用 = %v, want [新消息]", fake.steerCalls)
	}
	if app.draft != "" {
		t.Errorf("插入成功后应清空草稿，got %q", app.draft)
	}
	if len(tr.queued) != 1 || tr.queued[0] != "新消息" || len(testUserTexts(tr)) != 1 {
		t.Errorf("运行中发送应先进入排队态: queued=%q items=%q", tr.queued, testUserTexts(tr))
	}
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnInput, Text: "新消息"})
	if len(tr.queued) != 0 || len(testUserTexts(tr)) != 2 || testUserTexts(tr)[0] != "问题" || testUserTexts(tr)[1] != "新消息" {
		t.Errorf("回合用户输入 = %q, want 问题与新消息分开记录", testUserTexts(tr))
	}
}

func TestComposerAttachmentIconsAndAttachmentOnlySend(t *testing.T) {
	app, fake := newTestApp("chat")
	tt := ui.NewTester(app.view, 900, 640)
	for _, label := range []string{"添加图片", "模型：m1 · 默认"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("composer accessory missing %q: %v", label, tt.Texts())
		}
	}
	app.pendingFiles = []string{"/tmp/example.png"}
	tt = ui.NewTester(app.view, 900, 640)
	if !tt.HasText("example.png") {
		t.Fatalf("pending attachment not rendered: %v", tt.Texts())
	}
	// 仅附件无文本时不再依赖零宽占位符让「发送」可用，而是显示明确的「发送图片」按钮。
	if err := tt.Click("发送图片"); err != nil {
		t.Fatalf("attachment-only send click: %v", err)
	}
	if len(fake.submitted) != 1 || !strings.Contains(fake.submitted[0], "example.png") {
		t.Fatalf("submitted = %v", fake.submitted)
	}
	if len(app.pendingFiles) != 0 || app.draft != "" {
		t.Fatalf("after send pending=%v draft=%q", app.pendingFiles, app.draft)
	}
	if len(app.chat.entries) != 1 || app.chat.entries[0].turn == nil ||
		len(testUserTexts(app.chat.entries[0].turn)) != 1 || testUserTexts(app.chat.entries[0].turn)[0] != "" ||
		len(app.chat.entries[0].turn.files) != 1 ||
		app.chat.entries[0].turn.files[0] != "/tmp/example.png" {
		t.Fatalf("纯图片回合 prompt 应为纯文本空串且 files 记录原始路径: %+v", app.chat.entries)
	}
}
