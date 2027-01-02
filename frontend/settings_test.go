package frontend

import (
	"errors"
	"path/filepath"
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
		providers: []providerDraft{
			{id: "custom", label: "自定义", apiKind: "chat", baseURL: "https://new", apiKey: "sk-new"},
			{id: "custom-2", label: "自定义 2", apiKind: "chat", baseURL: "https://alt", apiKey: "sk-alt"},
		},
		models: []modelDraftRow{
			{provider: "custom", name: "new", modelID: "new-id", current: true},
			{provider: "custom-2", name: "second", modelID: "second-id"},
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
		providers: []providerDraft{{id: "custom", label: "自定义", apiKind: "chat", baseURL: "https://another", apiKey: "sk-a"}},
		models:    []modelDraftRow{{provider: "custom", name: "another", current: true}},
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
	okProv := providerDraft{id: "custom", label: "自定义", apiKind: "chat", baseURL: "https://x", apiKey: "sk-x"}
	noAddr := providerDraft{id: "custom", label: "自定义", apiKind: "chat", apiKey: "sk-x"}
	noKey := providerDraft{id: "custom", label: "自定义", apiKind: "chat", baseURL: "https://x"}
	for _, draft := range []cfgDraft{
		{}, // 空列表
		{providers: []providerDraft{okProv}, models: []modelDraftRow{{provider: "custom", name: "  ", current: true}}},                                     // 空名称
		{providers: []providerDraft{okProv}, models: []modelDraftRow{{provider: "custom", name: "dup", current: true}, {provider: "custom", name: "dup"}}}, // 重名
		{providers: []providerDraft{okProv}, models: []modelDraftRow{{provider: "custom", name: "a"}, {provider: "custom", name: "b"}}},                    // 未指定当前
		{providers: []providerDraft{noAddr}, models: []modelDraftRow{{provider: "custom", name: "no-addr", current: true}}},                                // 缺 API 地址
		{providers: []providerDraft{noKey}, models: []modelDraftRow{{provider: "custom", name: "no-key", current: true}}},                                  // 缺 API Key
		{providers: []providerDraft{okProv}, models: []modelDraftRow{{provider: "missing", name: "orphan", current: true}}},                                // 未归属 Provider
	} {
		app.settings.draft = draft
		app.saveConfig()
		if app.settings.statusOK {
			t.Errorf("非法草稿应报失败：%+v", draft)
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
		providers: []providerDraft{{id: "custom", label: "自定义", apiKind: "chat", baseURL: "https://new", apiKey: "sk-new"}},
		models:    []modelDraftRow{{provider: "custom", name: "new", current: true}},
	}
	app.saveConfig()
	if app.settings.statusOK {
		t.Error("模型写盘失败应报失败")
	}
	if got := fake.cfg.Models; len(got) != 1 || got[0].Name != "m1" {
		t.Errorf("写盘失败不应改动现有配置，= %+v", got)
	}
}

func TestWriteLogsExportShowsPathOrError(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.exportErr = errors.New("磁盘已满")
	app.openSettings()
	app.settings.tab = 4
	app.writeLogsExport("logs.zip")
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
	app.writeLogsExport("/tmp/logs.zip")
	if app.settings.diagPath != "/tmp/logs.zip" || app.settings.diagErr != "" {
		t.Errorf("重试成功后应展示路径并清除错误：path=%q err=%q", app.settings.diagPath, app.settings.diagErr)
	}
	if fake.exportLogPath != "/tmp/logs.zip" {
		t.Errorf("导出目标路径 = %q, want /tmp/logs.zip", fake.exportLogPath)
	}
	tt = ui.NewTester(app.view, 900, 700)
	expectLabel(t, tt, "已导出：/tmp/logs.zip", true)
	expectLabel(t, tt, "导出失败：磁盘已满", false)
}

func TestLogsExportDefaultPathIsZipInHome(t *testing.T) {
	path := logsExportDefaultPath()
	if !strings.HasPrefix(path, "logs-") && !strings.Contains(path, string(filepath.Separator)+"logs-") {
		t.Errorf("默认日志导出路径 = %q，应含 logs- 文件名", path)
	}
	if !strings.HasSuffix(path, ".zip") {
		t.Errorf("默认日志导出路径 = %q，应以 .zip 结尾", path)
	}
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
	app.addModelRow("")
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
	app.openSettings() // 设置是模态弹窗：先打开，默认「模型」分组展示模型列表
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
	app.openSettings()
	fake.perm = backend.PermissionSettings{
		Default:          backend.PermissionModeAsk,
		OutsideWorkspace: backend.PermissionModeAsk,
		Tools:            map[string]string{},
		ToolNames:        []string{"bash"},
	}
	app.settings.perm = fake.perm
	app.settings.permSel.replace(permSelectValues(fake.perm))

	// 与上次已提交值相同则不提交（防御性判断）。
	app.savePermissionMode("bash", "")
	if len(fake.permCalls) != 0 {
		t.Fatalf("未变化不应提交，got %v", fake.permCalls)
	}

	// 工具改选「无需审批」：提交 target=工具名。
	app.savePermissionMode("bash", backend.PermissionModeAllow)
	if len(fake.permCalls) != 1 || fake.permCalls[0] != [2]string{"bash", backend.PermissionModeAllow} {
		t.Fatalf("应提交 bash=allow，got %v", fake.permCalls)
	}
	if !app.settings.permStatusOK || app.settings.permStatus == "" {
		t.Errorf("保存成功应有回执: %q ok=%v", app.settings.permStatus, app.settings.permStatusOK)
	}

	// 工具改回「跟随默认」：提交空 mode。
	app.savePermissionMode("bash", "")
	if last := fake.permCalls[len(fake.permCalls)-1]; last != [2]string{"bash", ""} {
		t.Fatalf("跟随默认应提交空 mode，got %v", last)
	}

	// 写盘失败：回执为失败，下拉拨回上次已提交值。
	fake.permErr = errors.New("写盘失败：配置文件只读")
	app.savePermissionMode(backend.PermissionTargetDefault, backend.PermissionModeAllow)
	if app.settings.permStatusOK || !strings.Contains(app.settings.permStatus, "保存失败") {
		t.Errorf("保存失败应有失败回执: %q ok=%v", app.settings.permStatus, app.settings.permStatusOK)
	}
	if *app.settings.permSel.ptr(backend.PermissionTargetDefault, "") != backend.PermissionModeAsk {
		t.Errorf("失败后下拉应拨回已提交值 ask，got %q", *app.settings.permSel.ptr(backend.PermissionTargetDefault, ""))
	}
}

// SMTP 设置保存：端口校验、字段落盘、回执与测试发信。
func TestSMTPSettings(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg = backend.ConfigInfo{Models: []backend.ModelEntry{{Name: "m"}}, ActiveModel: "m"}
	app.initCfgDraft(fake.cfg)

	app.settings.smtpDraft = backend.SMTPConfig{Host: "smtp.test", User: "u@test.com", Password: "pw"}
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

// 填写了部分 SMTP 字段时保存被本地拦截；全部留空保存表示清除配置。
func TestSMTPSaveValidation(t *testing.T) {
	app, fake := newTestApp("settings")
	app.settings.smtpDraft = backend.SMTPConfig{Host: "smtp.test"}
	app.settings.smtpPortDraft = "465"
	app.saveSMTP()
	if app.settings.smtpStatusOK || len(fake.smtpSet) != 0 {
		t.Errorf("缺必填项应被拦截: status=%q set=%d", app.settings.smtpStatus, len(fake.smtpSet))
	}
	app.settings.smtpDraft = backend.SMTPConfig{}
	app.saveSMTP()
	if !app.settings.smtpStatusOK || len(fake.smtpSet) != 1 {
		t.Errorf("全部留空应允许清除配置: status=%q set=%d", app.settings.smtpStatus, len(fake.smtpSet))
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
	app.settings.smtpDraft = backend.SMTPConfig{Host: "smtp.example.com", User: "u@example.com", Password: "pw"}
	app.settings.smtpPortDraft = "465"
	app.saveSMTP()
	if !app.settings.smtpStatusOK {
		t.Fatalf("SMTP 保存应成功: %s", app.settings.smtpStatus)
	}
	if app.settings.draft.models[0].name != "未保存的模型名" {
		t.Error("保存 SMTP 后模型面板草稿被丢弃")
	}
}

// 助手设置：时区保存、回读与写盘失败。
func TestAssistantSettings(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg = backend.ConfigInfo{
		Models:          []backend.ModelEntry{{Name: "m"}},
		ActiveModel:     "m",
		TimezoneOptions: []string{"UTC", "Asia/Shanghai"},
	}
	app.initCfgDraft(fake.cfg)
	if app.settings.timezoneDraft != "" {
		t.Errorf("草稿未初始化为空: %q", app.settings.timezoneDraft)
	}

	// 打开设置页「工具与服务」分组应展示时区设置与保存入口。
	app.settings.open = true
	app.settings.tab = 1
	app.settings.loaded = true
	tt := ui.NewTester(app.view, 1000, 760)
	expectLabel(t, tt, "时区", true)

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

// 快捷键说明面板应列出全局快速提问热键（已注册时），并把加速键转成平台文案。
func TestShortcutsPanelListsQuickAskShortcut(t *testing.T) {
	if got := acceleratorLabel("CmdOrCtrl+Shift+Space"); !strings.HasPrefix(got, "Ctrl+") && !strings.HasPrefix(got, "Cmd+") {
		t.Errorf("acceleratorLabel 结果异常: %q", got)
	}
	app, _ := newTestApp("settings")
	app.desktop.shortcut = "CmdOrCtrl+Shift+Space"
	tt := ui.NewTester(app.shortcutsPanel, 600, 300)
	expectLabel(t, tt, "新建任务", true)
	expectLabel(t, tt, "快速提问（全局）", true)
	expectLabel(t, tt, acceleratorLabel("CmdOrCtrl+Shift+Space"), true)
}

func TestModelRowStateKeyedByStableID(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg.Models = []backend.ModelEntry{
		{Provider: "custom", Name: "a", BaseURL: "https://a", APIKey: "ka"},
		{Provider: "custom", Name: "b", BaseURL: "https://a", APIKey: "ka"},
	}
	fake.cfg.ActiveModel = "a"
	app.initCfgDraft(fake.cfg)
	idA := app.settings.draft.models[0].id
	idB := app.settings.draft.models[1].id
	if idA == 0 || idB == 0 || idA == idB {
		t.Fatalf("初始化应分配唯一稳定行 ID: %d / %d", idA, idB)
	}
	app.settings.modelAdvanced[idA] = true
	app.settings.modelTest[idA] = "连接正常"
	app.settings.modelFetch[idA] = []string{"model-1"}

	// 删除 a 行只清理 idA 的状态，b 行仍保留（同步与异步状态均按稳定行 ID 绑定）。
	app.settings.modelTest[idB] = "b-ok"
	app.removeModelRow(0)
	if app.modelRowIndex(idA) >= 0 {
		t.Error("删除后不应还能按 idA 找到行")
	}
	if _, ok := app.settings.modelTest[idA]; ok {
		t.Error("删除行应清理其测试状态")
	}
	if _, ok := app.settings.modelAdvanced[idA]; ok {
		t.Error("删除行应清理其高级参数展开态")
	}
	if app.settings.modelTest[idB] != "b-ok" {
		t.Errorf("其它行状态被误删: %v", app.settings.modelTest)
	}
}

func TestModelAsyncResultRejectsStaleAndRemovedRow(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg.Models = []backend.ModelEntry{{Name: "a", BaseURL: "https://a", APIKey: "ka"}}
	fake.cfg.ActiveModel = "a"
	fake.fetchedModels = []string{"m-1", "m-2"}
	app.initCfgDraft(fake.cfg)
	id := app.settings.draft.models[0].id

	seq1 := app.beginModelAction(id)
	seq2 := app.beginModelAction(id)
	app.applyModelTestResult(id, seq1, "旧结果")
	if app.settings.modelTest[id] != "" {
		t.Errorf("过期结果不应写入状态: %v", app.settings.modelTest)
	}
	app.applyModelTestResult(id, seq2, "新结果")
	if app.settings.modelTest[id] != "新结果" {
		t.Fatalf("最新结果应生效: %v", app.settings.modelTest)
	}

	seq3 := app.beginModelAction(id)
	seq4 := app.beginModelAction(id)
	if app.applyModelFetchResult(id, seq3, []string{"old"}, "旧") {
		t.Error("旧拉取结果应被丢弃")
	}
	if !app.applyModelFetchResult(id, seq4, []string{"m-1", "m-2"}, "已拉取 2 个模型") {
		t.Fatal("最新拉取结果应生效")
	}
	if len(app.settings.modelFetch[id]) != 2 || app.settings.modelTest[id] != "已拉取 2 个模型" {
		t.Errorf("fetch 状态不对: %v / %q", app.settings.modelFetch, app.settings.modelTest[id])
	}

	// 异步结果只写回对应行：测试 b 行不应改写 a 行状态。
	app.addModelRow("custom")
	app.settings.draft.models[1].name = "b"
	idB := app.settings.draft.models[1].id
	app.testModelRow(1)
	if app.settings.modelTest[idB] != "连接正常" {
		t.Errorf("测试结果应写回 b 行: %v", app.settings.modelTest)
	}
	if app.settings.modelTest[id] != "已拉取 2 个模型" {
		t.Errorf("a 行状态不应被 b 行测试改写: %v", app.settings.modelTest)
	}

	// 删除行后，即使序号相同也不得再写入。
	seq5 := app.beginModelAction(id)
	app.removeModelRow(0) // 删除 a 行
	app.applyModelTestResult(id, seq5, "不应写入")
	if _, ok := app.settings.modelTest[id]; ok {
		t.Error("已删除行的异步回包应被丢弃")
	}
}

func TestSaveConfigKeychainReadback(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg = backend.ConfigInfo{
		Models:       []backend.ModelEntry{{Name: "old", BaseURL: "https://old", APIKey: "sk-old"}},
		ActiveModel:  "old",
		KeychainKind: "file",
	}
	app.initCfgDraft(fake.cfg)
	if app.settings.draft.models[0].keychain {
		t.Error("明文密钥模型初始化时 keychain 应为 false")
	}
	app.settings.draft.providers[0].apiKey = "sk-new"
	app.saveConfig()
	if !app.settings.statusOK || strings.Contains(app.settings.status, "未生效") {
		t.Fatalf("钥匙串托管后回读应判定保存成功: %q", app.settings.status)
	}
	if !fake.cfg.Models[0].Keychain || fake.cfg.Models[0].APIKey != "sk-new" {
		t.Errorf("保存后模型 = %+v", fake.cfg.Models[0])
	}
	if !app.settings.draft.models[0].keychain {
		t.Error("保存后草稿应回显 keychain=true")
	}
	// 钥匙串标记不同本身属于配置差异。
	a := backend.ModelEntry{Name: "x", APIKey: "k"}
	b := a
	b.Keychain = true
	if sameModelEntry(a, b) {
		t.Error("sameModelEntry 应比较 Keychain 标记")
	}

	// 已是钥匙串托管的模型再次保存（密钥未变）也应判定成功。
	app.settings.draft.models[0].temperature = "0.5"
	app.saveConfig()
	if !app.settings.statusOK || strings.Contains(app.settings.status, "未生效") {
		t.Fatalf("钥匙串模型再次保存应成功: %q", app.settings.status)
	}
}

func TestSaveConfigAllowsKeychainHostedModelWithoutPlaintextKey(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg = backend.ConfigInfo{
		Models:       []backend.ModelEntry{{Name: "m", BaseURL: "https://example.com/v1", Keychain: true}},
		ActiveModel:  "m",
		KeychainKind: "file",
	}
	app.initCfgDraft(fake.cfg)
	if !app.settings.draft.models[0].keychain || app.settings.draft.providers[0].apiKey != "" {
		t.Fatalf("draft row = %+v provider = %+v", app.settings.draft.models[0], app.settings.draft.providers[0])
	}
	app.saveConfig()
	if !app.settings.statusOK || strings.Contains(app.settings.status, "未生效") || strings.Contains(app.settings.status, "缺少") {
		t.Fatalf("keychain-hosted model save should succeed: %q", app.settings.status)
	}
}

// 未写 apiKind 的模型配置在草稿中落到默认 chat，且等价比较不误判为已修改。
func TestInitModelDraftDefaultsEmptyAPIKind(t *testing.T) {
	app, _ := newTestApp("settings")
	app.initModelDraft(backend.ConfigInfo{Models: []backend.ModelEntry{{Name: "m", BaseURL: "https://example.com/v1"}}})
	if len(app.settings.draft.models) != 1 || len(app.settings.draft.providers) != 1 || app.settings.draft.providers[0].apiKind != "chat" {
		t.Fatalf("空 apiKind 草稿应归一为 chat: providers=%+v models=%+v", app.settings.draft.providers, app.settings.draft.models)
	}
	if !sameModelEntry(backend.ModelEntry{APIKind: ""}, backend.ModelEntry{APIKind: "chat"}) {
		t.Error("空 apiKind 与 chat 应视为等价")
	}
}

// 检查更新失败时不能保留或写入结果，否则界面会把空结果/旧结果渲染成“当前已是最新版本”。
func TestUpdateCheckFailureClearsInfo(t *testing.T) {
	app, _ := newTestApp("settings")
	app.openSettings()
	app.settings.tab = 4
	_ = renderChatView(app, 1000, 760)
	stale := backend.UpdateInfo{Current: "0.1.0", Latest: "0.1.0"}
	app.settings.updateInfo = &stale
	app.settings.updateChecking = true
	app.finishUpdateCheck(backend.UpdateInfo{}, errors.New("update check failed: 403"))
	if app.settings.updateChecking {
		t.Error("失败后应结束检查中状态")
	}
	if app.settings.updateInfo != nil {
		t.Errorf("检查失败不应保留更新结果: %+v", app.settings.updateInfo)
	}
	if app.settings.updateStatusOK || !strings.Contains(app.settings.updateStatus, "403") {
		t.Errorf("检查失败回执不对: status=%q ok=%v", app.settings.updateStatus, app.settings.updateStatusOK)
	}
	tt := renderChatView(app, 1000, 760)
	expectLabel(t, tt, "update check failed: 403", true)
	expectLabel(t, tt, "当前已是最新版本", false)
}

// 更新面板按 MyGo 标准更新结果渲染：不可用提示、可更新时提供“立即更新并重启”。
func TestUpdatePanelStates(t *testing.T) {
	app, _ := newTestApp("settings")
	app.openSettings()
	app.settings.tab = 4

	app.finishUpdateCheck(backend.UpdateInfo{Current: "dev"}, nil)
	tt := renderChatView(app, 1000, 760)
	expectLabel(t, tt, "当前版本不支持应用内自动更新（开发版或由包管理器安装）。", true)

	app.finishUpdateCheck(backend.UpdateInfo{
		Enabled:   true,
		HasUpdate: true,
		Current:   "0.1.0",
		Latest:    "0.2.0",
		Notes:     "更新说明",
	}, nil)
	tt = renderChatView(app, 1000, 760)
	expectLabel(t, tt, "更新说明", true)
	expectLabel(t, tt, "立即更新并重启", true)
	expectLabel(t, tt, "下载更新包", false)
}

// TestModelConnectionAndFetchDoNotRequireName 验证测试连接与拉取模型列表
// 只依赖 Provider 连接参数，不要求先填写模型名称或模型 ID。
func TestModelConnectionAndFetchDoNotRequireName(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg = backend.ConfigInfo{
		Models:      []backend.ModelEntry{{Provider: "openai", Name: "a", BaseURL: "https://api.openai.com/v1", APIKey: "k1"}},
		ActiveModel: "a",
	}
	fake.fetchedModels = []string{"gpt-4o", "gpt-4o-mini"}
	app.initCfgDraft(fake.cfg)
	row := &app.settings.draft.models[0]
	row.name = ""
	row.modelID = ""
	id := row.id

	app.fetchModelsRow(0)
	if got := app.settings.modelTest[id]; got != "已拉取 2 个模型" {
		t.Fatalf("无模型名称时也应能拉取模型列表: %q", got)
	}
	if len(app.settings.modelFetch[id]) != 2 {
		t.Errorf("拉取结果 = %v", app.settings.modelFetch[id])
	}

	app.testModelRow(0)
	if got := app.settings.modelTest[id]; got != "连接正常" {
		t.Fatalf("无模型名称时也应能测试连接: %q", got)
	}
}
