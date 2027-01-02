package frontend

import (
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"desktop-agent/backend"
)

// 子代理页渲染自定义定义、搜索过滤、新建/编辑对话框与权限提示。
func TestSubagentsViewRendersFiltersAndDialogs(t *testing.T) {
	app, _ := newTestApp("subagents")
	app.model.models = []backend.ModelEntry{{Name: "gpt-4.1"}}
	app.model.defaultModel = "gpt-4.1"
	app.applyStateSnapshots(stateSnapshots{
		version: 1,
		subagents: []backend.SubagentDef{
			{
				Name: "reviewer", Description: "代码审查", Model: "gpt-4.1", MaxTurns: 20,
				Tools: []string{"read_file"}, Prompt: "你是审查者。",
				MCPServers: []string{"demo__fetch"},
				Skills:     []string{"hello", "mine", "skill-creator"},
			},
		},
		mcps: []backend.MCPServerStatus{{Name: "demo__fetch", Enabled: true}, {Name: "user-fs", Enabled: true}},
		skills: []backend.SkillEntry{
			{Name: "hello", Source: "plugin:alpha", Enabled: true},
			{Name: "mine", Enabled: true},
			{Name: "skill-creator", Source: "builtin", Enabled: true},
		},
	})

	tt := ui.NewTester(app.view, 1000, 800)
	for _, want := range []string{
		"1 个内置 · 1 个自定义",
		// 默认内置子代理以固定名称 default 展示，配置明细收进「编辑配置」弹窗。
		"default", "内置", "编辑配置", "模型：gpt-4.1",
		"通用子任务子代理；spawn_subagent 未指定 subagent_type（或传 default）时使用。",
		"reviewer", "代码审查", "模型：gpt-4.1", "20 轮",
		"工具 1", "技能 3", "MCP 1",
	} {
		if !tt.HasText(want) {
			t.Errorf("子代理页缺少文本 %q; texts=%v", want, tt.Texts())
		}
	}

	// 搜索仅按名称/描述过滤（不匹配模型、提示词或工具），默认子代理同样参与过滤。
	app.lists.subagentSearch = "planner"
	filtered := ui.NewTester(app.view, 1000, 800)
	if filtered.HasText("reviewer") || filtered.HasText("编辑配置") || !filtered.HasText("没有匹配的子代理") {
		t.Errorf("搜索应过滤 reviewer 与默认子代理并显示空态; texts=%v", filtered.Texts())
	}
	app.lists.subagentSearch = "default"
	onlyDefault := ui.NewTester(app.view, 1000, 800)
	if !onlyDefault.HasText("编辑配置") || onlyDefault.HasText("reviewer") {
		t.Errorf("搜索 default 应只显示内置卡片; texts=%v", onlyDefault.Texts())
	}
	app.lists.subagentSearch = "代码审查"
	descHit := ui.NewTester(app.view, 1000, 800)
	if !descHit.HasText("reviewer") || descHit.HasText("编辑配置") {
		t.Errorf("按描述搜索应只命中 reviewer; texts=%v", descHit.Texts())
	}
	for _, query := range []string{"load_skill_resource", "gpt-4.1", "你是审查者"} {
		app.lists.subagentSearch = query
		noHit := ui.NewTester(app.view, 1000, 800)
		if !noHit.HasText("没有匹配的子代理") {
			t.Errorf("搜索 %q 不应匹配模型/提示词/工具等非名称描述字段; texts=%v", query, noHit.Texts())
		}
	}
	app.lists.subagentSearch = ""

	// 新建对话框：空草稿 + 可用权限提示。
	if err := tt.Click("新建子代理"); err != nil {
		t.Fatalf("点击新建子代理失败: %v", err)
	}
	if !app.subagentEdit.open || !app.subagentEdit.isNew {
		t.Fatalf("新建对话框未打开: %+v", app.subagentEdit)
	}
	dialog := ui.NewTester(app.view, 1000, 800)
	for _, want := range []string{
		"新建子代理", "基本信息", "名称", "描述", "执行", "模型", "轮次上限", "权限", "可用工具",
		"创建后不可修改", "默认不选；仍受全局开关限制。",
		"bash", "read_file",
		"可用技能", "hello", "mine", "skill-creator",
		"demo__fetch", "user-fs",
		"gpt-4.1 · 默认",
		"系统提示", "保存",
	} {
		if !dialog.HasText(want) {
			t.Errorf("新建子代理对话框缺少 %q; texts=%v", want, dialog.Texts())
		}
	}
	for _, unwanted := range []string{"允许全部工具", "允许全部 MCP 服务器"} {
		if dialog.HasText(unwanted) {
			t.Errorf("子代理对话框不应再提供 %q 开关; texts=%v", unwanted, dialog.Texts())
		}
	}
	// 新建子代理默认不勾选任何权限；MCP 工具由服务器选择控制，不列通配候选项。
	for _, ch := range app.subagentEdit.tools {
		if ch.On {
			t.Errorf("新建子代理默认不应勾选工具: %+v", ch)
		}
		if strings.HasPrefix(ch.Name, "mcp__") {
			t.Errorf("工具候选项不应包含 MCP 通配项: %+v", ch)
		}
	}
	if len(app.subagentEdit.tools) != len(testSubagentTools) {
		t.Errorf("新建子代理工具候选项数不符: %+v", app.subagentEdit.tools)
	}
	for _, ch := range app.subagentEdit.skills {
		if ch.On {
			t.Errorf("新建子代理默认不应勾选技能: %+v", ch)
		}
	}
	for _, ch := range app.subagentEdit.mcpServers {
		if ch.On {
			t.Errorf("新建子代理默认不应勾选 MCP 服务器: %+v", ch)
		}
	}
	if len(app.subagentEdit.skills) != 3 {
		t.Errorf("新建子代理技能候选项数不符: %+v", app.subagentEdit.skills)
	}
	// 自定义子代理不再提供“沿用默认子代理配置”的选项/提示。
	if strings.Contains(strings.Join(dialog.Texts(), "\n"), "沿用默认子代理") {
		t.Errorf("自定义子代理对话框不应出现沿用默认子代理配置文案: %v", dialog.Texts())
	}
	for _, unwanted := range []string{"插件技能", "允许全部插件技能", "允许全部技能"} {
		if dialog.HasText(unwanted) {
			t.Errorf("子代理对话框不应出现插件/技能开关 %q: %v", unwanted, dialog.Texts())
		}
	}
	// 技能工具由可用技能自动控制，不再出现在普通工具候选项中。
	for _, tool := range []string{"list_skills", "load_skill", "load_skill_resource"} {
		for _, ch := range app.subagentEdit.tools {
			if ch.Name == tool {
				t.Errorf("工具候选项不应包含由可用技能控制的 %q: %+v", tool, app.subagentEdit.tools)
			}
		}
	}

	// 编辑已有子代理：回填全部字段，名称只读展示，勾选项与候选项对应。
	app.openSubagentEdit(false, "reviewer")
	st := app.subagentEdit
	if !st.open || st.isNew || st.originalName != "reviewer" ||
		st.model != "gpt-4.1" || st.maxTurns != "20" ||
		strings.Join(subagentChoiceValues(st.tools), ",") != "read_file" ||
		strings.Join(subagentChoiceValues(st.mcpServers), ",") != "demo__fetch" ||
		strings.Join(subagentChoiceValues(st.skills), ",") != "hello,mine,skill-creator" ||
		st.prompt != "你是审查者。" {
		t.Errorf("编辑对话框回填不符: %+v", st)
	}
}

