package frontend

import (
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"desktop-agent/backend"
)

// 插件页展示插件名称/版本/描述/组件摘要/告警/加载错误，搜索按组件过滤。
func TestPluginsViewRendersDetailsAndFilters(t *testing.T) {
	app, _ := newTestApp("plugins")
	app.applyStateSnapshots(stateSnapshots{version: 1, plugins: []backend.PluginInfo{
		{
			Name:        "demo",
			Version:     "1.2.0",
			Description: "演示插件",
			Enabled:     true,
			Dir:         "/data/plugins/installed/demo",
			Skills:      []string{"hello"},
			MCPServers:  []string{"fetch"},
			MCPServerCommands: []string{
				"fetch: echo hi",
			},
			HookCommands: []string{"PreToolUse: ./guard.sh"},
			Warnings:     []string{"跳过未知事件 Notification"},
		},
		{
			Name:        "broken",
			Description: "坏插件",
			Error:       "manifest 缺少 name",
		},
	}})

	tt := ui.NewTester(app.view, 1000, 800)
	for _, want := range []string{
		"2 个插件", "demo", "v1.2.0", "演示插件",
		"技能：hello", "MCP：fetch: echo hi", "Hooks：PreToolUse: ./guard.sh",
		"注意：跳过未知事件 Notification",
		"broken", "加载失败", "加载失败：manifest 缺少 name",
	} {
		if !tt.HasText(want) {
			t.Errorf("插件页缺少文本 %q; texts=%v", want, tt.Texts())
		}
	}
	// 加载失败的插件不渲染启用开关。
	if _, ok := tt.Find("启用 broken"); ok {
		t.Error("加载失败的插件不应可启用")
	}

	// 搜索按 MCP 组件过滤掉不含关键词的插件。
	app.lists.pluginSearch = "fetch"
	filtered := ui.NewTester(app.view, 1000, 800)
	if !filtered.HasText("demo") {
		t.Error("搜索组件命中 demo 应保留")
	}
	if filtered.HasText("broken") {
		t.Error("搜索组件不应保留未命中的 broken")
	}

	// 无匹配时展示空状态与清空入口。
	app.lists.pluginSearch = "no-such-plugin"
	empty := ui.NewTester(app.view, 1000, 800)
	if !empty.HasText("没有匹配的插件") {
		t.Errorf("无匹配应展示空状态; texts=%v", empty.Texts())
	}
}

// 插件启停与移除经后端执行并给出回执；失败不谎报成功。
func TestPluginToggleAndRemoveActions(t *testing.T) {
	app, fake := newTestApp("plugins")
	fake.plugins = []backend.PluginInfo{{Name: "demo"}, {Name: "other"}}
	app.applyStateSnapshots(stateSnapshots{version: 1, plugins: append([]backend.PluginInfo(nil), fake.plugins...)})

	app.setPluginEnabledAsync("demo", true)
	if len(fake.pluginSet) != 1 || fake.pluginSet[0] != (fakePluginSet{name: "demo", enabled: true}) {
		t.Fatalf("SetPluginEnabled 调用 = %+v", fake.pluginSet)
	}
	if !app.notice.noticeOK || !strings.Contains(app.notice.notice, "已启用插件：demo") {
		t.Errorf("启用回执不符: ok=%v notice=%q", app.notice.noticeOK, app.notice.notice)
	}
	if app.pluginBusy {
		t.Error("操作完成后应复位 pluginBusy")
	}

	app.setPluginEnabledAsync("demo", false)
	if len(fake.pluginSet) != 2 || fake.pluginSet[1].enabled {
		t.Fatalf("停用调用 = %+v", fake.pluginSet)
	}
	if !strings.Contains(app.notice.notice, "已停用插件：demo") {
		t.Errorf("停用回执不符: %q", app.notice.notice)
	}

	app.removePluginAsync("other")
	if len(fake.pluginRemoved) != 1 || fake.pluginRemoved[0] != "other" {
		t.Fatalf("RemovePlugin 调用 = %v", fake.pluginRemoved)
	}
	if !strings.Contains(app.notice.notice, "已移除插件：other") {
		t.Errorf("移除回执不符: %q", app.notice.notice)
	}

	// 后端失败：提示失败原因，不显示成功文案。
	fake.pluginErr = errors.New("磁盘只读")
	app.setPluginEnabledAsync("demo", true)
	if app.notice.noticeOK || !strings.Contains(app.notice.notice, "插件开关保存失败：磁盘只读") {
		t.Errorf("启用失败回执不符: ok=%v notice=%q", app.notice.noticeOK, app.notice.notice)
	}
	app.removePluginAsync("demo")
	if app.notice.noticeOK || !strings.Contains(app.notice.notice, "移除失败：磁盘只读") {
		t.Errorf("移除失败回执不符: ok=%v notice=%q", app.notice.noticeOK, app.notice.notice)
	}
	if app.pluginBusy {
		t.Error("失败后应复位 pluginBusy")
	}
}

