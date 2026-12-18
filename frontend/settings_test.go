package frontend

import (
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"desktop-agent/backend"
)

// 设置保存有回执：模型列表提交成功，选择器即时同步；写盘失败时明确报失败。
func TestSaveConfigReportsResult(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg = backend.ConfigInfo{
		Models:      []backend.ModelEntry{{Name: "old", BaseURL: "https://old", APIKey: "sk-old"}},
		ActiveModel: "old",
	}
	app.initCfgDraft(fake.cfg)
	app.settings.draft = cfgDraft{
		models: []modelDraftRow{
			{name: "new", baseURL: "https://new", apiKey: "sk-new", current: true},
			{name: "second", baseURL: "https://alt", apiKey: "sk-alt"},
		},
	}
	app.saveConfig()
	if !app.settings.statusOK || app.settings.status == "" {
		t.Errorf("成功保存应有正向回执，status=%q ok=%v", app.settings.status, app.settings.statusOK)
	}
	if len(fake.cfg.Models) != 2 || fake.cfg.Models[0].Name != "new" ||
		fake.cfg.Models[0].BaseURL != "https://new" || fake.cfg.Models[0].APIKey != "sk-new" ||
		fake.cfg.ActiveModel != "new" {
		t.Errorf("配置未生效 = %+v", fake.cfg)
	}
	// 保存后只重建「模型」面板草稿，loaded 保持 true，其它面板未保存的编辑保留。
	if !app.settings.loaded {
		t.Error("保存后应保持其它面板草稿，不做全量重建")
	}
	if len(app.settings.draft.models) != 2 || app.settings.draft.models[0].name != "new" {
		t.Errorf("模型面板应按落盘值回显: %+v", app.settings.draft.models)
	}
	if app.model.activeModel != "new" || len(app.model.models) != 2 {
		t.Errorf("保存后选择器应即时同步，models=%+v active=%q", app.model.models, app.model.activeModel)
	}

	// 模拟写盘失败：内存不变并明确报失败。
	fake.cfgReadOnly = true
	app.settings.loaded = true
	app.settings.draft = cfgDraft{
		models: []modelDraftRow{{name: "another", baseURL: "https://another", apiKey: "sk-a", current: true}},
	}
	app.saveConfig()
	if app.settings.statusOK || app.settings.status == "" {
		t.Errorf("写盘未生效应报失败，status=%q ok=%v", app.settings.status, app.settings.statusOK)
	}
	if fake.cfg.Models[0].Name != "new" {
		t.Errorf("写盘失败不应改动已保存配置，= %+v", fake.cfg.Models)
	}
}

// 非法模型草稿必须在本地拦下，后端不被调用。
func TestSaveConfigRejectsInvalidModels(t *testing.T) {
	app, fake := newTestApp("settings")
	app.initCfgDraft(fake.cfg)
	for _, rows := range [][]modelDraftRow{
		{},                            // 空列表
		{{name: "  ", current: true}}, // 空名称
		{{name: "dup", current: true}, {name: "dup"}},           // 重名
		{{name: "a"}, {name: "b"}},                              // 未指定当前
		{{name: "no-addr", current: true}},                      // 缺 API 地址
		{{name: "no-key", baseURL: "https://x", current: true}}, // 缺 API Key
	} {
		app.settings.draft = cfgDraft{models: rows}
		app.saveConfig()
		if app.settings.statusOK {
			t.Errorf("非法草稿应报失败：%+v", rows)
		}
	}
	if got := fake.cfg.Models; len(got) != 1 || got[0].Name != "m1" {
		t.Errorf("校验失败不应写入后端配置，= %+v", got)
	}
}

// 模型写盘固定失败时立即报失败，不产生「成功」回执。
func TestSaveConfigEarlyReturnOnModelError(t *testing.T) {
	app, fake := newTestApp("settings")
	app.initCfgDraft(fake.cfg)
	fake.saveModelsErr = errors.New("磁盘已满")
	app.settings.draft = cfgDraft{
		models: []modelDraftRow{{name: "new", baseURL: "https://new", apiKey: "sk-new", current: true}},
	}
	app.saveConfig()
	if app.settings.statusOK {
		t.Error("模型写盘失败应报失败")
	}
	if got := fake.cfg.Models; len(got) != 1 || got[0].Name != "m1" {
		t.Errorf("写盘失败不应改动现有配置，= %+v", got)
	}
}