// 子代理保存/编辑/删除流程：本地校验、失败保留对话框、乐观更新快照与回执。
func TestSubagentSaveEditDeleteFlows(t *testing.T) {
	app, fake := newTestApp("subagents")
	app.model.models = []backend.ModelEntry{{Name: "m1"}, {Name: "model-x"}}
	app.applyStateSnapshots(stateSnapshots{version: 1, subagents: []backend.SubagentDef{
		{Name: "old", Description: "旧", Model: "m1", Prompt: "旧提示", Tools: []string{"read_file"}},
	}})

	// 非法名称本地拦截，不调用后端。
	app.openSubagentEdit(true, "")
	app.subagentEdit.name = "Bad_Name"
	app.saveSubagent()
	if len(fake.subagentSaves) != 0 || !app.subagentEdit.open || !strings.Contains(app.subagentEdit.err, "名称非法") {
		t.Fatalf("非法名称应本地拦截: saves=%v state=%+v", fake.subagentSaves, app.subagentEdit)
	}

	// 内置保留名称 default 不允许自定义占用。
	app.openSubagentEdit(true, "")
	app.subagentEdit.name = backend.DefaultSubagentName
	app.saveSubagent()
	if len(fake.subagentSaves) != 0 || !strings.Contains(app.subagentEdit.err, "保留") {
		t.Fatalf("保留名称应本地拦截: saves=%v err=%q", fake.subagentSaves, app.subagentEdit.err)
	}

	// 新建子代理默认预选全局默认模型；空模型必须本地拦截，系统提示仍必须明确填写。
	app.openSubagentEdit(true, "")
	if app.subagentEdit.model != "m1" {
		t.Fatalf("新建子代理应预选默认模型: %q", app.subagentEdit.model)
	}
	app.subagentEdit.name = "explicit-fields"
	app.subagentEdit.model = ""
	app.saveSubagent()
	if len(fake.subagentSaves) != 0 || !strings.Contains(app.subagentEdit.err, "请选择模型") {
		t.Fatalf("空模型应本地拦截: saves=%v err=%q", fake.subagentSaves, app.subagentEdit.err)
	}
	app.subagentEdit.model = "m1"
	app.saveSubagent()
	if len(fake.subagentSaves) != 0 || !strings.Contains(app.subagentEdit.err, "请填写系统提示") {
		t.Fatalf("未填系统提示应本地拦截: saves=%v err=%q", fake.subagentSaves, app.subagentEdit.err)
	}
	// 选择失效模型本地拦截，仅提示重新选择，不再出现「跟随默认模型」。
	app.subagentEdit.prompt = "提示"
	app.subagentEdit.model = "ghost"
	app.saveSubagent()
	if len(fake.subagentSaves) != 0 || !strings.Contains(app.subagentEdit.err, "不存在或已停用") ||
		strings.Contains(app.subagentEdit.err, "跟随默认") {
		t.Fatalf("失效模型应本地拦截: saves=%v err=%q", fake.subagentSaves, app.subagentEdit.err)
	}

	// 新建保存：字段拆分、权限布尔传递、快照更新。
	app.openSubagentEdit(true, "")
	st := &app.subagentEdit
	st.name = "custom"
	st.description = "  自定义  "
	st.model = " model-x "
	st.maxTurns = " 12 "
	st.tools = buildSubagentChoices([]string{"read_file"}, map[string]bool{"read_file": true}, []string{"read_file"})
	st.mcpServers = buildSubagentChoices([]string{"demo__fetch", "user-fs"}, map[string]bool{"demo__fetch": true, "user-fs": true}, []string{"demo__fetch", "user-fs"})
	st.prompt = "  提示正文  "
	app.saveSubagent()
	if len(fake.subagentSaves) != 1 {
		t.Fatalf("SaveSubagent 调用次数 = %d", len(fake.subagentSaves))
	}
	saved := fake.subagentSaves[0]
	if saved.Name != "custom" || saved.Description != "自定义" || saved.Model != "model-x" || saved.MaxTurns != 12 ||
		saved.Prompt != "提示正文" || len(saved.Tools) != 1 ||
		len(saved.MCPServers) != 2 ||
		saved.Tools[0] != "read_file" ||
		saved.MCPServers[0] != "demo__fetch" || saved.MCPServers[1] != "user-fs" {
		t.Errorf("保存定义不符: %+v", saved)
	}
	if app.subagentEdit.open || app.subagentBusy {
		t.Errorf("保存成功后应关闭并复位状态: %+v busy=%v", app.subagentEdit, app.subagentBusy)
	}
	if !app.notice.noticeOK || !strings.Contains(app.notice.notice, "已保存子代理：custom") {
		t.Errorf("保存成功回执不符: ok=%v notice=%q", app.notice.noticeOK, app.notice.notice)
	}
	found := false
	for _, d := range app.snapshots.subagents {
		if d.Name == "custom" {
			found = true
			if d.Model != "model-x" {
				t.Errorf("快照未按保存结果更新: %+v", d)
			}
		}
	}
	if !found {
		t.Errorf("快照缺少新建子代理: %+v", app.snapshots.subagents)
	}

	// 编辑保存：名称固定为原名称。
	app.openSubagentEdit(false, "old")
	app.subagentEdit.name = "should-be-ignored"
	app.subagentEdit.description = "已更新"
	app.saveSubagent()
	if len(fake.subagentSaves) != 2 || fake.subagentSaves[1].Name != "old" || fake.subagentSaves[1].Description != "已更新" {
		t.Errorf("编辑保存结果不符: %+v", fake.subagentSaves)
	}

	// 非法轮次上限本地拦截，不调用后端。
	app.openSubagentEdit(true, "")
	app.subagentEdit.name = "bad-turns"
	app.subagentEdit.model = "m1"
	app.subagentEdit.prompt = "提示"
	app.subagentEdit.maxTurns = "0"
	app.saveSubagent()
	if len(fake.subagentSaves) != 2 || !app.subagentEdit.open || !strings.Contains(app.subagentEdit.err, "轮次上限") {
		t.Errorf("非法轮次上限应本地拦截: saves=%d err=%q", len(fake.subagentSaves), app.subagentEdit.err)
	}

	// 描述超限本地拦截（与后端 MaxSubagentDescRunes 同口径），不静默截断。
	app.openSubagentEdit(true, "")
	app.subagentEdit.name = "long-desc"
	app.subagentEdit.model = "m1"
	app.subagentEdit.prompt = "提示"
	app.subagentEdit.description = strings.Repeat("字", backend.MaxSubagentDescRunes+1)
	app.saveSubagent()
	if len(fake.subagentSaves) != 2 || !app.subagentEdit.open || !strings.Contains(app.subagentEdit.err, "描述不能超过") {
		t.Errorf("描述超限应本地拦截: saves=%d err=%q", len(fake.subagentSaves), app.subagentEdit.err)
	}

	// 后端失败：保留对话框并就地报错，不显示成功提示。
	fake.subagentErr = errors.New("写盘失败")
	app.notice.notice = ""
	app.openSubagentEdit(true, "")
	app.subagentEdit.name = "fail"
	app.subagentEdit.model = "m1"
	app.subagentEdit.prompt = "提示"
	app.saveSubagent()
	if !app.subagentEdit.open || !strings.Contains(app.subagentEdit.err, "保存失败：写盘失败") {
		t.Errorf("保存失败应保留对话框并展示原因: %+v", app.subagentEdit)
	}
	if app.notice.notice != "" || app.subagentBusy {
		t.Errorf("保存失败不应有成功回执或残留 busy: notice=%q busy=%v", app.notice.notice, app.subagentBusy)
	}
	fake.subagentErr = nil

	// 删除：调用后端、移除快照并显示回执；后端失败不删本地快照。
	app.deleteSubagentAsync("custom")
	if len(fake.subagentDeletes) != 1 || fake.subagentDeletes[0] != "custom" {
		t.Fatalf("DeleteSubagent 调用 = %v", fake.subagentDeletes)
	}
	for _, d := range app.snapshots.subagents {
		if d.Name == "custom" {
			t.Errorf("删除后快照仍有 custom: %+v", app.snapshots.subagents)
		}
	}
	if !strings.Contains(app.notice.notice, "已删除子代理：custom") {
		t.Errorf("删除成功回执不符: %q", app.notice.notice)
	}
	fake.subagentErr = errors.New("删除失败")
	before := len(app.snapshots.subagents)
	app.deleteSubagentAsync("old")
	if app.notice.noticeOK || !strings.Contains(app.notice.notice, "删除子代理失败：删除失败") || len(app.snapshots.subagents) != before {
		t.Errorf("删除失败回执/快照不符: ok=%v notice=%q subs=%+v", app.notice.noticeOK, app.notice.notice, app.snapshots.subagents)
	}
}

