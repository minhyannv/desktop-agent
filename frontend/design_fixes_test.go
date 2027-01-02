package frontend

import (
	"strings"
	"testing"

	"desktop-agent/backend"
)

// 普通弹窗互斥：一个弹窗打开时不得再叠开设置/新建会话等另一层遮罩。
func TestOrdinaryDialogsAreMutuallyExclusive(t *testing.T) {
	app, _ := newTestApp("skills")
	app.openSkillEdit(true, "")
	if !app.skillEdit.open {
		t.Fatal("技能编辑弹窗应打开")
	}
	app.openSettings()
	if app.settings.open {
		t.Error("技能编辑弹窗打开时不应再打开设置")
	}
	if !strings.Contains(app.notice.notice, "请先关闭当前弹窗") {
		t.Errorf("拒绝打开设置应给出提示: %q", app.notice.notice)
	}
	app.newSessionAction()
	if !strings.Contains(app.notice.notice, "请先关闭当前弹窗") {
		t.Errorf("弹窗打开时新建会话也应被拦截: %q", app.notice.notice)
	}
	app.skillEdit.open = false
	app.openSettings()
	if !app.settings.open {
		t.Error("关闭其他弹窗后应可打开设置")
	}
}

// 重新打开设置时清理上次遗留的各面板保存回执。
func TestSettingsReopenClearsStaleStatuses(t *testing.T) {
	app, _ := newTestApp("settings")
	app.openSettings()
	_ = renderChatView(app, 1000, 760)
	app.settings.smtpStatus = "已保存邮件配置"
	app.settings.memStatus = "已保存（即时生效）"
	app.settings.open = false
	app.openSettings()
	_ = renderChatView(app, 1000, 760)
	if app.settings.smtpStatus != "" || app.settings.memStatus != "" {
		t.Errorf("重开设置应清理旧回执: smtp=%q mem=%q",
			app.settings.smtpStatus, app.settings.memStatus)
	}
}

// 用户命令是全局数据，每轮快照都会拉取并写入本地缓存。
func TestUserCommandsFetchedGlobally(t *testing.T) {
	app, fake := newTestApp("tools")
	fake.userCommandInfos = []backend.UserCommandInfo{{Name: "deploy"}}

	toolsSnap := app.fetchStateSnapshots("tools")
	if len(toolsSnap.userCommands) != 1 {
		t.Fatalf("工具页应拉取全局用户命令: commands=%d", len(toolsSnap.userCommands))
	}
	app.applyStateSnapshots(stateSnapshots{version: 1, userCommands: toolsSnap.userCommands})
	if len(app.snapshots.userCommands) != 1 {
		t.Errorf("快照应写入用户命令: commands=%v", app.snapshots.userCommands)
	}
}

// 切换会话时按会话保存/恢复未发送草稿与附件，避免文字留下而附件静默丢失。
func TestSessionDraftsPreservedPerSession(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.sessions = []backend.SessionMeta{{ID: "s1", WorkspaceID: "ws-1", WorkDir: "/work/default"}, {ID: "s2", WorkspaceID: "ws-1", WorkDir: "/work/default"}}
	app.refreshSessions()
	app.openSessionByID("s1")
	app.draft = "s1 草稿"
	app.pendingFiles = []string{"/tmp/s1.png"}

	app.openSessionByID("s2")
	if app.draft != "" || len(app.pendingFiles) != 0 {
		t.Errorf("切到新会话应显示其空草稿: draft=%q files=%v", app.draft, app.pendingFiles)
	}
	app.draft = "s2 草稿"
	app.openSessionByID("s1")
	if app.draft != "s1 草稿" || len(app.pendingFiles) != 1 || app.pendingFiles[0] != "/tmp/s1.png" {
		t.Errorf("切回 s1 应恢复草稿与附件: draft=%q files=%v", app.draft, app.pendingFiles)
	}
	app.openSessionByID("s2")
	if app.draft != "s2 草稿" || len(app.pendingFiles) != 0 {
		t.Errorf("切回 s2 应恢复其草稿: draft=%q files=%v", app.draft, app.pendingFiles)
	}
}

