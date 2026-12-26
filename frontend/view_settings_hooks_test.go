package frontend

import (
	"reflect"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"desktop-agent/backend"
)

// TestParseHookDraft 覆盖表单草稿到后端配置的转换：
// 去空白、参数按 shell 风格切分、默认值回填与各类非法输入拦截。
func TestParseHookDraft(t *testing.T) {
	got, err := parseHookDraft(hookDraft{
		event:     " PreToolUse ",
		command:   " /bin/echo ",
		args:      `-n "a b"`,
		matcher:   " bash ",
		shell:     true,
		onFailure: backend.ScriptHookFailureAllow,
		timeout:   " 30 ",
	})
	if err != nil {
		t.Fatalf("合法草稿不应报错：%v", err)
	}
	want := backend.ScriptHookConfig{
		Event:          "PreToolUse",
		Command:        "/bin/echo",
		Args:           []string{"-n", "a b"},
		Matcher:        "bash",
		Shell:          true,
		OnFailure:      backend.ScriptHookFailureAllow,
		TimeoutSeconds: 30,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseHookDraft = %+v, want %+v", got, want)
	}

	// 空失败策略取默认 block；空超时保持 0（后端按默认 10 处理）；通配 matcher 原样保留。
	got, err = parseHookDraft(hookDraft{event: "Stop", command: "echo", matcher: "*"})
	if err != nil {
		t.Fatalf("最小草稿不应报错：%v", err)
	}
	if got.OnFailure != backend.ScriptHookFailureBlock || got.TimeoutSeconds != 0 ||
		got.Matcher != "*" || len(got.Args) != 0 {
		t.Errorf("默认值填充异常：%+v", got)
	}

	bad := map[string]hookDraft{
		"空事件":   {event: " ", command: "echo"},
		"空命令":   {event: "Stop", command: "  "},
		"非法正则":  {event: "PreToolUse", command: "echo", matcher: "(["},
		"未知策略":  {event: "Stop", command: "echo", onFailure: "drop"},
		"超时为零":  {event: "Stop", command: "echo", timeout: "0"},
		"超时负数":  {event: "Stop", command: "echo", timeout: "-1"},
		"超时超限":  {event: "Stop", command: "echo", timeout: "301"},
		"超时非数字": {event: "Stop", command: "echo", timeout: "abc"},
	}
	for name, d := range bad {
		if _, err := parseHookDraft(d); err == nil {
			t.Errorf("%s 应返回校验错误：%+v", name, d)
		}
	}
}