// 子代理快照只在子代理页拉取（含 MCP 列表用于权限提示），应用后落地。
func TestSubagentSnapshotsScoped(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.subagents = []backend.SubagentDef{{Name: "reviewer"}}
	fake.mcps = []backend.MCPServerStatus{{Name: "demo__fetch", Enabled: true}}
	if sn := app.fetchStateSnapshots("chat"); sn.subagents != nil || fake.subagentListCall != 0 {
		t.Fatalf("非子代理页不应拉取子代理: %+v calls=%d", sn.subagents, fake.subagentListCall)
	}
	sn := app.fetchStateSnapshots("subagents")
	if len(sn.subagents) != 1 || sn.subagents[0].Name != "reviewer" || len(sn.mcps) != 1 {
		t.Fatalf("子代理页快照不符: %+v", sn)
	}
	if len(sn.subagentTools) != len(testSubagentTools) {
		t.Fatalf("子代理页应拉取子代理可用工具快照: %+v", sn.subagentTools)
	}
	app.applyStateSnapshots(stateSnapshots{version: 1, subagents: sn.subagents, mcps: sn.mcps})
	if len(app.snapshots.subagents) != 1 || app.snapshots.subagents[0].Name != "reviewer" {
		t.Errorf("子代理快照未落地: %+v", app.snapshots.subagents)
	}
}