// 图片数量超限、非图片与模型能力不匹配都应给出明确提示；切换模型后重新校验。
func TestAttachmentValidationAndModelSwitchWarning(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.cfg.Models = []backend.ModelEntry{{Name: "m1", Vision: true}, {Name: "m2"}}
	fake.cfg.ActiveModel = "m1"
	app.syncConfigNow()

	parts := app.addPendingFiles([]string{"/tmp/notes.txt", "/tmp/clip.wav"})
	if len(app.pendingFiles) != 0 {
		t.Errorf("非图片应直接忽略: files=%v parts=%v", app.pendingFiles, parts)
	}
	for i := 0; i < maxPendingFiles+2; i++ {
		parts = app.addPendingFiles([]string{"/tmp/pic" + strings.Repeat("x", i+1) + ".png"})
	}
	if len(app.pendingFiles) != maxPendingFiles || !strings.Contains(strings.Join(parts, "；"), "最多") {
		t.Errorf("超出图片上限应截断并提示: files=%d parts=%v", len(app.pendingFiles), parts)
	}

	app.pendingFiles = []string{"/tmp/pic.png"}
	app.selectModel("m2")
	if app.notice.noticeOK || !strings.Contains(app.notice.notice, "未启用视觉输入") {
		t.Errorf("切到不支持视觉的模型应重新给出阻断提示: %q ok=%v", app.notice.notice, app.notice.noticeOK)
	}

	// 不支持视觉的模型直接拒绝添加图片，且发送时明确阻止而不是静默丢附件。
	app.pendingFiles = nil
	parts = app.addPendingFiles([]string{"/tmp/reject.png"})
	if len(app.pendingFiles) != 0 || len(parts) == 0 || !strings.Contains(parts[0], "无法添加图片") {
		t.Errorf("非视觉模型应拒绝添加图片: files=%v parts=%v", app.pendingFiles, parts)
	}
	app.pendingFiles = []string{"/tmp/keep.png"}
	app.draft = "看这张图"
	fake.submitted = nil
	app.send()
	if len(fake.submitted) != 0 || len(app.pendingFiles) != 1 || app.draft != "看这张图" {
		t.Errorf("非视觉模型发送图片应在提交前阻止并保留输入: submitted=%v files=%v draft=%q",
			fake.submitted, app.pendingFiles, app.draft)
	}
	if app.notice.noticeOK || !strings.Contains(app.notice.notice, "未启用视觉输入") {
		t.Errorf("发送被阻止应给出明确提示: %q ok=%v", app.notice.notice, app.notice.noticeOK)
	}
}

// 技能/命令编辑读取失败时禁用保存并可重开重试；命令保存失败保留对话框。
func TestSkillAndCommandEditLoadStates(t *testing.T) {
	app, fake := newTestApp("skills")
	app.openSkillEdit(false, "missing")
	if app.skillEdit.loading || !app.skillEdit.loadFailed || app.skillEdit.err == "" {
		t.Fatalf("技能读取失败状态不符: %+v", app.skillEdit)
	}
	app.saveSkill()
	if len(fake.skillCalls) != 0 {
		t.Errorf("技能读取失败不应保存: %v", fake.skillCalls)
	}
	fake.existingSkills = map[string]backend.Skill{"missing": {Content: "---\nname: missing\ndescription: d\n---\n\nb"}}
	app.openSkillEdit(false, "missing")
	if app.skillEdit.loadFailed || app.skillEdit.body == "" {
		t.Errorf("重开技能编辑应重新加载: %+v", app.skillEdit)
	}

	app.skillEdit.open = false
	app.commandEdit = skillEditState{}
	app.openCommandEdit(false, "missing")
	if app.commandEdit.loading || !app.commandEdit.loadFailed || app.commandEdit.err == "" {
		t.Fatalf("命令读取失败状态不符: %+v", app.commandEdit)
	}
	app.saveCommand()
	if len(fake.userCommandSaves) != 0 {
		t.Errorf("命令读取失败不应保存: %v", fake.userCommandSaves)
	}
	fake.userCommands = map[string]backend.UserCommand{"missing": {Name: "missing", Content: "---\nname: missing\n---\n\nbody"}}
	app.openCommandEdit(false, "missing")
	if app.commandEdit.loadFailed || app.commandEdit.body == "" {
		t.Errorf("重开命令编辑应重新加载: %+v", app.commandEdit)
	}
}

