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
	app.applyStateSnapshots(stateSnapshots{seq: 1, plugins: []backend.PluginInfo{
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
	app.applyStateSnapshots(stateSnapshots{seq: 1, plugins: append([]backend.PluginInfo(nil), fake.plugins...)})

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

	app.applyStateSnapshots(stateSnapshots{seq: 1, plugins: sn.plugins})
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
	app.applyStateSnapshots(stateSnapshots{seq: 1, mcps: []backend.MCPServerStatus{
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