func TestExportLogsShowsError(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.exportErr = errors.New("磁盘已满")
	app.openSettings()
	app.settings.tab = 4
	app.exportLogs()
	if app.settings.diagErr == "" || !strings.Contains(app.settings.diagErr, "磁盘已满") {
		t.Fatalf("导出失败原因未记录：%q", app.settings.diagErr)
	}
	if app.settings.diagPath != "" {
		t.Errorf("失败时不应保留旧路径：%q", app.settings.diagPath)
	}
	if app.notice.noticeOK || !strings.Contains(app.notice.notice, "导出日志失败") {
		t.Errorf("失败应有全局提示：%q ok=%v", app.notice.notice, app.notice.noticeOK)
	}
	tt := ui.NewTester(app.view, 900, 700)
	expectLabel(t, tt, "导出失败：磁盘已满", true)

	fake.exportErr = nil
	app.exportLogs()
	if app.settings.diagPath != "logs.zip" || app.settings.diagErr != "" {
		t.Errorf("重试成功后应展示路径并清除错误：path=%q err=%q", app.settings.diagPath, app.settings.diagErr)
	}
	tt = ui.NewTester(app.view, 900, 700)
	expectLabel(t, tt, "已导出：logs.zip", true)
	expectLabel(t, tt, "导出失败：磁盘已满", false)
}

// 模型草稿增删与「当前」标记：删掉当前行后应自动把标记移到第一行。
func TestModelDraftEditing(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg.Models = []backend.ModelEntry{{Name: "a"}, {Name: "b"}}
	fake.cfg.ActiveModel = "b"
	app.initCfgDraft(fake.cfg)
	if got := app.currentDraftName(); got != "b" {
		t.Fatalf("初始化应选中 b，got %q", got)
	}
	app.addModelRow()
	app.settings.draft.models[2].name = "c"
	app.setCurrentRow(2)
	if got := app.currentDraftName(); got != "c" {
		t.Errorf("设为当前后应选中 c，got %q", got)
	}
	app.removeModelRow(2)
	if got := app.currentDraftName(); got != "a" {
		t.Errorf("删掉当前行后应回退到第一行，got %q", got)
	}
	if len(app.settings.draft.models) != 2 {
		t.Errorf("删除后行数 = %d", len(app.settings.draft.models))
	}
}

// 设置页渲染多模型列表，且「添加模型」按钮可用（不触碰切片遍历中的增删）。
func TestSettingsRendersModelList(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.cfg.Models = []backend.ModelEntry{{Name: "m1"}, {Name: "m2", BaseURL: "https://alt"}}
	fake.cfg.ActiveModel = "m1"
	app.openSettings() // 设置是模态弹窗：先打开，默认「常规」分类展示模型列表
	tt := ui.NewTester(app.view, 900, 640)
	if !tt.HasText("模型（2）") {
		t.Errorf("设置页应展示模型数量，texts=%v", tt.Texts())
	}
	if err := tt.Click("+ 添加模型"); err != nil {
		t.Fatalf("点击添加模型: %v, texts=%v", err, tt.Texts())
	}
	if len(app.settings.draft.models) != 3 {
		t.Errorf("添加模型后草稿行数 = %d", len(app.settings.draft.models))
	}
}

// 审批模式下拉：用户改选即提交后端并给出成功回执；
// 提交失败时下拉拨回已提交值，界面不停留在未生效的选项上。
func TestPermissionSelectCommit(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.perm = backend.PermissionSettings{
		Default:          backend.PermissionModeAsk,
		OutsideWorkspace: backend.PermissionModeAsk,
		Tools:            map[string]string{},
		ToolNames:        []string{"bash"},
	}
	app.settings.permSel.replace(permSelectValues(fake.perm))

	// 未变化的下拉不提交。
	app.commitPermission("bash")
	if len(fake.permCalls) != 0 {
		t.Fatalf("未变化不应提交，got %v", fake.permCalls)
	}

	// 工具改选「无需审批」：提交 target=工具名。
	*app.settings.permSel.ptr("bash", "") = backend.PermissionModeAllow
	app.commitPermission("bash")
	if len(fake.permCalls) != 1 || fake.permCalls[0] != [2]string{"bash", backend.PermissionModeAllow} {
		t.Fatalf("应提交 bash=allow，got %v", fake.permCalls)
	}
	if !app.settings.permStatusOK || app.settings.permStatus == "" {
		t.Errorf("保存成功应有回执: %q ok=%v", app.settings.permStatus, app.settings.permStatusOK)
	}

	// 工具改回「跟随默认」：提交空 mode。
	*app.settings.permSel.ptr("bash", "") = ""
	app.commitPermission("bash")
	if last := fake.permCalls[len(fake.permCalls)-1]; last != [2]string{"bash", ""} {
		t.Fatalf("跟随默认应提交空 mode，got %v", last)
	}

	// 写盘失败：回执为失败，下拉拨回已提交值。
	fake.permErr = errors.New("写盘失败：配置文件只读")
	defPtr := app.settings.permSel.ptr(backend.PermissionTargetDefault, backend.PermissionModeAsk)
	*defPtr = backend.PermissionModeAllow
	app.commitPermission(backend.PermissionTargetDefault)
	if app.settings.permStatusOK || !strings.Contains(app.settings.permStatus, "保存失败") {
		t.Errorf("保存失败应有失败回执: %q ok=%v", app.settings.permStatus, app.settings.permStatusOK)
	}
	if *defPtr != backend.PermissionModeAsk {
		t.Errorf("失败后下拉应拨回已提交值，got %q", *defPtr)
	}
}

