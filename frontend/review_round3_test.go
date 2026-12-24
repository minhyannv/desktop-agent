package frontend

import (
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components/chat"

	"desktop-agent/backend"
)

func renderChatView(app *chatApp, w, h int) *ui.Tester {
	return ui.NewTester(func(c *ui.Context) {
		c.SetTheme(contentTheme(c))
		app.view(c)
	}, w, h)
}

// 会话搜索在异步结果到达前必须显示「搜索中…」，不得显示上一次查询的旧命中或误报无匹配。
func TestSessionSearchShowsPendingState(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.sessions = []backend.SessionMeta{{ID: "s1", Title: "当前会话"}}
	app.session.sessions = fake.sessions
	app.session.sessionID = "s1"
	app.session.historyExpanded = true
	app.session.search = "关键词"
	app.session.searchQuery = "关键词"
	app.session.searchDone = false
	app.session.searchHits = []backend.SessionSearchHit{{SessionID: "s1", Title: "上次命中的旧标题", Field: "message", TurnIndex: -1}}

	tt := renderChatView(app, 900, 700)
	expectLabel(t, tt, "搜索中…", true)
	expectLabel(t, tt, "上次命中的旧标题", false)

	app.session.searchDone = true
	app.session.searchHits = []backend.SessionSearchHit{{SessionID: "s1", Title: "本次命中的新标题", Field: "message", TurnIndex: 0, Snippet: "片段"}}
	tt = renderChatView(app, 900, 700)
	expectLabel(t, tt, "本次命中的新标题", true)
	expectLabel(t, tt, "搜索中…", false)
}

// 输入框里有未发送附件时，点击重试不得把附件并入旧回合或静默覆盖。
func TestRetryDoesNotClobberPendingAttachments(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.history = []backend.TurnSummary{{Prompt: "原问题", Result: "error", Error: "失败"}}
	app.restoreHistory()
	app.pendingFiles = []string{"/tmp/unsent.png"}

	tt := renderChatView(app, 1000, 700)
	if err := tt.Click("重试"); err != nil {
		t.Fatalf("点击重试: %v", err)
	}
	if len(fake.submitted) != 0 {
		t.Errorf("有未发送附件时不应直接提交重试: %v", fake.submitted)
	}
	if len(app.pendingFiles) != 1 || app.pendingFiles[0] != "/tmp/unsent.png" {
		t.Errorf("未发送附件不应被覆盖: %v", app.pendingFiles)
	}
	if app.notice.noticeOK || !strings.Contains(app.notice.notice, "未发送内容") {
		t.Errorf("应提示输入框还有未发送内容: %q ok=%v", app.notice.notice, app.notice.noticeOK)
	}
}

// 有未发送附件时点击编辑同样不得清空附件或直接进入编辑态。
func TestEditTurnDoesNotClobberPendingAttachments(t *testing.T) {
	app, _ := newTestApp("chat")
	tr := app.appendTurn("历史问题", chat.Completed)
	tr.turnIndex = 0
	app.currentTurn = nil
	app.pendingFiles = []string{"/tmp/unsent.txt"}

	tt := renderChatView(app, 1000, 700)
	if err := tt.Click("编辑"); err != nil {
		t.Fatalf("点击编辑: %v", err)
	}
	if app.editingTurn != -1 {
		t.Errorf("有未发送附件时不应进入编辑态: editingTurn=%d", app.editingTurn)
	}
	if len(app.pendingFiles) != 1 || app.pendingFiles[0] != "/tmp/unsent.txt" {
		t.Errorf("未发送附件不应被清空: %v", app.pendingFiles)
	}
}

// 快速提问只提交自身文本，不得消费主窗口输入区尚未发送的附件。
func TestQuickAskPreservesPendingAttachments(t *testing.T) {
	app, fake := newTestApp("tools")
	app.pendingFiles = []string{"/tmp/main-window.png"}
	app.editingTurn = 0
	app.quick.draft = "快速问题"

	app.submitQuick()
	if len(fake.submitted) != 1 || fake.submitted[0] != "快速问题" {
		t.Fatalf("快速提问提交内容 = %v, want [快速问题]", fake.submitted)
	}
	if len(app.pendingFiles) != 1 || app.pendingFiles[0] != "/tmp/main-window.png" {
		t.Errorf("主窗口待发送附件不应被快速提问消费: %v", app.pendingFiles)
	}
	if app.editingTurn != -1 {
		t.Errorf("新回合提交后应退出编辑重发态: editingTurn=%d", app.editingTurn)
	}
	if app.entries[0].turn.prompt != "快速问题" {
		t.Errorf("回合气泡 = %q, want 快速问题", app.entries[0].turn.prompt)
	}
}