// 新建子代理不得静默覆盖同名已有定义；对话框候选项来自当前快照，勾选结果按候选项顺序保存。
func TestSubagentDuplicateNameAndChoiceSelection(t *testing.T) {
	app, fake := newTestApp("subagents")
	app.model.models = []backend.ModelEntry{{Name: "m1"}}
	app.applyStateSnapshots(stateSnapshots{
		version:   1,
		subagents: []backend.SubagentDef{{Name: "reviewer"}},
		mcps:      []backend.MCPServerStatus{{Name: "my server", Enabled: true}, {Name: "other", Enabled: true}},
	})
	app.openSubagentEdit(true, "")
	app.subagentEdit.name = "reviewer"
	app.saveSubagent()
	if len(fake.subagentSaves) != 0 || !strings.Contains(app.subagentEdit.err, "已存在同名子代理") {
		t.Errorf("新建同名子代理应本地拦截: saves=%v err=%q", fake.subagentSaves, app.subagentEdit.err)
	}

	app.openSubagentEdit(true, "")
	app.subagentEdit.name = "choice-test"
	app.subagentEdit.model = "m1"
	app.subagentEdit.prompt = "职责说明"
	// 模拟勾选：仅保留 read_file，MCP 服务器选择 my server。
	for i := range app.subagentEdit.tools {
		app.subagentEdit.tools[i].On = app.subagentEdit.tools[i].Name == "read_file"
	}
	for i := range app.subagentEdit.mcpServers {
		app.subagentEdit.mcpServers[i].On = app.subagentEdit.mcpServers[i].Name == "my server"
	}
	app.saveSubagent()
	if len(fake.subagentSaves) != 1 {
		t.Fatalf("保存调用数 = %d", len(fake.subagentSaves))
	}
	def := fake.subagentSaves[0]
	if len(def.Tools) != 1 || def.Tools[0] != "read_file" {
		t.Errorf("可用工具勾选结果不符: %+v", def.Tools)
	}
	if len(def.MCPServers) != 1 || def.MCPServers[0] != "my server" {
		t.Errorf("MCP 服务器名中的空格不应被拆分: %+v", def.MCPServers)
	}

	// 全部取消勾选：保存为空工具列表（零工具）。
	app.openSubagentEdit(false, "choice-test")
	for i := range app.subagentEdit.tools {
		app.subagentEdit.tools[i].On = false
	}
	app.saveSubagent()
	if len(fake.subagentSaves) != 2 || len(fake.subagentSaves[1].Tools) != 0 {
		t.Errorf("无工具保存结果不符: %+v", fake.subagentSaves)
	}
}

// 新建自定义子代理权限默认不勾选；可直接保存为零工具/零技能/零 MCP 子代理。
func TestCustomSubagentDefaultEmptyPermissionsAndZeroSave(t *testing.T) {
	app, fake := newTestApp("subagents")
	app.model.models = []backend.ModelEntry{{Name: "m1"}}
	app.snapshots.mcps = []backend.MCPServerStatus{{Name: "demo__fetch", Enabled: true}}
	app.snapshots.skills = []backend.SkillEntry{{Name: "mine", Enabled: true}}
	app.openSubagentEdit(true, "")
	st := &app.subagentEdit
	if len(st.tools) == 0 {
		t.Fatal("新建子代理应有工具候选项")
	}
	for _, list := range [][]subagentChoice{st.tools, st.mcpServers, st.skills} {
		for _, ch := range list {
			if ch.On {
				t.Fatalf("新建子代理默认不应勾选任何权限: %+v", ch)
			}
		}
	}
	st.name = "chat-only"
	st.model = "m1"
	st.prompt = "纯对话子代理"
	app.saveSubagent()
	if len(fake.subagentSaves) != 1 {
		t.Fatalf("保存调用数 = %d", len(fake.subagentSaves))
	}
	saved := fake.subagentSaves[0]
	if len(saved.Tools) != 0 || len(saved.MCPServers) != 0 || saved.Skills == nil || len(saved.Skills) != 0 {
		t.Errorf("零权限子代理应保存空权限列表（技能为非 nil 空列表）: %+v", saved)
	}
	tt := ui.NewTester(app.view, 1000, 800)
	if !tt.HasText("chat-only") || !tt.HasText("工具 未选") || !tt.HasText("MCP 未选") || !tt.HasText("技能 未选") {
		t.Errorf("零权限子代理卡片应展示未选摘要; texts=%v", tt.Texts())
	}
	app.openSubagentEdit(false, "chat-only")
	for _, ch := range app.subagentEdit.tools {
		if ch.On {
			t.Errorf("重新打开零工具子代理不应回退为默认全选: %+v", ch)
		}
	}
}