// SMTP 设置保存：端口校验、字段落盘、回执与测试发信。
func TestSMTPSettings(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg = backend.ConfigInfo{Models: []backend.ModelEntry{{Name: "m"}}, ActiveModel: "m"}
	app.initCfgDraft(fake.cfg)

	app.settings.smtpDraft = backend.SMTPConfig{Enabled: true, Host: "smtp.test", User: "u@test.com", Password: "pw"}
	app.settings.smtpPortDraft = "587"
	app.saveSMTP()
	if !app.settings.smtpStatusOK || app.settings.smtpStatus == "" {
		t.Errorf("保存应有成功回执，status=%q ok=%v", app.settings.smtpStatus, app.settings.smtpStatusOK)
	}
	if len(fake.smtpSet) != 1 || fake.smtpSet[0].Port != 587 || fake.smtpSet[0].Host != "smtp.test" {
		t.Errorf("SMTP 未正确下发: %+v", fake.smtpSet)
	}

	// 非法端口就地报错并阻止保存。
	app.settings.smtpPortDraft = "not-a-port"
	app.saveSMTP()
	if app.settings.smtpStatusOK || len(fake.smtpSet) != 1 {
		t.Errorf("非法端口应报错且不落盘: status=%q set=%d", app.settings.smtpStatus, len(fake.smtpSet))
	}
	// 越界端口同样拦下：超出 1-65535 的数字必须被指出。
	app.settings.smtpPortDraft = "65536"
	app.saveSMTP()
	if app.settings.smtpStatusOK || len(fake.smtpSet) != 1 {
		t.Errorf("越界端口应报错且不落盘: status=%q set=%d", app.settings.smtpStatus, len(fake.smtpSet))
	}
	// 空端口 = 默认 465（隐式 TLS）。
	app.settings.smtpPortDraft = ""
	app.saveSMTP()
	if !app.settings.smtpStatusOK || len(fake.smtpSet) != 2 || fake.smtpSet[1].Port != 465 {
		t.Errorf("空端口应按默认 465 保存: %+v", fake.smtpSet)
	}

	// 测试发信：空收件人与非法端口本地拦截；失败/成功回执。
	app.settings.smtpTestTo = ""
	app.testSMTP()
	if app.settings.smtpStatusOK || fake.smtpTestCalls != 0 {
		t.Errorf("空收件人应本地拦截: status=%q calls=%d", app.settings.smtpStatus, fake.smtpTestCalls)
	}
	app.settings.smtpTestTo = "me@example.com"
	app.settings.smtpPortDraft = "99999"
	app.testSMTP()
	if app.settings.smtpStatusOK || fake.smtpTestCalls != 0 {
		t.Errorf("非法端口应本地拦截测试发信: status=%q calls=%d", app.settings.smtpStatus, fake.smtpTestCalls)
	}
	app.settings.smtpPortDraft = "465"
	app.testSMTP()
	if !app.settings.smtpStatusOK || fake.smtpTestCalls != 1 {
		t.Errorf("测试发信应成功: status=%q calls=%d", app.settings.smtpStatus, fake.smtpTestCalls)
	}
	fake.smtpTestErr = errors.New("连接超时")
	app.testSMTP()
	if app.settings.smtpStatusOK || fake.smtpTestCalls != 2 {
		t.Errorf("发信失败应有失败回执: status=%q calls=%d", app.settings.smtpStatus, fake.smtpTestCalls)
	}
}