// 插件列表快照只在插件页轮询拉取；快照应用后重建启用开关图且指针稳定。
func TestPluginsSnapshotScopedAndTogglesRebuilt(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.plugins = []backend.PluginInfo{{Name: "demo", Enabled: true}}

	sn := app.fetchStateSnapshots("chat")
	if sn.plugins != nil || fake.pluginListCalls != 0 {
		t.Fatalf("非插件页不应拉取插件: plans=%v calls=%d", sn.plugins, fake.pluginListCalls)
	}
	sn = app.fetchStateSnapshots("plugins")
	if len(sn.plugins) != 1 || fake.pluginListCalls != 1 {
		t.Fatalf("插件页应拉取插件: %+v calls=%d", sn.plugins, fake.pluginListCalls)
	}

	app.applyStateSnapshots(stateSnapshots{version: 1, plugins: sn.plugins})
	if len(app.snapshots.plugins) != 1 || !app.snapshots.plugins[0].Enabled {
		t.Fatalf("快照未落地: %+v", app.snapshots.plugins)
	}
	p1 := app.toggles.pluginOn.ptr("demo", false)
	if !*p1 {
		t.Error("开关图应由快照重建为启用")
	}
	if p2 := app.toggles.pluginOn.ptr("demo", false); p2 != p1 {
		t.Error("开关指针应跨帧稳定")
	}
}

// 插件提供的 MCP 服务器在工具页只读展示：标注来源插件与只读说明，
// 不渲染服务器级开关（启停在插件页）。
func TestMCPCardPluginServerReadOnly(t *testing.T) {
	app, _ := newTestApp("tools")
	app.toolPanel.tab = "mcp"
	app.applyStateSnapshots(stateSnapshots{version: 1, mcps: []backend.MCPServerStatus{
		{Name: "user-fs", Enabled: true, Transport: "stdio", Endpoint: "npx"},
		{
			Name: "demo__fetch", Enabled: true, Connected: true, Plugin: "demo",
			Transport: "stdio", Endpoint: "echo", ToolCount: 1,
			ToolNames: []string{"fetch"}, ToolDis: map[string]bool{},
		},
	}})

	tt := ui.NewTester(app.view, 1000, 800)
	for _, want := range []string{
		"插件 · demo",
		"由插件提供：启用/停用与配置修改请在「插件」页操作。",
		"工具：fetch",
	} {
		if !tt.HasText(want) {
			t.Errorf("MCP 卡片缺少文本 %q; texts=%v", want, tt.Texts())
		}
	}
	if _, ok := tt.Find("启用 demo__fetch"); ok {
		t.Error("插件 MCP 服务器不应渲染服务器级开关")
	}
	if _, ok := tt.Find("启用 user-fs"); !ok {
		t.Error("用户 MCP 服务器仍应渲染服务器级开关")
	}
}

// 插件开关提交失败时回滚指针与已提交值，不谎报成功；成功时才更新已提交值。
func TestPluginToggleCommitRollsBackOnFailure(t *testing.T) {
	app, fake := newTestApp("plugins")
	fake.plugins = []backend.PluginInfo{{Name: "demo"}}
	app.applyStateSnapshots(stateSnapshots{version: 1, plugins: append([]backend.PluginInfo(nil), fake.plugins...)})

	p := app.toggles.pluginOn.ptr("demo", false)
	if p == nil || *p {
		t.Fatalf("初始开关应为 false: %v", p)
	}
	*p = true
	fake.pluginErr = errors.New("磁盘只读")
	changed, err := app.toggles.pluginOn.commit("demo", func(on bool) error {
		return app.setPluginEnabledAsync("demo", on)
	})
	if !changed || err == nil {
		t.Errorf("失败提交应返回 changed=true,err!=nil: changed=%v err=%v", changed, err)
	}
	if *p || app.toggles.pluginOn.sent["demo"] {
		t.Errorf("失败后开关指针/已提交值应回滚为 false: ptr=%v sent=%v", *p, app.toggles.pluginOn.sent["demo"])
	}
	if app.notice.noticeOK || !strings.Contains(app.notice.notice, "插件开关保存失败：磁盘只读") {
		t.Errorf("失败回执不符: ok=%v notice=%q", app.notice.noticeOK, app.notice.notice)
	}

	fake.pluginErr = nil
	*p = true
	changed, err = app.toggles.pluginOn.commit("demo", func(on bool) error {
		return app.setPluginEnabledAsync("demo", on)
	})
	if !changed || err != nil {
		t.Errorf("成功提交应返回 changed=true,err=nil: changed=%v err=%v", changed, err)
	}
	if !*p || !app.toggles.pluginOn.sent["demo"] {
		t.Errorf("成功后才更新已提交值: ptr=%v sent=%v", *p, app.toggles.pluginOn.sent["demo"])
	}
	if !app.notice.noticeOK || !strings.Contains(app.notice.notice, "已启用插件：demo") {
		t.Errorf("成功回执不符: ok=%v notice=%q", app.notice.noticeOK, app.notice.notice)
	}
}