// 失效引用（MCP 服务器 / 工具通配）在卡片与对话框都按模型约定标注「未配置」，
// 并在候选项中保留勾选，用户取消勾选即可移除。
func TestSubagentMissingRefsMarkedUnconfigured(t *testing.T) {
	app, fake := newTestApp("subagents")
	app.model.models = []backend.ModelEntry{{Name: "m1"}}
	app.applyStateSnapshots(stateSnapshots{
		version: 1,
		subagents: []backend.SubagentDef{{
			Name: "reviewer", Model: "gone-model", Prompt: "审查提示",
			Tools:      []string{"read_file", "gone_tool", "web_fetch"},
			MCPServers: []string{"gone-server", "demo__fetch"},
			Skills:     []string{"gone-skill", "mine"},
		}},
		tools:  []backend.ToolInfo{{Name: "read_file", Enabled: true}, {Name: "web_fetch", Enabled: true}},
		mcps:   []backend.MCPServerStatus{{Name: "demo__fetch", Enabled: true}},
		skills: []backend.SkillEntry{{Name: "mine", Enabled: true}},
	})

	// web_fetch 是主 Agent 专属工具，不属于子代理可用工具，卡片应计入「未配置」。
	tt := ui.NewTester(app.view, 1000, 800)
	for _, want := range []string{
		"模型：gone-model（未配置）",
		"工具 3", "技能 2", "MCP 2", "4 项未配置",
	} {
		if !tt.HasText(want) {
			t.Errorf("卡片缺少失效标注 %q; texts=%v", want, tt.Texts())
		}
	}

	app.openSubagentEdit(false, "reviewer")
	st := &app.subagentEdit
	assertChoice := func(list []subagentChoice, name string, on, configured bool) {
		t.Helper()
		for _, ch := range list {
			if ch.Name == name {
				if ch.On != on || ch.Configured != configured {
					t.Errorf("选项 %q = %+v，期望 on=%v configured=%v", name, ch, on, configured)
				}
				return
			}
		}
		t.Errorf("候选项缺少 %q: %+v", name, list)
	}
	assertChoice(st.tools, "gone_tool", true, false)
	assertChoice(st.tools, "web_fetch", true, false)
	assertChoice(st.tools, "read_file", true, true)
	assertChoice(st.mcpServers, "gone-server", true, false)
	assertChoice(st.mcpServers, "demo__fetch", true, true)
	assertChoice(st.skills, "gone-skill", true, false)
	assertChoice(st.skills, "mine", true, true)

	dialog := ui.NewTester(app.view, 1000, 800)
	for _, want := range []string{
		"gone_tool（未配置）",
		"gone-server（未配置）",
		"gone-skill（未配置）",
		"标有「未配置」的工具已失效，取消勾选即可移除。",
		"标有「未配置」的技能已失效，取消勾选即可移除。",
		"标有「未配置」的 MCP 服务器已失效，取消勾选即可移除。",
	} {
		if !dialog.HasText(want) {
			t.Errorf("编辑对话框缺少失效标注 %q; texts=%v", want, dialog.Texts())
		}
	}

	// 取消勾选失效项并改选有效模型后保存，配置里不再保留失效引用，有效项保留。
	st.model = "m1"
	for i := range st.tools {
		if !st.tools[i].Configured {
			st.tools[i].On = false
		}
	}
	for i := range st.mcpServers {
		if !st.mcpServers[i].Configured {
			st.mcpServers[i].On = false
		}
	}
	for i := range st.skills {
		if !st.skills[i].Configured {
			st.skills[i].On = false
		}
	}
	app.saveSubagent()
	if len(fake.subagentSaves) != 1 {
		t.Fatalf("保存调用数 = %d", len(fake.subagentSaves))
	}
	saved := fake.subagentSaves[0]
	if strings.Join(saved.Tools, ",") != "read_file" ||
		strings.Join(saved.MCPServers, ",") != "demo__fetch" ||
		strings.Join(saved.Skills, ",") != "mine" || saved.Model != "m1" {
		t.Errorf("取消勾选失效项后保存结果不符: %+v", saved)
	}
}

// 默认子代理模型下拉只列真实可用模型并标记全局默认模型；
// 当前值不在配置列表时保底保留并标注「未配置」。
func TestDefaultSubagentModelSelectOptions(t *testing.T) {
	opts := modelSelectOptions([]backend.ModelEntry{
		{Name: "alpha"}, {Name: " beta "}, {Name: "alpha"}, {Name: ""},
	}, "legacy", "beta")
	if len(opts) != 3 {
		t.Fatalf("选项数 = %d, opts=%+v", len(opts), opts)
	}
	if opts[0].Value != "alpha" || opts[0].Label != "alpha" ||
		opts[1].Value != "beta" || opts[1].Label != "beta · 默认" {
		t.Errorf("已配置模型 = %+v", opts[:2])
	}
	if opts[2].Value != "legacy" || !strings.Contains(opts[2].Label, "未配置") {
		t.Errorf("未配置当前值 = %+v", opts[2])
	}
}

// 没有可用模型时子代理弹窗提示去设置配置，且空模型保存被拦截。
func TestSubagentDialogPromptsToConfigureModel(t *testing.T) {
	app, fake := newTestApp("subagents")
	app.model.models = nil
	app.model.defaultModel = ""
	app.openSubagentEdit(true, "")
	tt := ui.NewTester(app.view, 1000, 800)
	expectLabel(t, tt, "请先在设置中配置模型", true)
	expectLabel(t, tt, "跟随默认模型", false)

	st := &app.subagentEdit
	st.name = "reviewer"
	st.prompt = "负责审查"
	st.model = ""
	app.saveSubagent()
	if len(fake.subagentSaves) != 0 || !strings.Contains(st.err, "请选择模型") {
		t.Fatalf("空模型应阻止保存: saves=%d err=%q", len(fake.subagentSaves), st.err)
	}
}

// 自定义子代理与默认子代理共用模型下拉：不出现「跟随默认模型」，
// 已配置模型去重并跳过停用项，当前失效/停用值保留并标注原因。
func TestSubagentModelOptions(t *testing.T) {
	models := []backend.ModelEntry{
		{Name: "alpha"}, {Name: " beta "}, {Name: "alpha"}, {Name: ""},
		{Name: "disabled", Disabled: true},
	}
	opts := modelSelectOptions(models, "", "beta")
	if len(opts) != 2 {
		t.Fatalf("选项数 = %d, opts=%+v", len(opts), opts)
	}
	if opts[0].Value != "alpha" || opts[1].Value != "beta" || opts[1].Label != "beta · 默认" {
		t.Errorf("可用模型项 = %+v", opts)
	}

	stale := modelSelectOptions(models, "legacy", "beta")
	if len(stale) != 3 || stale[2].Value != "legacy" || !strings.Contains(stale[2].Label, "未配置") {
		t.Errorf("失效当前值选项不符: %+v", stale)
	}
	disabled := modelSelectOptions(models, "disabled", "beta")
	if len(disabled) != 3 || disabled[2].Value != "disabled" || !strings.Contains(disabled[2].Label, "已停用") {
		t.Errorf("已停用当前值选项不符: %+v", disabled)
	}
}