// MCP 开关请求进行中时，在途旧快照不得覆盖本地乐观值；开关完成后的旧快照也不得回写。
func TestMCPPendingToggleIgnoresStaleSnapshots(t *testing.T) {
	app, _ := newTestApp("tools")
	app.toolPanel.tab = "mcp"
	app.applyStateSnapshots(stateSnapshots{version: 1, mcps: []backend.MCPServerStatus{
		{Name: "srv", Enabled: true, Connected: false},
	}})
	p := app.toggles.mcpOn.ptr("srv", true)
	if p == nil || !*p {
		t.Fatalf("初始开关应为 true: %v", p)
	}
	// 本地乐观关闭，操作尚在进行中；旧快照（带其他字段变化）到达。
	*p = false
	app.toolPanel.runtime("srv").togglePending = true
	app.applyStateSnapshots(stateSnapshots{version: 2, mcps: []backend.MCPServerStatus{
		{Name: "srv", Enabled: true, Connected: true},
	}})
	if app.toggles.mcpOn.on["srv"] != p || *p {
		t.Errorf("进行中的开关值不应被快照覆盖: ptr=%v val=%v", app.toggles.mcpOn.on["srv"], *p)
	}

	// 请求完成：之后序号不足的快照不得把开关写回旧值；足够新的快照才采信后端值。
	app.toolPanel.runtime("srv").togglePending = false
	app.toolPanel.runtime("srv").watermark.settle(4)
	app.applyStateSnapshots(stateSnapshots{version: 3, mcps: []backend.MCPServerStatus{
		{Name: "srv", Enabled: true, Connected: false},
	}})
	if p2 := app.toggles.mcpOn.on["srv"]; p2 != p || *p2 {
		t.Errorf("旧快照不应覆盖已完成的开关状态: ptr=%v val=%v", p2, *p2)
	}
	app.applyStateSnapshots(stateSnapshots{version: 4, mcps: []backend.MCPServerStatus{
		{Name: "srv", Enabled: true, Connected: true},
	}})
	if p2 := app.toggles.mcpOn.on["srv"]; p2 == nil || !*p2 {
		t.Errorf("新快照应恢复后端开关值: %v", p2)
	}
}

// 单飞补拉：进行中又收到新请求时，完成后立即再拉一轮并清理标记。
func TestSnapshotRerunFlagConsumed(t *testing.T) {
	app, _ := newTestApp("chat")
	app.snapshotFetching.Store(true)
	app.snapshotRerun.Store(true)
	app.finishSnapshotFetch() // win=nil 时补拉请求静默跳过，但标志必须已消费
	if app.snapshotFetching.Load() || app.snapshotRerun.Load() {
		t.Errorf("补拉完成应清理标志: fetching=%v rerun=%v",
			app.snapshotFetching.Load(), app.snapshotRerun.Load())
	}
}

// 设置未保存修改保存后应清除 dirty 状态（关闭不再弹确认）。
func TestSettingsSaveClearsDirty(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg.Models = []backend.ModelEntry{{Name: "m1", BaseURL: "https://x", APIKey: "k"}}
	fake.cfg.ActiveModel = "m1"
	app.openSettings()
	_ = renderChatView(app, 1000, 760)
	app.settings.draft.models[0].name = "new-name"
	if !app.settingsDirty() {
		t.Fatal("修改模型后应报告未保存")
	}
	app.saveConfig()
	if !app.settings.statusOK {
		t.Fatalf("保存失败: %s", app.settings.status)
	}
	if app.settingsDirty() {
		t.Error("保存成功后不应再报告未保存修改")
	}
	// 非模型面板修改仍应被识别为未保存。
	origHooks := app.settings.hooksDraft
	app.settings.hooksDraft = append(append([]backend.ScriptHookConfig(nil), origHooks...), backend.ScriptHookConfig{Event: "PreToolUse", Command: "echo"})
	if !app.settingsDirty() {
		t.Error("仅修改 Hooks 草稿也应报告未保存")
	}
	app.settings.hooksDraft = origHooks
	if app.settingsDirty() {
		t.Error("恢复原值后不应报告未保存")
	}
}

func TestThemePreferenceInstantChange(t *testing.T) {
	app, _ := newTestApp("settings")
	app.openSettings()
	_ = renderChatView(app, 1000, 760)
	app.settings.themeDraft = "dark"
	app.applyThemeChange()
	if !app.settings.uiStatusOK || app.settings.baseline.theme != "dark" {
		t.Fatalf("主题应即时应用并更新基线: status=%q ok=%v baseline=%q", app.settings.uiStatus, app.settings.uiStatusOK, app.settings.baseline.theme)
	}
	if app.settingsDirty() {
		t.Error("已自动落盘的主题不应参与未保存脏拦截")
	}
}