// 插件快照内容未变但开关图偏离快照时原地校正值并保持 *bool 指针稳定。
func TestPluginsSnapshotReconcilesTogglePointer(t *testing.T) {
	app, _ := newTestApp("plugins")
	list := []backend.PluginInfo{{Name: "demo", Enabled: false}}
	app.applyStateSnapshots(stateSnapshots{version: 1, plugins: list})
	p := app.toggles.pluginOn.on["demo"]
	if p == nil || *p {
		t.Fatalf("初始开关图不符: %+v", app.toggles.pluginOn)
	}
	*p = true
	app.toggles.pluginOn.sent["demo"] = true
	app.applyStateSnapshots(stateSnapshots{version: 2, plugins: append([]backend.PluginInfo(nil), list...)})
	if got := app.toggles.pluginOn.on["demo"]; got != p {
		t.Error("校正开关值时应保持指针稳定")
	}
	if *p || app.toggles.pluginOn.sent["demo"] {
		t.Errorf("开关图应校正回快照值 false: ptr=%v sent=%v", *p, app.toggles.pluginOn.sent["demo"])
	}
}

// 插件开关失败时回滚到提交前的已提交值，而不是简单取反目标值。
func TestPluginToggleFailureRestoresCommittedValue(t *testing.T) {
	app, fake := newTestApp("plugins")
	fake.plugins = []backend.PluginInfo{{Name: "demo", Enabled: false}}
	app.applyStateSnapshots(stateSnapshots{version: 1, plugins: append([]backend.PluginInfo(nil), fake.plugins...)})

	p := app.toggles.pluginOn.ptr("demo", false)
	fake.pluginErr = errors.New("保存失败")
	if err := app.setPluginEnabledAsync("demo", false); err == nil {
		t.Fatal("后端失败应返回错误")
	}
	if *p || app.toggles.pluginOn.sent["demo"] {
		t.Errorf("失败后应保持已提交的 false: ptr=%v sent=%v", *p, app.toggles.pluginOn.sent["demo"])
	}
}