// 子代理模型为空/失效时，卡片模型徽标应警示并标注原因；不再出现「跟随默认模型」。
func TestSubagentCardMarksMissingModel(t *testing.T) {
	app, _ := newTestApp("subagents")
	app.model.models = []backend.ModelEntry{{Name: "m1"}, {Name: "off", Disabled: true}}
	app.snapshots.subagents = []backend.SubagentDef{
		{Name: "reviewer", Model: "gone"},
		{Name: "planner", Model: "m1"},
		{Name: "helper"},
		{Name: "disabled", Model: "off"},
	}
	tt := ui.NewTester(app.view, 1000, 800)
	expectLabel(t, tt, "模型：gone（未配置）", true)
	expectLabel(t, tt, "模型：m1", true)
	expectLabel(t, tt, "模型：未配置", true)
	expectLabel(t, tt, "模型：off（已停用）", true)
	expectLabel(t, tt, "模型：跟随默认模型", false)
}

// 默认子代理卡片展示固定名称 default 与模型徽标：未单独配置时展示全局默认模型，失效标注「未配置」。
func TestDefaultSubagentCardModelStates(t *testing.T) {
	app, _ := newTestApp("subagents")
	app.model.models = []backend.ModelEntry{{Name: "m1"}}

	app.model.subagentModel = "m1"
	configured := ui.NewTester(app.view, 1000, 800)
	if !configured.HasText("default") || !configured.HasText("内置") || !configured.HasText("编辑配置") ||
		!configured.HasText("模型：m1") || configured.HasText("（未配置）") {
		t.Errorf("已配置默认子代理模型展示不符; texts=%v", configured.Texts())
	}

	app.model.subagentModel = "gone"
	stale := ui.NewTester(app.view, 1000, 800)
	if !stale.HasText("模型：gone（未配置）") {
		t.Errorf("失效默认子代理模型应标注未配置; texts=%v", stale.Texts())
	}

	app.model.subagentModel = ""
	app.model.defaultModel = "m1"
	follow := ui.NewTester(app.view, 1000, 800)
	if !follow.HasText("模型：m1") || follow.HasText("（未配置）") || follow.HasText("跟随默认模型") {
		t.Errorf("默认模型存在时应直接展示实际默认模型; texts=%v", follow.Texts())
	}

	app.model.models = nil
	app.model.defaultModel = ""
	unconfigured := ui.NewTester(app.view, 1000, 800)
	if !unconfigured.HasText("模型：未配置") || unconfigured.HasText("跟随默认模型") {
		t.Errorf("没有可用模型时应展示未配置; texts=%v", unconfigured.Texts())
	}
}

// 默认子代理配置点开编辑：与自定义子代理共用表单，名称固定 default，支持选择 MCP 服务器，
// 不再提供插件配置，没有删除入口。
func TestDefaultSubagentDialogShowsEditableConfigAndTools(t *testing.T) {
	app, _ := newTestApp("subagents")
	app.model.models = []backend.ModelEntry{{Name: "m1"}}
	app.snapshots.mcps = []backend.MCPServerStatus{{Name: "demo__fetch", Enabled: true}, {Name: "user-fs", Enabled: true}}
	app.snapshots.skills = []backend.SkillEntry{{Name: "mine", Enabled: true}, {Name: "skill-creator", Enabled: true}}
	app.snapshots.defaultSubagent = backend.SubagentDef{
		Name:        backend.DefaultSubagentName,
		Description: "内置描述",
		Model:       "m1",
		MaxTurns:    12,
		Prompt:      "默认提示词",
		Tools:       []string{"read_file"},
		MCPServers:  []string{"user-fs"},
	}

	tt := ui.NewTester(app.view, 1000, 800)
	if tt.HasText("可用工具") || tt.HasText("内置子代理的固定名称") {
		t.Errorf("列表页不应展开默认子代理配置明细; texts=%v", tt.Texts())
	}
	if err := tt.Click("编辑配置"); err != nil {
		t.Fatalf("点击编辑配置失败: %v", err)
	}
	if !app.subagentEdit.open || !app.subagentEdit.isDefault {
		t.Fatalf("编辑配置弹窗未打开: %+v", app.subagentEdit)
	}
	st := app.subagentEdit
	if st.originalName != backend.DefaultSubagentName || st.name != backend.DefaultSubagentName ||
		st.description != "内置描述" || st.model != "m1" || st.maxTurns != "12" || st.prompt != "默认提示词" {
		t.Errorf("默认子代理弹窗回填不符: %+v", st)
	}
	// 工具候选含内置工具与 MCP 通配项，勾选项与快照一致。
	gotTools := map[string]bool{}
	for _, ch := range st.tools {
		gotTools[ch.Name] = true
		if ch.Name == "read_file" && !ch.On {
			t.Error("read_file 应回填为勾选")
		}
		if ch.Name == "grep" && ch.On {
			t.Error("grep 不应被勾选")
		}
	}
	for _, tool := range testSubagentTools {
		if !gotTools[tool] {
			t.Errorf("工具候选缺少内置工具 %q: %v", tool, gotTools)
		}
	}
	if gotTools["mcp__user-fs__*"] {
		t.Errorf("工具候选不应包含 MCP 通配项: %v", gotTools)
	}
	if strings.Join(subagentChoiceValues(st.mcpServers), ",") != "user-fs" {
		t.Errorf("MCP 服务器勾选项不符: %+v", st.mcpServers)
	}
	if len(subagentChoiceValues(st.skills)) != 0 {
		t.Errorf("默认子代理权限未配置时应默认不勾选技能: %+v", st.skills)
	}

	dialog := ui.NewTester(app.view, 1000, 800)
	for _, want := range []string{
		"默认子代理 · default", "基本信息", "名称", "描述",
		"执行", "轮次上限", "模型", "默认子代理模型",
		"权限", "可用工具", "可用技能",
		"默认不选；仍受全局开关限制。",
		"mine", "skill-creator", "demo__fetch", "user-fs",
		"系统提示", "清空保存将恢复内置提示。",
		"取消", "保存",
	} {
		if !dialog.HasText(want) {
			t.Errorf("默认子代理弹窗缺少 %q; texts=%v", want, dialog.Texts())
		}
	}
	for _, tool := range testSubagentTools {
		if !dialog.HasText(tool) {
			t.Errorf("默认子代理弹窗缺少工具 %q; texts=%v", tool, dialog.Texts())
		}
	}
	for _, unwanted := range []string{"删除", "插件技能", "允许全部插件技能", "允许全部工具", "允许全部 MCP 服务器", "允许全部技能"} {
		if dialog.HasText(unwanted) {
			t.Errorf("默认子代理弹窗不应出现 %q; texts=%v", unwanted, dialog.Texts())
		}
	}
	if err := dialog.Click("取消"); err != nil {
		t.Fatalf("点击取消失败: %v", err)
	}
	if app.subagentEdit.open {
		t.Error("取消后弹窗应关闭")
	}
}

