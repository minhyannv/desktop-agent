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
	app.applyStateSnapshots(stateSnapshots{
		version: 1,
		subagents: []backend.SubagentDef{
			{
				Name: "reviewer", Description: "代码审查", Model: "gpt-4.1", MaxTurns: 20,
				Tools: []string{"read_file", "mcp__demo__*"}, Prompt: "你是审查者。",
				MCPServers: []string{"demo__fetch"}, Skills: []string{"alpha:hello"},
			},
			{Name: "all-access", AllMCPServers: true, AllSkills: true},
		},
		mcps: []backend.MCPServerStatus{{Name: "demo__fetch"}, {Name: "user-fs"}},
		skills: []backend.SkillEntry{
			{Name: "alpha:hello", Source: "plugin:alpha"},
			{Name: "mine"},
		},
	})

	tt := ui.NewTester(app.view, 1000, 800)
	for _, want := range []string{
		"2 个自定义子代理", "reviewer", "代码审查", "模型：gpt-4.1", "轮次上限", "20 轮",
		"默认（30 轮）",
		"工具：read_file、mcp__demo__*", "插件技能：alpha:hello", "MCP：demo__fetch",
		"all-access", "插件技能：全部", "MCP：全部",
	} {
		if !tt.HasText(want) {
			t.Errorf("子代理页缺少文本 %q; texts=%v", want, tt.Texts())
		}
	}

	// 搜索按名称/描述过滤。
	app.lists.subagentSearch = "planner"
	filtered := ui.NewTester(app.view, 1000, 800)
	if filtered.HasText("reviewer") || !filtered.HasText("没有匹配的子代理") {
		t.Errorf("搜索应过滤 reviewer 并显示空态; texts=%v", filtered.Texts())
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
		"新建子代理", "名称", "描述", "模型", "轮次上限", "工具白名单", "允许全部 MCP 服务器",
		"可用 MCP 服务器：demo__fetch、user-fs", "允许全部插件技能",
		"可用插件技能：alpha:hello", "系统提示", "保存",
	} {
		if !dialog.HasText(want) {
			t.Errorf("新建子代理对话框缺少 %q; texts=%v", want, dialog.Texts())
		}
	}

	// 编辑已有子代理：回填全部字段，名称只读展示。
	app.openSubagentEdit(false, "reviewer")
	st := app.subagentEdit
	if !st.open || st.isNew || st.originalName != "reviewer" ||
		st.model != "gpt-4.1" || st.maxTurns != "20" || st.tools != "read_file\nmcp__demo__*" ||
		st.mcpServers != "demo__fetch" || st.skills != "alpha:hello" || st.prompt != "你是审查者。" {
		t.Errorf("编辑对话框回填不符: %+v", st)
	}
}

