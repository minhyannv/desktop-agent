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
	app.applyStateSnapshots(stateSnapshots{
		version: 1,
		subagents: []backend.SubagentDef{
			{
				Name: "reviewer", Description: "代码审查", Model: "gpt-4.1", MaxTurns: 20,
				Tools: []string{"read_file"}, Prompt: "你是审查者。",
				MCPServers: []string{"demo__fetch"},
			},
		},
		mcps: []backend.MCPServerStatus{{Name: "demo__fetch"}, {Name: "user-fs"}},
		skills: []backend.SkillEntry{
			{Name: "alpha:hello", Source: "plugin:alpha"},
			{Name: "mine"},
			{Name: "skill-creator", Source: "builtin"},
		},
	})

	tt := ui.NewTester(app.view, 1000, 800)
	for _, want := range []string{
		"1 个内置 · 1 个自定义",
		// 默认内置子代理以固定名称 default 展示，配置明细收进「编辑配置」弹窗。
		"default", "内置", "编辑配置", "模型：跟随默认模型",
		"通用子任务子代理；spawn_subagent 未指定 subagent_type（或传 default）时使用。",
		"reviewer", "代码审查", "模型：gpt-4.1", "轮次上限", "20 轮",
		"工具：read_file", "MCP：demo__fetch",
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
		"新建子代理", "基本信息", "名称", "描述", "执行", "模型", "轮次上限", "权限", "工具白名单",
		"工具白名单默认全选，取消勾选即可移除；仍受设置页「工具」全局开关限制。MCP 工具由下方 MCP 服务器选择控制。",
		"bash", "read_file",
		"demo__fetch", "user-fs",
		"跟随默认模型", "留空跟随默认模型；选择具体模型时使用该模型的独立端点与参数。",
		"系统提示", "必填：请明确描述该子代理的职责与输出要求。", "保存",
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
	// 新建子代理默认勾选全部可开内置工具；MCP 工具由服务器选择控制，不列通配候选项。
	for _, ch := range app.subagentEdit.tools {
		if !ch.On {
			t.Errorf("新建子代理默认应勾选全部可开工具: %+v", ch)
		}
		if strings.HasPrefix(ch.Name, "mcp__") {
			t.Errorf("工具候选项不应包含 MCP 通配项: %+v", ch)
		}
	}
	if len(app.subagentEdit.tools) != len(subagentBuiltinTools) {
		t.Errorf("新建子代理工具候选项数不符: %+v", app.subagentEdit.tools)
	}
	// 自定义子代理不再提供“沿用默认子代理配置”的选项/提示。
	if strings.Contains(strings.Join(dialog.Texts(), "\n"), "沿用默认子代理") {
		t.Errorf("自定义子代理对话框不应出现沿用默认子代理配置文案: %v", dialog.Texts())
	}
	// 子代理配置不再提供插件/技能权限选择，技能对全部子代理统一可用。
	for _, unwanted := range []string{"插件技能", "允许全部插件技能", "alpha:hello"} {
		if dialog.HasText(unwanted) {
			t.Errorf("子代理对话框不应出现插件技能配置 %q: %v", unwanted, dialog.Texts())
		}
	}

	// 编辑已有子代理：回填全部字段，名称只读展示，勾选项与候选项对应。
	app.openSubagentEdit(false, "reviewer")
	st := app.subagentEdit
	if !st.open || st.isNew || st.originalName != "reviewer" ||
		st.model != "gpt-4.1" || st.maxTurns != "20" ||
		strings.Join(subagentChoiceValues(st.tools), ",") != "read_file" ||
		strings.Join(subagentChoiceValues(st.mcpServers), ",") != "demo__fetch" ||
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

	// 新建子代理默认全选可开工具，模型可留空跟随默认模型，但系统提示仍必须明确填写。
	app.openSubagentEdit(true, "")
	app.subagentEdit.name = "explicit-fields"
	app.subagentEdit.model = ""
	app.saveSubagent()
	if len(fake.subagentSaves) != 0 || !strings.Contains(app.subagentEdit.err, "请填写系统提示") {
		t.Fatalf("未填系统提示应本地拦截: saves=%v err=%q", fake.subagentSaves, app.subagentEdit.err)
	}
	// 选择失效模型本地拦截，提示改选或跟随默认模型。
	app.subagentEdit.prompt = "提示"
	app.subagentEdit.model = "ghost"
	app.saveSubagent()
	if len(fake.subagentSaves) != 0 || !strings.Contains(app.subagentEdit.err, "不存在或已停用") {
		t.Fatalf("失效模型应本地拦截: saves=%v err=%q", fake.subagentSaves, app.subagentEdit.err)
	}

	// 新建保存：字段拆分、权限布尔传递、快照更新。
	app.openSubagentEdit(true, "")
	st := &app.subagentEdit
	st.name = "custom"
	st.description = "  自定义  "
	st.model = " model-x "
	st.maxTurns = " 12 "
	st.tools = buildSubagentChoices([]string{"read_file"}, []string{"read_file"})
	st.mcpServers = buildSubagentChoices([]string{"demo__fetch", "user-fs"}, []string{"demo__fetch", "user-fs"})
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

	// 后端失败：保留对话框并就地报错，不显示成功提示。
	fake.subagentErr = errors.New("写盘失败")
	app.notice.notice = ""
	app.openSubagentEdit(true, "")
	app.subagentEdit.name = "fail"
	app.subagentEdit.model = ""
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
	fake.mcps = []backend.MCPServerStatus{{Name: "demo__fetch"}}
	if sn := app.fetchStateSnapshots("chat"); sn.subagents != nil || fake.subagentListCall != 0 {
		t.Fatalf("非子代理页不应拉取子代理: %+v calls=%d", sn.subagents, fake.subagentListCall)
	}
	sn := app.fetchStateSnapshots("subagents")
	if len(sn.subagents) != 1 || sn.subagents[0].Name != "reviewer" || len(sn.mcps) != 1 {
		t.Fatalf("子代理页快照不符: %+v", sn)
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
		mcps:      []backend.MCPServerStatus{{Name: "my server"}, {Name: "other"}},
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
		t.Errorf("工具白名单勾选结果不符: %+v", def.Tools)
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

// 新建自定义子代理默认全选可开工具；用户全部取消后可保存为零工具/纯提示词子代理。
func TestCustomSubagentDefaultAllToolsAndZeroToolsSave(t *testing.T) {
	app, fake := newTestApp("subagents")
	app.model.models = []backend.ModelEntry{{Name: "m1"}}
	app.openSubagentEdit(true, "")
	st := &app.subagentEdit
	if len(st.tools) == 0 {
		t.Fatal("新建子代理应有工具候选项")
	}
	for _, ch := range st.tools {
		if !ch.On {
			t.Fatalf("新建子代理默认应勾选全部工具: %+v", ch)
		}
	}
	for i := range st.tools {
		st.tools[i].On = false
	}
	st.name = "chat-only"
	st.model = "m1"
	st.prompt = "纯对话子代理"
	app.saveSubagent()
	if len(fake.subagentSaves) != 1 {
		t.Fatalf("保存调用数 = %d", len(fake.subagentSaves))
	}
	saved := fake.subagentSaves[0]
	if len(saved.Tools) != 0 {
		t.Errorf("零工具子代理应保存空工具列表: %+v", saved)
	}
	tt := ui.NewTester(app.view, 1000, 800)
	if !tt.HasText("chat-only") || !tt.HasText("工具：无") {
		t.Errorf("零工具子代理卡片应展示工具：无; texts=%v", tt.Texts())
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
			Tools:      []string{"read_file", "gone_tool"},
			MCPServers: []string{"gone-server", "demo__fetch"},
		}},
		mcps: []backend.MCPServerStatus{{Name: "demo__fetch"}},
	})

	tt := ui.NewTester(app.view, 1000, 800)
	for _, want := range []string{
		"模型：gone-model（未配置）",
		"工具：read_file、gone_tool（未配置）",
		"MCP：gone-server（未配置）、demo__fetch",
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
	assertChoice(st.tools, "read_file", true, true)
	assertChoice(st.mcpServers, "gone-server", true, false)
	assertChoice(st.mcpServers, "demo__fetch", true, true)

	dialog := ui.NewTester(app.view, 1000, 800)
	for _, want := range []string{
		"gone_tool（未配置）",
		"gone-server（未配置）",
		"标有「未配置」的工具已失效，取消勾选即可移除。",
		"标有「未配置」的 MCP 服务器已失效，取消勾选即可移除。",
	} {
		if !dialog.HasText(want) {
			t.Errorf("编辑对话框缺少失效标注 %q; texts=%v", want, dialog.Texts())
		}
	}

	// 取消勾选失效项并清空失效模型（改为跟随默认模型）后保存，配置里不再保留失效引用，有效项保留。
	st.model = ""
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
	app.saveSubagent()
	if len(fake.subagentSaves) != 1 {
		t.Fatalf("保存调用数 = %d", len(fake.subagentSaves))
	}
	saved := fake.subagentSaves[0]
	if strings.Join(saved.Tools, ",") != "read_file" ||
		strings.Join(saved.MCPServers, ",") != "demo__fetch" {
		t.Errorf("取消勾选失效项后保存结果不符: %+v", saved)
	}
}