// 默认子代理保存：走 SaveDefaultSubagent，支持改模型/提示/工具/轮次，允许空模型与空提示，
// 校验失效模型与非法轮次，失败保留弹窗，成功后更新快照与模型状态。
func TestDefaultSubagentSaveFlow(t *testing.T) {
	app, fake := newTestApp("subagents")
	app.model.models = []backend.ModelEntry{{Name: "m1"}, {Name: "m2"}}
	app.snapshots.mcps = []backend.MCPServerStatus{{Name: "demo__fetch", Enabled: true}, {Name: "user-fs", Enabled: true}}
	app.snapshots.defaultSubagent = backend.SubagentDef{
		Name:        backend.DefaultSubagentName,
		Description: "旧描述",
		Model:       "m1",
		Prompt:      "旧提示",
		Tools:       []string{"read_file"},
	}

	app.openDefaultSubagentEdit()
	st := &app.subagentEdit
	st.description = "新描述"
	st.model = "m2"
	st.prompt = "新提示"
	st.maxTurns = "15"
	for i := range st.tools {
		st.tools[i].On = st.tools[i].Name == "read_file" || st.tools[i].Name == "grep"
	}
	for i := range st.mcpServers {
		st.mcpServers[i].On = st.mcpServers[i].Name == "user-fs"
	}
	app.saveSubagent()
	if len(fake.defaultSubagentSaves) != 1 || len(fake.subagentSaves) != 0 {
		t.Fatalf("应调用 SaveDefaultSubagent 一次: default=%v custom=%v", fake.defaultSubagentSaves, fake.subagentSaves)
	}
	saved := fake.defaultSubagentSaves[0]
	if saved.Name != backend.DefaultSubagentName || saved.Description != "新描述" || saved.Model != "m2" ||
		saved.Prompt != "新提示" || saved.MaxTurns != 15 ||
		strings.Join(saved.Tools, ",") != "read_file,grep" ||
		strings.Join(saved.MCPServers, ",") != "user-fs" {
		t.Errorf("默认子代理保存内容不符: %+v", saved)
	}
	if app.subagentEdit.open || app.subagentBusy {
		t.Errorf("保存成功后应关闭并复位状态: %+v busy=%v", app.subagentEdit, app.subagentBusy)
	}
	if app.model.subagentModel != "m2" {
		t.Errorf("保存后默认模型状态应更新: %q", app.model.subagentModel)
	}
	if app.snapshots.defaultSubagent.Description != "新描述" || app.snapshots.defaultSubagent.Model != "m2" {
		t.Errorf("保存后快照应乐观更新: %+v", app.snapshots.defaultSubagent)
	}
	if !app.notice.noticeOK || !strings.Contains(app.notice.notice, "已保存默认子代理") {
		t.Errorf("保存成功应展示回执: %+v", app.notice)
	}

	// 空模型必须本地拦截；系统提示留空仍允许保存。
	app.openDefaultSubagentEdit()
	app.subagentEdit.model = ""
	app.saveSubagent()
	if len(fake.defaultSubagentSaves) != 1 || !app.subagentEdit.open ||
		!strings.Contains(app.subagentEdit.err, "请选择模型") {
		t.Fatalf("空模型应本地拦截: saves=%v err=%q", len(fake.defaultSubagentSaves), app.subagentEdit.err)
	}
	app.subagentEdit.model = "m1"
	app.subagentEdit.prompt = ""
	app.subagentEdit.maxTurns = ""
	app.saveSubagent()
	if len(fake.defaultSubagentSaves) != 2 {
		t.Fatalf("空提示应允许保存: %v", fake.defaultSubagentSaves)
	}
	if saved := fake.defaultSubagentSaves[1]; saved.Model != "m1" || saved.Prompt != "" || saved.MaxTurns != 0 {
		t.Errorf("保存内容不符: %+v", saved)
	}
	if app.model.subagentModel != "m1" {
		t.Errorf("保存后默认模型状态应更新: %q", app.model.subagentModel)
	}

	// 失效模型本地拦截。
	app.openDefaultSubagentEdit()
	app.subagentEdit.model = "gone"
	app.saveSubagent()
	if len(fake.defaultSubagentSaves) != 2 || !app.subagentEdit.open ||
		!strings.Contains(app.subagentEdit.err, "默认子代理模型不存在或已停用") {
		t.Errorf("失效模型应本地拦截: saves=%d state=%+v", len(fake.defaultSubagentSaves), app.subagentEdit)
	}

	// 非法轮次上限本地拦截。
	app.subagentEdit.model = "m1"
	app.subagentEdit.maxTurns = "0"
	app.saveSubagent()
	if len(fake.defaultSubagentSaves) != 2 || !app.subagentEdit.open ||
		!strings.Contains(app.subagentEdit.err, "轮次上限") {
		t.Errorf("非法轮次应本地拦截: saves=%d err=%q", len(fake.defaultSubagentSaves), app.subagentEdit.err)
	}

	// 后端失败保留弹窗并展示原因。
	app.subagentEdit.maxTurns = ""
	fake.subagentErr = errors.New("写盘失败")
	app.saveSubagent()
	if !app.subagentEdit.open || !strings.Contains(app.subagentEdit.err, "保存失败：写盘失败") {
		t.Errorf("保存失败应保留对话框并展示原因: %+v", app.subagentEdit)
	}
}