// 启用邮件发送但缺必填项时保存被本地拦截，不落到后端。
func TestSMTPSaveValidation(t *testing.T) {
	app, fake := newTestApp("settings")
	app.settings.smtpDraft = backend.SMTPConfig{Enabled: true, Host: "", User: "", Password: ""}
	app.settings.smtpPortDraft = "465"
	app.saveSMTP()
	if app.settings.smtpStatusOK || len(fake.smtpSet) != 0 {
		t.Errorf("缺必填项应被拦截: status=%q set=%d", app.settings.smtpStatus, len(fake.smtpSet))
	}
}

// 联网搜索设置保存：结果数校验、字段落盘、回读回执与写盘失败。
func TestWebSearchSettings(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg = backend.ConfigInfo{
		Models:      []backend.ModelEntry{{Name: "m"}},
		ActiveModel: "m",
		WebSearch:   backend.WebSearchConfig{Provider: "duckduckgo", MaxResults: 5},
	}
	app.initCfgDraft(fake.cfg)
	if app.settings.webSearchDraft.Provider != "duckduckgo" || app.settings.webSearchResultsDraft != "5" {
		t.Errorf("草稿未从配置回填: %+v %q", app.settings.webSearchDraft, app.settings.webSearchResultsDraft)
	}

	// 正常保存：provider + Key + 结果数落到后端并回读成功。
	app.settings.webSearchDraft = backend.WebSearchConfig{Provider: "brave", BraveAPIKey: "bk"}
	app.settings.webSearchResultsDraft = "8"
	app.saveWebSearch()
	if !app.settings.wsStatusOK || app.settings.wsStatus == "" {
		t.Errorf("保存应有成功回执: status=%q ok=%v", app.settings.wsStatus, app.settings.wsStatusOK)
	}
	if !strings.Contains(app.settings.wsStatus, "下一次搜索") || strings.Contains(app.settings.wsStatus, "重启后生效") {
		t.Errorf("成功回执不应再提示重启: %q", app.settings.wsStatus)
	}
	if len(fake.webSearchSet) != 1 || fake.webSearchSet[0].MaxResults != 8 || fake.webSearchSet[0].Provider != "brave" {
		t.Errorf("联网搜索未正确下发: %+v", fake.webSearchSet)
	}

	// 非法结果数就地报错并阻止保存。
	for _, bad := range []string{"0", "11", "abc"} {
		app.settings.webSearchResultsDraft = bad
		app.saveWebSearch()
		if app.settings.wsStatusOK || len(fake.webSearchSet) != 1 {
			t.Errorf("非法结果数 %q 应报错且不落盘: status=%q set=%d", bad, app.settings.wsStatus, len(fake.webSearchSet))
		}
	}

	// 写盘失败：失败回执。
	fake.cfgReadOnly = true
	app.settings.webSearchResultsDraft = "5"
	app.saveWebSearch()
	if app.settings.wsStatusOK || len(fake.webSearchSet) != 1 {
		t.Errorf("写盘失败应有失败回执: status=%q set=%d", app.settings.wsStatus, len(fake.webSearchSet))
	}
}

// 保存任一面板不得丢弃其它面板未保存的修改。
func TestSaveSMTPKeepsOtherPanelDrafts(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg = backend.ConfigInfo{
		Models:      []backend.ModelEntry{{Name: "old", BaseURL: "https://old", APIKey: "sk-old"}},
		ActiveModel: "old",
	}
	app.initCfgDraft(fake.cfg)
	app.settings.draft.models[0].name = "未保存的模型名"
	app.settings.smtpDraft = backend.SMTPConfig{Host: "smtp.example.com"}
	app.settings.smtpPortDraft = "465"
	app.saveSMTP()
	if !app.settings.smtpStatusOK {
		t.Fatalf("SMTP 保存应成功: %s", app.settings.smtpStatus)
	}
	if app.settings.draft.models[0].name != "未保存的模型名" {
		t.Error("保存 SMTP 后模型面板草稿被丢弃")
	}
}