// 默认子代理模型下拉仍允许空值跟随默认模型；已配置模型去重后列出，
// 当前值不在配置列表时保底保留并标注「未配置」。
func TestDefaultSubagentModelSelectOptions(t *testing.T) {
	opts := modelSelectOptions([]backend.ModelEntry{
		{Name: "alpha"}, {Name: " beta "}, {Name: "alpha"}, {Name: ""},
	}, "legacy", "跟随默认模型")
	if len(opts) != 4 {
		t.Fatalf("选项数 = %d, opts=%+v", len(opts), opts)
	}
	if opts[0].Value != "" || opts[0].Label != "跟随默认模型" {
		t.Errorf("空值项 = %+v", opts[0])
	}
	if opts[1].Value != "alpha" || opts[2].Value != "beta" {
		t.Errorf("已配置模型 = %+v", opts[1:3])
	}
	if opts[3].Value != "legacy" || !strings.Contains(opts[3].Label, "未配置") {
		t.Errorf("未配置当前值 = %+v", opts[3])
	}
}

// 自定义子代理与默认子代理共用模型下拉：空值项为「跟随默认模型」，
// 已配置模型去重并跳过停用项，当前失效值保留并标注「未配置」。
func TestSubagentModelOptionsFollowDefault(t *testing.T) {
	models := []backend.ModelEntry{
		{Name: "alpha"}, {Name: " beta "}, {Name: "alpha"}, {Name: ""},
		{Name: "disabled", Disabled: true},
	}
	opts := modelSelectOptions(models, "", trText("跟随默认模型"))
	if len(opts) != 4 {
		t.Fatalf("选项数 = %d, opts=%+v", len(opts), opts)
	}
	if opts[0].Value != "" || opts[0].Label != "跟随默认模型" || opts[0].Disabled {
		t.Errorf("跟随默认模型项 = %+v", opts[0])
	}
	if opts[1].Value != "alpha" || opts[2].Value != "beta" {
		t.Errorf("已配置模型 = %+v", opts[1:3])
	}

	stale := modelSelectOptions(models, "legacy", trText("跟随默认模型"))
	if len(stale) != 5 || stale[0].Value != "" || stale[4].Value != "legacy" ||
		!strings.Contains(stale[4].Label, "未配置") {
		t.Errorf("失效当前值选项不符: %+v", stale)
	}
}

