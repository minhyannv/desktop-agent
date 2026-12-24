package frontend

import (
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components/chat"

	"desktop-agent/backend"
)

// 分支失败只在主线程提示错误，不得再报「已创建分支会话」。
func TestBranchFromTurnFailureOnlyReportsError(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.history = []backend.TurnSummary{{Prompt: "问题", Final: "答复", Result: "done"}}
	app.restoreHistory()
	fake.branchErr = errors.New("会话锁定")

	app.branchFromTurn(0)
	if app.notice.noticeOK || !strings.Contains(app.notice.notice, "创建分支失败：会话锁定") {
		t.Fatalf("失败提示 = %q ok=%v", app.notice.notice, app.notice.noticeOK)
	}
	if strings.Contains(app.notice.notice, "已创建分支会话") {
		t.Errorf("失败不应出现成功提示: %q", app.notice.notice)
	}
}

// 本进程内带附件的失败回合重试时恢复附件，不把展示用标记当正文发给模型。
func TestRetryRestoresPendingFiles(t *testing.T) {
	app, fake := newTestApp("chat")
	app.draft = "分析附件"
	app.pendingFiles = []string{"/tmp/notes.txt"}
	app.send()
	if len(fake.submitted) != 1 {
		t.Fatalf("首次提交次数 = %d", len(fake.submitted))
	}
	tr := app.entries[0].turn
	app.currentTurn = nil
	tr.status = chat.Failed
	tr.errText = "网络错误"

	tt := ui.NewTester(app.view, 1000, 700)
	if err := tt.Click("重试"); err != nil {
		t.Fatalf("点击重试: %v", err)
	}
	if len(fake.submitted) != 2 {
		t.Fatalf("重试提交次数 = %d, want 2: %v", len(fake.submitted), fake.submitted)
	}
	if got := fake.submitted[1]; got != "分析附件 [files:/tmp/notes.txt]" {
		t.Errorf("重试提交 = %q, want 附件一并恢复", got)
	}
	if strings.Contains(fake.submitted[1], "[附件:") {
		t.Errorf("展示用附件标记不应作为正文发送: %q", fake.submitted[1])
	}
}

// 历史恢复的回合只有附件标记、没有附件路径：重试只填回原始文本并提示重新添加附件。
func TestRetryRestoredAttachmentMarkerFillsTextWithoutSending(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.history = []backend.TurnSummary{{
		Prompt: "分析附件\n[附件: notes.txt]", Final: "", Result: "error", Error: "网络错误",
	}}
	app.restoreHistory()

	tt := ui.NewTester(app.view, 1000, 700)
	if err := tt.Click("重试"); err != nil {
		t.Fatalf("点击重试: %v", err)
	}
	if len(fake.submitted) != 0 {
		t.Errorf("缺附件路径时不应自动发送: %v", fake.submitted)
	}
	if app.draft != "分析附件" {
		t.Errorf("草稿应填回原始文本（不含标记），got %q", app.draft)
	}
	if app.notice.noticeOK || !strings.Contains(app.notice.notice, "重新添加附件") {
		t.Errorf("应提示重新添加附件: %q ok=%v", app.notice.notice, app.notice.noticeOK)
	}
}

// 输入框已有未发送草稿时，重试不得静默覆盖。
func TestRetryDoesNotClobberExistingDraft(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.history = []backend.TurnSummary{{Prompt: "原问题", Result: "error", Error: "失败"}}
	app.restoreHistory()
	app.draft = "正在写的草稿"

	tt := ui.NewTester(app.view, 1000, 700)
	if err := tt.Click("重试"); err != nil {
		t.Fatalf("点击重试: %v", err)
	}
	if app.draft != "正在写的草稿" || len(fake.submitted) != 0 {
		t.Errorf("不应覆盖草稿或提交: draft=%q submitted=%v", app.draft, fake.submitted)
	}
	if app.notice.noticeOK || !strings.Contains(app.notice.notice, "未发送内容") {
		t.Errorf("应提示输入框有未发送内容: %q ok=%v", app.notice.notice, app.notice.noticeOK)
	}
}