// TestHookSettingsAddEditDelete 覆盖 hooks 设置页的新增/编辑/删除、
// 本地校验拦截、后端写盘失败保留草稿以及成功后的快照回填。
func TestHookSettingsAddEditDelete(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.hooks = []backend.ScriptHookConfig{{
		Event: "PreToolUse", Command: "echo", Args: []string{"a b"},
		Matcher: "bash", OnFailure: "block", TimeoutSeconds: 10,
	}}
	app.initCfgDraft(fake.cfg)
	if len(app.settings.hooksDraft) != 1 || app.settings.hooksDraft[0].Command != "echo" {
		t.Fatalf("草稿未从后端回填：%+v", app.settings.hooksDraft)
	}
	if app.settings.hookEditing || app.settings.hookAddOpen {
		t.Fatal("初始应无新增/编辑表单展开")
	}

	// 新增：合法草稿追加并回填，表单收起，回执成功。
	app.settings.hookAddOpen = true
	app.settings.hookAdd = hookDraft{
		event: "Stop", command: " /bin/stop ", args: "--flag",
		onFailure: "allow", timeout: "20",
	}
	app.submitHookAdd()
	if !app.settings.hooksStatusOK || len(fake.hookSet) != 1 {
		t.Fatalf("新增应成功并调用后端：status=%q ok=%v calls=%d",
			app.settings.hooksStatus, app.settings.hooksStatusOK, len(fake.hookSet))
	}
	if len(fake.hooks) != 2 || fake.hooks[1].Command != "/bin/stop" ||
		fake.hooks[1].OnFailure != "allow" || fake.hooks[1].TimeoutSeconds != 20 ||
		!reflect.DeepEqual(fake.hooks[1].Args, []string{"--flag"}) {
		t.Errorf("新增配置未正确落盘：%+v", fake.hooks)
	}
	if app.settings.hookAddOpen || app.settings.hookAddErr != "" || len(app.settings.hooksDraft) != 2 {
		t.Errorf("新增成功后表单应收起并回填：open=%v err=%q draft=%d",
			app.settings.hookAddOpen, app.settings.hookAddErr, len(app.settings.hooksDraft))
	}

	// 新增校验失败：本地拦截，保留表单与错误，不调用后端。
	app.settings.hookAddOpen = true
	app.settings.hookAdd = hookDraft{event: "Stop", command: "  "}
	app.submitHookAdd()
	if app.settings.hookAddErr == "" || len(fake.hookSet) != 1 || !app.settings.hookAddOpen {
		t.Errorf("非法新增应就地报错并保留表单：err=%q calls=%d open=%v",
			app.settings.hookAddErr, len(fake.hookSet), app.settings.hookAddOpen)
	}

	// 编辑第一条：草稿按配置回填，保存后替换并收起编辑态。
	app.startHookEdit(0)
	if !app.settings.hookEditing || app.settings.hookEditIdx != 0 ||
		app.settings.hookEdit.command != "echo" || app.settings.hookEdit.matcher != "bash" ||
		app.settings.hookEdit.args != `"a b"` {
		t.Errorf("编辑草稿回填异常：%+v editing=%v idx=%d",
			app.settings.hookEdit, app.settings.hookEditing, app.settings.hookEditIdx)
	}
	app.settings.hookEdit.command = "/bin/new"
	app.settings.hookEdit.timeout = "30"
	app.submitHookEdit()
	if !app.settings.hooksStatusOK || app.settings.hookEditing || len(fake.hookSet) != 2 {
		t.Fatalf("编辑保存应成功并收起：status=%q editing=%v calls=%d",
			app.settings.hooksStatus, app.settings.hookEditing, len(fake.hookSet))
	}
	if fake.hooks[0].Command != "/bin/new" || fake.hooks[0].TimeoutSeconds != 30 {
		t.Errorf("编辑结果未落盘：%+v", fake.hooks)
	}

	// 写盘失败：编辑态与草稿保留，就地报错，后端列表不变。
	fake.cfgReadOnly = true
	app.startHookEdit(0)
	app.settings.hookEdit.command = "/bin/readonly"
	app.submitHookEdit()
	if app.settings.hookEditErr == "" || !app.settings.hookEditing || app.settings.hooksStatus != "" {
		t.Errorf("写盘失败应保留编辑态并报错：err=%q editing=%v status=%q",
			app.settings.hookEditErr, app.settings.hookEditing, app.settings.hooksStatus)
	}
	if fake.hooks[0].Command != "/bin/new" {
		t.Errorf("写盘失败不应改变后端配置：%+v", fake.hooks)
	}

	// 删除写盘失败：给出失败回执，草稿列表不变。
	app.deleteHook(1)
	if app.settings.hooksStatusOK || !strings.Contains(app.settings.hooksStatus, "删除失败") ||
		len(app.settings.hooksDraft) != 2 {
		t.Errorf("删除失败回执异常：status=%q ok=%v draft=%d",
			app.settings.hooksStatus, app.settings.hooksStatusOK, len(app.settings.hooksDraft))
	}

	// 恢复写盘后删除成功：列表回填、编辑态收起。
	fake.cfgReadOnly = false
	app.deleteHook(1)
	if !app.settings.hooksStatusOK || len(fake.hooks) != 1 || len(app.settings.hooksDraft) != 1 ||
		app.settings.hookEditing {
		t.Errorf("删除应成功并回填：status=%q ok=%v hooks=%d draft=%d editing=%v",
			app.settings.hooksStatus, app.settings.hooksStatusOK, len(fake.hooks),
			len(app.settings.hooksDraft), app.settings.hookEditing)
	}
	if fake.hooks[0].Event != "PreToolUse" || fake.hooks[0].Command != "/bin/new" {
		t.Errorf("删除应保留第一条：%+v", fake.hooks)
	}
}

// TestHooksPanelRendersInAssistantSettings 验证设置页「工具与服务」分组展示脚本 Hooks
// 卡片、已有 hook 摘要，且点击「新增 Hook」可展开表单。
func TestHooksPanelRendersInAssistantSettings(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.hooks = []backend.ScriptHookConfig{{Event: "PreToolUse", Command: "echo", Args: []string{"hello"}}}
	app.openSettings()

	tt := ui.NewTester(app.view, 1000, 800)
	if err := tt.Click("工具与服务"); err != nil {
		t.Fatalf("点击工具与服务分组：%v", err)
	}
	expectLabel(t, tt, "脚本 Hooks", true)
	expectLabel(t, tt, "新增 Hook", true)
	expectLabel(t, tt, "PreToolUse", true)
	expectLabel(t, tt, "echo hello", true)
	expectLabel(t, tt, "⋯", true)
	expectLabel(t, tt, "编辑", false) // 低频操作收进「⋯」菜单
	expectLabel(t, tt, "删除", false)
	expectLabel(t, tt, "新增 Hook", true)

	if err := tt.Click("新增 Hook"); err != nil {
		t.Fatalf("点击新增 Hook：%v", err)
	}
	if !app.settings.hookAddOpen {
		t.Fatal("点击后应展开新增表单")
	}
	expectLabel(t, tt, "编辑 Hook", false)
	expectLabel(t, tt, "事件", true)
	expectLabel(t, tt, "命令", true)
	expectLabel(t, tt, "失败策略", true)
}