// 子代理引用的模型被删除后，卡片模型徽标应标注「未配置」。
func TestSubagentCardMarksMissingModel(t *testing.T) {
	app, _ := newTestApp("subagents")
	app.model.models = []backend.ModelEntry{{Name: "m1"}}
	app.snapshots.subagents = []backend.SubagentDef{
		{Name: "reviewer", Model: "gone"},
		{Name: "planner", Model: "m1"},
		{Name: "helper"},
	}
	tt := ui.NewTester(app.view, 1000, 800)
	expectLabel(t, tt, "模型：gone（未配置）", true)
	expectLabel(t, tt, "模型：m1", true)
	expectLabel(t, tt, "模型：跟随默认模型", true)
}

// 默认子代理卡片展示固定名称 default 与模型徽标：空=跟随默认模型，失效标注「未配置」。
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
	follow := ui.NewTester(app.view, 1000, 800)
	if !follow.HasText("模型：跟随默认模型") || follow.HasText("（未配置）") {
		t.Errorf("空默认子代理模型应展示跟随默认模型; texts=%v", follow.Texts())
	}
}

// 默认子代理配置点开编辑：与自定义子代理共用表单，名称固定 default，支持选择 MCP 服务器，
// 不再提供插件配置，没有删除入口。
func TestDefaultSubagentDialogShowsEditableConfigAndTools(t *testing.T) {
	app, _ := newTestApp("subagents")
	app.model.models = []backend.ModelEntry{{Name: "m1"}}
	app.snapshots.mcps = []backend.MCPServerStatus{{Name: "demo__fetch"}, {Name: "user-fs"}}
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
	if tt.HasText("工具白名单") || tt.HasText("内置子代理的固定名称") {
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
	for _, tool := range subagentBuiltinTools {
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

	dialog := ui.NewTester(app.view, 1000, 800)
	for _, want := range []string{
		"默认子代理 · default", "基本信息", "名称", "内置子代理的固定名称", "描述",
		"执行", "轮次上限", "模型", "默认子代理模型",
		"默认子代理使用的模型；留空跟随默认模型。",
		"权限", "工具白名单",
		"工具白名单默认全选，取消勾选即可移除；仍受设置页「工具」全局开关限制。MCP 工具由下方 MCP 服务器选择控制。",
		"demo__fetch", "user-fs",
		"系统提示", "已填入内置通用子代理提示，可直接修改；清空保存将恢复内置提示，运行时会补充工作目录、人格设定与工具/技能说明。",
		"跟随默认模型", "取消", "保存",
	} {
		if !dialog.HasText(want) {
			t.Errorf("默认子代理弹窗缺少 %q; texts=%v", want, dialog.Texts())
		}
	}
	for _, tool := range subagentBuiltinTools {
		if !dialog.HasText(tool) {
			t.Errorf("默认子代理弹窗缺少工具 %q; texts=%v", tool, dialog.Texts())
		}
	}
	for _, unwanted := range []string{"删除", "skill-creator", "插件技能", "允许全部插件技能", "允许全部工具", "允许全部 MCP 服务器"} {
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
	app.snapshots.mcps = []backend.MCPServerStatus{{Name: "demo__fetch"}, {Name: "user-fs"}}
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

	// 模型留空（跟随默认模型）与系统提示留空均允许保存。
	app.openDefaultSubagentEdit()
	app.subagentEdit.model = ""
	app.subagentEdit.prompt = ""
	app.subagentEdit.maxTurns = ""
	app.saveSubagent()
	if len(fake.defaultSubagentSaves) != 2 {
		t.Fatalf("空模型/空提示应允许保存: %v", fake.defaultSubagentSaves)
	}
	if saved := fake.defaultSubagentSaves[1]; saved.Model != "" || saved.Prompt != "" || saved.MaxTurns != 0 {
		t.Errorf("空模型/空提示保存内容不符: %+v", saved)
	}
	if app.model.subagentModel != "" {
		t.Errorf("清空默认模型后应跟随默认模型: %q", app.model.subagentModel)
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
	if got, want := subagentChoiceValues(app.subagentEdit.tools), subagentToolCandidates(app.snapshots.mcps); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("默认子代理弹窗应默认全选可开工具: got=%v want=%v", got, want)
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