// 默认子代理卡片描述与模型取快照：未保存过时回退内置默认描述。
func TestDefaultSubagentCardUsesSnapshotDescription(t *testing.T) {
	app, _ := newTestApp("subagents")
	fallback := ui.NewTester(app.view, 1000, 800)
	if !fallback.HasText(backend.DefaultSubagentDescription) {
		t.Errorf("默认描述未回退内置值; texts=%v", fallback.Texts())
	}
	app.openDefaultSubagentEdit()
	if app.subagentEdit.prompt != backend.DefaultSubagentPrompt {
		t.Errorf("默认子代理弹窗应预填内置通用系统提示: %q", app.subagentEdit.prompt)
	}
	if got := subagentChoiceValues(app.subagentEdit.tools); len(got) != 0 {
		t.Errorf("默认子代理弹窗应默认不勾选工具: got=%v", got)
	}
	app.subagentEdit.open = false
	app.snapshots.defaultSubagent = backend.SubagentDef{
		Name:        backend.DefaultSubagentName,
		Description: "团队约定的默认子代理",
	}
	custom := ui.NewTester(app.view, 1000, 800)
	if !custom.HasText("团队约定的默认子代理") || custom.HasText("spawn_subagent 未指定 subagent_type") {
		t.Errorf("卡片应展示快照描述; texts=%v", custom.Texts())
	}
}

// 全局停用的工具/MCP/技能不能新选；已选后全局停用的项在弹窗里只读展示「已停用」，
// 保存时保留引用，运行时由全局开关拦截不会加载。
func TestSubagentChoicesFilterGloballyDisabled(t *testing.T) {
	app, _ := newTestApp("subagents")
	app.snapshots.tools = []backend.ToolInfo{
		{Name: "bash", Enabled: true},
		{Name: "read_file", Enabled: true},
		{Name: "write_file", Enabled: false},
	}
	app.snapshots.mcps = []backend.MCPServerStatus{
		{Name: "on", Enabled: true},
		{Name: "off", Enabled: false},
	}
	app.snapshots.skills = []backend.SkillEntry{
		{Name: "mine", Enabled: true},
		{Name: "off", Enabled: false},
	}
	app.snapshots.subagents = []backend.SubagentDef{{
		Name: "r", Prompt: "审查",
		Tools: []string{"bash", "write_file"}, MCPServers: []string{"off"}, Skills: []string{"off"},
	}}

	app.openSubagentEdit(false, "r")
	find := func(list []subagentChoice, name string) (subagentChoice, bool) {
		for _, ch := range list {
			if ch.Name == name {
				return ch, true
			}
		}
		return subagentChoice{}, false
	}
	if ch, ok := find(app.subagentEdit.tools, "read_file"); !ok || ch.On || ch.Disabled {
		t.Errorf("未选且全局停用的工具不可选: %+v ok=%v", ch, ok)
	}
	if ch, ok := find(app.subagentEdit.tools, "bash"); !ok || !ch.On || ch.Disabled {
		t.Errorf("已选且启用的工具应可正常勾选: %+v ok=%v", ch, ok)
	}
	if ch, ok := find(app.subagentEdit.tools, "write_file"); !ok || !ch.On || !ch.Disabled {
		t.Errorf("已选后全局停用的工具应只读展示为已停用: %+v ok=%v", ch, ok)
	}
	if ch, ok := find(app.subagentEdit.mcpServers, "on"); !ok || ch.On || ch.Disabled {
		t.Errorf("未选且启用的 MCP 应可选但不勾选: %+v ok=%v", ch, ok)
	}
	if ch, ok := find(app.subagentEdit.mcpServers, "off"); !ok || !ch.On || !ch.Disabled {
		t.Errorf("已选后全局停用的 MCP 应只读展示为已停用: %+v ok=%v", ch, ok)
	}
	if ch, ok := find(app.subagentEdit.skills, "mine"); !ok || ch.On || ch.Disabled {
		t.Errorf("未选且启用的技能应可选但不勾选: %+v ok=%v", ch, ok)
	}
	if ch, ok := find(app.subagentEdit.skills, "off"); !ok || !ch.On || !ch.Disabled {
		t.Errorf("已选后全局停用的技能应只读展示为已停用: %+v ok=%v", ch, ok)
	}
	tt := ui.NewTester(app.view, 1000, 800)
	if !tt.HasText("write_file（已停用）") || !tt.HasText("off（已停用）") {
		t.Errorf("弹窗应展示已停用标注; texts=%v", tt.Texts())
	}

	// 新建子代理时全局停用项不出现在候选中。
	app.openSubagentEdit(true, "")
	for _, list := range [][]subagentChoice{app.subagentEdit.tools, app.subagentEdit.mcpServers, app.subagentEdit.skills} {
		for _, ch := range list {
			if ch.Disabled || ch.Name == "write_file" || ch.Name == "off" {
				t.Errorf("新建弹窗不应出现全局停用候选: %+v", ch)
			}
		}
	}

	// 全局重新启用后，已保留的引用恢复为可选项并保持勾选。
	app.openSubagentEdit(false, "r")
	app.snapshots.tools[2].Enabled = true
	app.snapshots.mcps[1].Enabled = true
	app.snapshots.skills[1].Enabled = true
	app.syncSubagentChoices()
	if ch, ok := find(app.subagentEdit.tools, "write_file"); !ok || !ch.On || ch.Disabled {
		t.Errorf("重新启用后工具应恢复可选并保持勾选: %+v ok=%v", ch, ok)
	}
	if ch, ok := find(app.subagentEdit.mcpServers, "off"); !ok || !ch.On || ch.Disabled {
		t.Errorf("重新启用后 MCP 应恢复可选并保持勾选: %+v ok=%v", ch, ok)
	}
	if ch, ok := find(app.subagentEdit.skills, "off"); !ok || !ch.On || ch.Disabled {
		t.Errorf("重新启用后技能应恢复可选并保持勾选: %+v ok=%v", ch, ok)
	}
}