// MCP 开关异步提交失败时回滚开关并提示原因。
func TestMCPToggleFailureRollsBackAndNotice(t *testing.T) {
	app, fake := newTestApp("tools")
	app.toolPanel.tab = "mcp"
	app.applyStateSnapshots(stateSnapshots{seq: 1, mcps: []backend.MCPServerStatus{{Name: "srv", Enabled: true}}})
	p := app.toggles.mcpOn.ptr("srv", false)
	if p == nil || !*p {
		t.Fatalf("初始开关应为 true: %v", p)
	}
	*p = false
	fake.mcpToggleErr = errors.New("磁盘只读")
	changed, err := app.toggles.mcpOn.commit("srv", func(on bool) error {
		app.toggleMCPServerAsync("srv", on)
		return nil
	})
	if !changed || err != nil {
		t.Fatalf("异步提交应返回 changed=true,err=nil: changed=%v err=%v", changed, err)
	}
	if len(fake.mcpToggles) != 1 || fake.mcpToggles[0] != (fakeMCPToggle{name: "srv", enabled: false}) {
		t.Errorf("SetMCPServerEnabled 调用 = %+v", fake.mcpToggles)
	}
	if !*p || !app.toggles.mcpOn.sent["srv"] {
		t.Errorf("失败后开关应回滚为 true: ptr=%v sent=%v", *p, app.toggles.mcpOn.sent["srv"])
	}
	if app.notice.noticeOK || !strings.Contains(app.notice.notice, "MCP 开关保存失败：磁盘只读") {
		t.Errorf("失败回执不符: ok=%v notice=%q", app.notice.noticeOK, app.notice.notice)
	}
}

// MCP 开关禁用成功：失效在途连接并清理连接中状态。
func TestMCPToggleDisableSuccessInvalidatesConnect(t *testing.T) {
	app, fake := newTestApp("tools")
	app.toolPanel.tab = "mcp"
	app.applyStateSnapshots(stateSnapshots{seq: 1, mcps: []backend.MCPServerStatus{{Name: "srv", Enabled: true}}})
	app.toolPanel.runtime("srv").connecting = true
	p := app.toggles.mcpOn.ptr("srv", false)
	*p = false
	changed, err := app.toggles.mcpOn.commit("srv", func(on bool) error {
		app.toggleMCPServerAsync("srv", on)
		return nil
	})
	if !changed || err != nil {
		t.Fatalf("commit: changed=%v err=%v", changed, err)
	}
	if *p || app.toggles.mcpOn.sent["srv"] {
		t.Errorf("开关应落为 false: ptr=%v sent=%v", *p, app.toggles.mcpOn.sent["srv"])
	}
	if app.toolPanel.mcpConnecting("srv") {
		t.Error("禁用成功后应清理连接中状态")
	}
	if len(fake.mcpToggles) != 1 || fake.mcpToggles[0].enabled {
		t.Errorf("调用记录 = %+v", fake.mcpToggles)
	}
}

// MCP 删除失败提示错误且保留编辑态；成功后清理编辑态并失效连接代际。
func TestMCPDeleteAsyncErrorAndSuccess(t *testing.T) {
	app, fake := newTestApp("tools")
	app.toolPanel.tab = "mcp"
	app.toolPanel.editing = "srv"
	fake.mcpRemoveErr = errors.New("写盘失败")

	app.deleteMCPServerAsync("srv")
	if len(fake.mcpRemoved) != 1 || fake.mcpRemoved[0] != "srv" {
		t.Fatalf("RemoveMCPServer 调用 = %v", fake.mcpRemoved)
	}
	if app.notice.noticeOK || !strings.Contains(app.notice.notice, "删除失败：写盘失败") {
		t.Errorf("失败回执 = %q ok=%v", app.notice.notice, app.notice.noticeOK)
	}
	if app.toolPanel.editing != "srv" {
		t.Error("删除失败不应清空编辑态")
	}

	fake.mcpRemoveErr = nil
	app.notice = noticeState{}
	app.deleteMCPServerAsync("srv")
	if app.toolPanel.editing != "" {
		t.Errorf("删除成功后应收起编辑态: %q", app.toolPanel.editing)
	}
	if app.notice.notice != "" {
		t.Errorf("成功不应报错误提示: %q", app.notice.notice)
	}
}