// 子代理保存/编辑/删除流程：本地校验、失败保留对话框、乐观更新快照与回执。
func TestSubagentSaveEditDeleteFlows(t *testing.T) {
	app, fake := newTestApp("subagents")
	app.applyStateSnapshots(stateSnapshots{version: 1, subagents: []backend.SubagentDef{
		{Name: "old", Description: "旧", Tools: []string{"read_file"}},
	}})

	// 非法名称本地拦截，不调用后端。
	app.openSubagentEdit(true, "")
	app.subagentEdit.name = "Bad_Name"
	app.saveSubagent()
	if len(fake.subagentSaves) != 0 || !app.subagentEdit.open || !strings.Contains(app.subagentEdit.err, "名称非法") {
		t.Fatalf("非法名称应本地拦截: saves=%v state=%+v", fake.subagentSaves, app.subagentEdit)
	}

	// 新建保存：字段拆分、权限布尔传递、快照更新。
	app.openSubagentEdit(true, "")
	st := &app.subagentEdit
	st.name = "custom"
	st.description = "  自定义  "
	st.model = " model-x "
	st.maxTurns = " 12 "
	st.tools = "read_file, mcp__demo__*"
	st.mcpServers = "demo__fetch\nuser-fs"
	st.skills = "alpha:hello"
	st.allMCP = false
	st.allSkills = true
	st.prompt = "  提示正文  "
	app.saveSubagent()
	if len(fake.subagentSaves) != 1 {
		t.Fatalf("SaveSubagent 调用次数 = %d", len(fake.subagentSaves))
	}
	saved := fake.subagentSaves[0]
	if saved.Name != "custom" || saved.Description != "自定义" || saved.Model != "model-x" || saved.MaxTurns != 12 ||
		saved.Prompt != "提示正文" || !saved.AllSkills || saved.AllMCPServers || len(saved.Tools) != 2 ||
		len(saved.MCPServers) != 2 || len(saved.Skills) != 1 {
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
			if d.Model != "model-x" || !d.AllSkills {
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

// 新建子代理不得静默覆盖同名已有定义；MCP 服务器名中的空格不得被权限拆分截断。
func TestSubagentDuplicateNameAndPermissionWhitespace(t *testing.T) {
	app, fake := newTestApp("subagents")
	app.applyStateSnapshots(stateSnapshots{version: 1, subagents: []backend.SubagentDef{{Name: "reviewer"}}})
	app.openSubagentEdit(true, "")
	app.subagentEdit.name = "reviewer"
	app.saveSubagent()
	if len(fake.subagentSaves) != 0 || !strings.Contains(app.subagentEdit.err, "已存在同名子代理") {
		t.Errorf("新建同名子代理应本地拦截: saves=%v err=%q", fake.subagentSaves, app.subagentEdit.err)
	}

	app.openSubagentEdit(true, "")
	app.subagentEdit.name = "space-test"
	app.subagentEdit.tools = "read_file write_file"
	app.subagentEdit.mcpServers = "my server, other"
	app.subagentEdit.skills = "alpha:hello"
	app.saveSubagent()
	if len(fake.subagentSaves) != 1 {
		t.Fatalf("保存调用数 = %d", len(fake.subagentSaves))
	}
	def := fake.subagentSaves[0]
	if len(def.Tools) != 2 || def.Tools[0] != "read_file" || def.Tools[1] != "write_file" {
		t.Errorf("工具白名单应支持空白分隔: %+v", def.Tools)
	}
	if len(def.MCPServers) != 2 || def.MCPServers[0] != "my server" || def.MCPServers[1] != "other" {
		t.Errorf("MCP 权限名中的空格不应被拆分: %+v", def.MCPServers)
	}
}

// 子代理模型改为下拉选择：空值项沿用默认子代理模型，已配置模型去重后列出，
// 当前值不在配置列表时保底保留并标注「未配置」。
func TestSubagentModelSelectOptions(t *testing.T) {
	opts := modelSelectOptions([]backend.ModelEntry{
		{Name: "alpha"}, {Name: " beta "}, {Name: "alpha"}, {Name: ""},
	}, "legacy", "沿用默认子代理模型")
	if len(opts) != 4 {
		t.Fatalf("选项数 = %d, opts=%+v", len(opts), opts)
	}
	if opts[0].Value != "" || opts[0].Label != "沿用默认子代理模型" {
		t.Errorf("空值项 = %+v", opts[0])
	}
	if opts[1].Value != "alpha" || opts[2].Value != "beta" {
		t.Errorf("已配置模型 = %+v", opts[1:3])
	}
	if opts[3].Value != "legacy" || !strings.Contains(opts[3].Label, "未配置") {
		t.Errorf("未配置当前值 = %+v", opts[3])
	}
}

// 子代理引用的模型被删除后，卡片模型徽标应标注「未配置」。
func TestSubagentCardMarksMissingModel(t *testing.T) {
	app, _ := newTestApp("subagents")
	app.model.models = []backend.ModelEntry{{Name: "m1"}}
	app.snapshots.subagents = []backend.SubagentDef{
		{Name: "reviewer", Model: "gone"},
		{Name: "planner", Model: "m1"},
	}
	tt := ui.NewTester(app.view, 1000, 800)
	expectLabel(t, tt, "模型：gone（未配置）", true)
	expectLabel(t, tt, "模型：m1", true)
}