// 启用插件先弹确认并展示 hooks/MCP 命令；取消回滚开关且不调用后端，确认后才启用。
func TestPluginEnableRequiresConfirm(t *testing.T) {
	app, fake := newTestApp("plugins")
	p := backend.PluginInfo{
		Name:              "demo",
		HookCommands:      []string{"PreToolUse: ./guard.sh"},
		MCPServerCommands: []string{"fetch: echo hi"},
	}
	app.applyStateSnapshots(stateSnapshots{version: 1, plugins: []backend.PluginInfo{p}})
	ptr := app.toggles.pluginOn.ptr("demo", false)
	commitEnable := func() (bool, error) {
		*ptr = true
		return app.toggles.pluginOn.commit("demo", func(on bool) error {
			if !on {
				return app.setPluginEnabledAsync("demo", false)
			}
			return app.requestPluginEnable(p)
		})
	}

	changed, err := commitEnable()
	if !changed || err != nil {
		t.Fatalf("启用提交状态不符: changed=%v err=%v", changed, err)
	}
	if app.confirm.pending == nil || !app.confirm.open {
		t.Fatal("启用插件应弹出确认弹窗")
	}
	for _, want := range []string{"启用插件 demo", "PreToolUse: ./guard.sh", "fetch: echo hi", "外部进程"} {
		if !strings.Contains(app.confirm.pending.title+"\n"+app.confirm.pending.body, want) {
			t.Errorf("确认弹窗缺少 %q: %+v", want, app.confirm.pending)
		}
	}
	if len(fake.pluginSet) != 0 {
		t.Errorf("确认前不应调用后端: %+v", fake.pluginSet)
	}
	if !app.pluginBusy {
		t.Error("确认期间应保持 pluginBusy")
	}

	// 取消：指针/已提交值回滚为 false，不调用后端。
	app.resolveConfirm(false)
	if app.confirm.pending != nil || app.pluginBusy {
		t.Errorf("取消后状态未复位: confirm=%+v busy=%v", app.confirm.pending, app.pluginBusy)
	}
	if *ptr || app.toggles.pluginOn.sent["demo"] {
		t.Errorf("取消后开关应回滚 false: ptr=%v sent=%v", *ptr, app.toggles.pluginOn.sent["demo"])
	}
	if len(fake.pluginSet) != 0 {
		t.Errorf("取消不应调用 SetPluginEnabled: %+v", fake.pluginSet)
	}

	// 再次启用并确认：后端收到 true，成功后回执并复位 busy。
	if _, err := commitEnable(); err != nil {
		t.Fatalf("再次提交失败: %v", err)
	}
	app.resolveConfirm(true)
	if len(fake.pluginSet) != 1 || fake.pluginSet[0] != (fakePluginSet{name: "demo", enabled: true}) {
		t.Fatalf("确认后 SetPluginEnabled 调用 = %+v", fake.pluginSet)
	}
	if *ptr != true || !app.toggles.pluginOn.sent["demo"] {
		t.Errorf("启用成功后开关应保持 true: ptr=%v sent=%v", *ptr, app.toggles.pluginOn.sent["demo"])
	}
	if app.pluginBusy || !app.notice.noticeOK || !strings.Contains(app.notice.notice, "已启用插件：demo") {
		t.Errorf("启用回执不符: busy=%v ok=%v notice=%q", app.pluginBusy, app.notice.noticeOK, app.notice.notice)
	}
}

// 本地插件变更后，版本低于本地变更水印的在途旧快照不得把开关/插件列表打回旧值。
func TestStalePluginSnapshotIgnoredAfterLocalMutation(t *testing.T) {
	app, _ := newTestApp("plugins")
	oldList := []backend.PluginInfo{{Name: "demo", Enabled: false}}
	app.applyStateSnapshots(stateSnapshots{version: 10, plugins: oldList})
	ptr := app.toggles.pluginOn.ptr("demo", false)
	*ptr = true
	app.toggles.pluginOn.sent["demo"] = true
	// 模拟本地启停已在后端提交，服务端版本推进到 11。
	app.domains.plugins.markCommitted(11)
	app.applyStateSnapshots(stateSnapshots{
		version: 10, plugins: []backend.PluginInfo{{Name: "demo", Enabled: false}},
	})
	if !*ptr || !app.toggles.pluginOn.sent["demo"] {
		t.Errorf("旧版本插件快照不应回滚本地开关: ptr=%v sent=%v", *ptr, app.toggles.pluginOn.sent["demo"])
	}
	// 版本 >= 11 的快照反映后端已提交状态，正常采信并清除水印。
	app.applyStateSnapshots(stateSnapshots{
		version: 11, plugins: []backend.PluginInfo{{Name: "demo", Enabled: false}},
	})
	if *ptr {
		t.Error("足够新版本快照应把开关校正为后端状态")
	}
}

// 旧子代理/旧会话快照不得覆盖本地保存或新建会话后的状态。
func TestStaleSubagentAndSessionSnapshotsIgnored(t *testing.T) {
	app, _ := newTestApp("subagents")
	app.applyStateSnapshots(stateSnapshots{version: 10, subagents: []backend.SubagentDef{{Name: "old"}}})
	app.domains.subagents.markCommitted(11)
	app.snapshots.subagents = []backend.SubagentDef{{Name: "new"}}
	app.applyStateSnapshots(stateSnapshots{version: 10, subagents: []backend.SubagentDef{{Name: "old"}}})
	if len(app.snapshots.subagents) != 1 || app.snapshots.subagents[0].Name != "new" {
		t.Errorf("旧子代理快照不应覆盖本地保存: %+v", app.snapshots.subagents)
	}

	app.session.sessionID = "s2"
	app.session.sessions = []backend.SessionMeta{{ID: "s2"}}
	app.domains.session.markCommitted(21)
	app.applyStateSnapshots(stateSnapshots{
		version: 20, sessions: []backend.SessionMeta{{ID: "s1"}}, sessionID: "s1",
	})
	if app.session.sessionID != "s2" || len(app.session.sessions) != 1 || app.session.sessions[0].ID != "s2" {
		t.Errorf("旧会话快照不应切回旧会话: id=%q sessions=%+v", app.session.sessionID, app.session.sessions)
	}
}