// 搜索命中返回但列表快照尚未到达时，应展示命中而不是误显「暂无记忆」。
func TestMemorySearchEmptySnapshotShowsHits(t *testing.T) {
	app, fake := newTestApp("memory")
	fake.memorySearchHits = []backend.MemorySummary{{Title: "命中", Preview: "正文"}}
	app.lists.memSearch = "关键词"
	app.ensureMemorySearch("关键词")

	tt := ui.NewTester(app.view, 1000, 700)
	expectLabel(t, tt, "命中", true)
	expectLabel(t, tt, "暂无记忆", false)
	expectLabel(t, tt, "1 条匹配", true)
}

// 搜索无匹配时展示「没有匹配的记忆」而不是「暂无记忆」。
func TestMemorySearchNoMatchShowsNoMatchState(t *testing.T) {
	app, _ := newTestApp("memory")
	app.lists.memSearch = "不存在"
	app.ensureMemorySearch("不存在")

	tt := ui.NewTester(app.view, 1000, 700)
	expectLabel(t, tt, "没有匹配的记忆", true)
	expectLabel(t, tt, "暂无记忆", false)
}

// 未启用音频输入的模型添加音频附件时给出降级警告。
func TestWarnAttachmentAudioUnsupported(t *testing.T) {
	app, _ := newTestApp("chat")
	app.model.models = []backend.ModelEntry{{Name: "m1"}}
	app.model.activeModel = "m1"
	app.pendingFiles = []string{"/tmp/clip.wav"}
	app.warnAttachmentSupport()
	if app.notice.noticeOK || !strings.Contains(app.notice.notice, "未启用音频输入") {
		t.Errorf("音频能力警告 = %q ok=%v", app.notice.notice, app.notice.noticeOK)
	}

	app.notice = noticeState{}
	app.model.models = []backend.ModelEntry{{Name: "m1", Audio: true}}
	app.warnAttachmentSupport()
	if app.notice.notice != "" {
		t.Errorf("已启用音频输入不应警告: %q", app.notice.notice)
	}
}

// 模型草稿的音频能力开关保存到 ModelEntry，并参与变更比较。
func TestModelRowAudioCapabilityRoundTrip(t *testing.T) {
	row := modelDraftRow{
		name: "m", baseURL: "https://example.com/v1", apiKey: "k",
		audio: true, supportsTools: true, streamEnabled: true,
	}
	entry, reason := buildModelEntryFromRow(row)
	if reason != "" {
		t.Fatalf("buildModelEntryFromRow: %s", reason)
	}
	if !entry.Audio {
		t.Fatal("音频能力应写入 ModelEntry")
	}
	row.audio = false
	entry2, reason := buildModelEntryFromRow(row)
	if reason != "" {
		t.Fatalf("buildModelEntryFromRow: %s", reason)
	}
	if sameModelEntry(entry, entry2) {
		t.Error("音频能力差异应使模型条目比较不相等")
	}
}

// 记忆开关写盘失败时提示本次运行内已生效，并同步设置页缓存。
func TestSettingsMemorySaveFailureNotesRuntimeEffect(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg.MemoryEnabled = true
	fake.memSetErr = errors.New("磁盘只读")
	app.settings.cfg = &backend.ConfigInfo{MemoryEnabled: true}
	app.settings.memEnabledDraft = false

	app.saveMemoryEnabled()
	if app.settings.memStatusOK || !strings.Contains(app.settings.memStatus, "保存失败") ||
		!strings.Contains(app.settings.memStatus, "本次运行内已生效") {
		t.Errorf("失败回执 = %q ok=%v", app.settings.memStatus, app.settings.memStatusOK)
	}
	if app.settings.cfg.MemoryEnabled || fake.cfg.MemoryEnabled {
		t.Error("写盘失败后本次运行内的开关状态仍应同步为关闭")
	}
}