// 设置弹窗已打开时再次触发打开（Ctrl+, / 托盘）不应丢弃未保存草稿。
func TestOpenSettingsAgainKeepsUnsavedDrafts(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.cfg.Models = []backend.ModelEntry{{Name: "m1", BaseURL: "https://x", APIKey: "k"}}
	fake.cfg.ActiveModel = "m1"
	app.openSettings()
	_ = renderChatView(app, 900, 700) // 首次渲染初始化设置草稿
	if len(app.settings.draft.models) != 1 {
		t.Fatalf("模型草稿未初始化: %+v", app.settings.draft.models)
	}
	app.settings.draft.models[0].name = "未保存的模型名"
	app.openSettings()
	if got := app.settings.draft.models[0].name; got != "未保存的模型名" {
		t.Errorf("重复打开设置丢弃了未保存草稿: %q", got)
	}
}

// 导入备份后的配置重建会清空旧回执，成功提示必须在重建之后写回并保持可见。
func TestBackupImportKeepsSuccessStatus(t *testing.T) {
	app, fake := newTestApp("settings")
	app.openSettings()
	app.settings.tab = 4
	_ = renderChatView(app, 1000, 760)
	fake.cfg.Models = []backend.ModelEntry{{Name: "imported", BaseURL: "https://imported", APIKey: "ik"}}
	fake.cfg.ActiveModel = "imported"

	app.afterBackupImported()
	if !app.settings.backupStatusOK || !strings.Contains(app.settings.backupStatus, "备份已导入") {
		t.Fatalf("导入回执 = %q ok=%v", app.settings.backupStatus, app.settings.backupStatusOK)
	}
	if len(app.settings.draft.models) != 1 || app.settings.draft.models[0].name != "imported" {
		t.Errorf("导入后模型草稿应重建为备份配置: %+v", app.settings.draft.models)
	}
	tt := renderChatView(app, 1000, 760)
	expectLabel(t, tt, "备份已导入", true)
}

// 读取插件配置失败时展示错误且禁止保存，不得把空表单写回后端覆盖原配置。
func TestPluginConfigLoadFailureBlocksSave(t *testing.T) {
	app, fake := newTestApp("plugins")
	fake.pluginConfigErr = errors.New("插件不存在")
	app.openPluginConfig("missing")
	if app.pluginConfig.loading || !app.pluginConfig.loadFailed || app.pluginConfig.err == "" {
		t.Fatalf("读取失败状态不符: %+v", app.pluginConfig)
	}
	app.savePluginConfig()
	if len(fake.pluginConfigSet) != 0 {
		t.Errorf("读取失败时不应保存空配置: %+v", fake.pluginConfigSet)
	}
}

// 编辑记忆时先展示标题并加载正文；加载失败给出原地错误且禁止保存为空正文。
func TestMemoryEditLoadStates(t *testing.T) {
	app, fake := newTestApp("memory")
	fake.memoryEntries = map[string]backend.MemoryEntry{
		"偏好": {Title: "偏好", Body: "回答使用简体中文"},
	}
	app.openMemEdit(false, "偏好")
	if app.memEdit.loading || app.memEdit.loadFailed {
		t.Fatalf("加载完成后状态不符: %+v", app.memEdit)
	}
	if app.memEdit.title != "偏好" || app.memEdit.body != "回答使用简体中文" {
		t.Errorf("编辑草稿未回填: %+v", app.memEdit)
	}

	// 读取不存在的记忆：展示错误并禁止保存，避免用空正文覆盖/创建。
	app.memEdit = memEditState{}
	app.openMemEdit(false, "已删除")
	if !app.memEdit.open || app.memEdit.loading || !app.memEdit.loadFailed || app.memEdit.err == "" {
		t.Fatalf("读取失败状态不符: %+v", app.memEdit)
	}
	app.saveMemory()
	if len(fake.memoryWrites) != 0 {
		t.Errorf("读取失败时不应保存: %+v", fake.memoryWrites)
	}
	tt := renderChatView(app, 1000, 700)
	expectLabel(t, tt, "读取记忆失败：记忆不存在或无法读取", true)

	// 重新打开同一标题应重试加载，而不是复用失败态。
	fake.memoryEntries["已删除"] = backend.MemoryEntry{Title: "已删除", Body: "新内容"}
	app.openMemEdit(false, "已删除")
	if app.memEdit.loadFailed || app.memEdit.body != "新内容" {
		t.Errorf("重试打开应重新加载: %+v", app.memEdit)
	}
}