// 助手设置：全局指令长度校验/保存回执/写盘失败，时区保存与项目指令状态展示。
func TestAssistantSettings(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg = backend.ConfigInfo{
		Models:               []backend.ModelEntry{{Name: "m"}},
		ActiveModel:          "m",
		UserInstructionsPath: "/data/instructions.md",
		TimezoneOptions:      []string{"UTC", "Asia/Shanghai"},
		ProjectInstructions:  backend.ProjectInstructionsInfo{Path: "/work/AGENTS.md", Exists: true, Chars: 12, SizeBytes: 20},
	}
	app.initCfgDraft(fake.cfg)
	if app.settings.userInstructionsDraft != "" || app.settings.timezoneDraft != "" {
		t.Errorf("草稿未初始化为空: %q %q", app.settings.userInstructionsDraft, app.settings.timezoneDraft)
	}

	// 打开设置页助手分组应展示项目指令状态与保存入口。
	app.settings.open = true
	app.settings.tab = 1
	app.settings.loaded = true
	tt := ui.NewTester(app.view, 1000, 760)
	expectLabel(t, tt, "全局指令", true)
	expectLabel(t, tt, "已找到（12 字符 / 20 字节）", true)

	// 正常保存全局指令：下发并回读成功，保留其他草稿。
	app.settings.smtpDraft = backend.SMTPConfig{Host: "unsaved"}
	app.settings.userInstructionsDraft = "默认用中文回答"
	app.saveUserInstructions()
	if !app.settings.instrStatusOK || !strings.Contains(app.settings.instrStatus, "下一回合") {
		t.Errorf("保存全局指令应成功: %q ok=%v", app.settings.instrStatus, app.settings.instrStatusOK)
	}
	if len(fake.userInstrSet) != 1 || fake.userInstrSet[0] != "默认用中文回答" {
		t.Errorf("全局指令未正确下发: %+v", fake.userInstrSet)
	}
	if app.settings.smtpDraft.Host != "unsaved" {
		t.Error("保存全局指令不应丢弃其它面板草稿")
	}

	// 超过 8KB 本地拦截，不调用后端。
	fake.cfg.UserInstructions = "" // 后端快照不代表当前草稿
	app.settings.userInstructionsDraft = strings.Repeat("x", backend.MaxInstructionBytes+1)
	app.saveUserInstructions()
	if app.settings.instrStatusOK || len(fake.userInstrSet) != 1 {
		t.Errorf("超限应报错且不落盘: status=%q set=%d", app.settings.instrStatus, len(fake.userInstrSet))
	}

	// 写盘失败：失败回执。
	fake.cfgReadOnly = true
	app.settings.userInstructionsDraft = "ok"
	app.saveUserInstructions()
	if app.settings.instrStatusOK || len(fake.userInstrSet) != 1 {
		t.Errorf("写盘失败应有失败回执: status=%q set=%d", app.settings.instrStatus, len(fake.userInstrSet))
	}

	// 时区保存：正常、回读、写盘失败。
	fake.cfgReadOnly = false
	app.settings.timezoneDraft = "Asia/Shanghai"
	app.saveTimezone()
	if !app.settings.tzStatusOK || len(fake.timezoneSet) != 1 || fake.timezoneSet[0] != "Asia/Shanghai" {
		t.Errorf("时区保存失败: status=%q set=%+v", app.settings.tzStatus, fake.timezoneSet)
	}
	if !strings.Contains(app.settings.tzStatus, "下一次时间查询") {
		t.Errorf("时区回执文案异常: %q", app.settings.tzStatus)
	}
	fake.cfgReadOnly = true
	app.settings.timezoneDraft = "UTC"
	app.saveTimezone()
	if app.settings.tzStatusOK || len(fake.timezoneSet) != 1 {
		t.Errorf("写盘失败应有失败回执: status=%q set=%+v", app.settings.tzStatus, fake.timezoneSet)
	}
}

// 项目指令不存在/读取失败时，状态文案与错误提示应明确。
func TestProjectInstructionsStatusText(t *testing.T) {
	if got := projectInstructionsStatus(backend.ProjectInstructionsInfo{}); !strings.Contains(got, "未找到") {
		t.Errorf("不存在状态文案 = %q", got)
	}
	if got := projectInstructionsStatus(backend.ProjectInstructionsInfo{Error: "超限"}); !strings.Contains(got, "读取失败") {
		t.Errorf("错误状态文案 = %q", got)
	}
	app, fake := newTestApp("settings")
	fake.cfg.ProjectInstructions = backend.ProjectInstructionsInfo{
		Path: "/work/AGENTS.md", Exists: true, Error: "项目指令超过 8192 字节上限",
	}
	app.openSettings()
	app.settings.tab = 1
	tt := ui.NewTester(app.view, 1000, 760)
	expectLabel(t, tt, "读取失败，未注入系统提示", true)
	if _, ok := tt.Find("项目指令超过 8192 字节上限"); !ok {
		t.Errorf("应展示项目指令错误详情，texts=%v", tt.Texts())
	}
}
