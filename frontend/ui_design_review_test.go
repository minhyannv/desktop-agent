package frontend

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"desktop-agent/backend"
)

// countingPrefsBackend 包装 Backend 记录偏好/开关类写接口的调用次数并可注入失败，
// 用于验证「渲染期零写副作用、用户事件触发异步落盘、失败回滚」契约。
type countingPrefsBackend struct {
	Backend
	themeCalls int
	swCalls    int
	tzCalls    int
	toolCalls  int
	swErr      error
	toolErr    error
}

func (b *countingPrefsBackend) SetTheme(theme string) error {
	b.themeCalls++
	return b.Backend.SetTheme(theme)
}

func (b *countingPrefsBackend) SetSensitiveWordEnabled(on bool) error {
	b.swCalls++
	if b.swErr != nil {
		return b.swErr
	}
	return b.Backend.SetSensitiveWordEnabled(on)
}

func (b *countingPrefsBackend) SetTimezone(name string) error {
	b.tzCalls++
	return b.Backend.SetTimezone(name)
}

func (b *countingPrefsBackend) SetToolEnabled(name string, on bool) error {
	b.toolCalls++
	if b.toolErr != nil {
		return b.toolErr
	}
	return b.Backend.SetToolEnabled(name, on)
}

// 超长权限命令在较矮窗口中：详情截断到 16KB 且为合法 UTF-8；底部按钮不被挤出，可直接点击结算并投递决定。
func TestPermissionDialogLongCommandActionsReachable(t *testing.T) {
	app, _ := newTestApp("chat")
	marker := "TAIL_MARKER_MUST_BE_CLIPPED"
	cmd := strings.Repeat(" echo 你好世界;", 3000) + marker
	ch := make(chan backend.PermissionDecision, 1)
	app.perm.pending = &backend.PermissionRequest{
		Tool:           "bash",
		Reason:         "run command",
		SessionAllowed: true,
		Input:          map[string]any{"command": cmd},
	}
	app.perm.result = ch
	app.perm.open = true

	detail := permInputDetail(app.perm.pending)
	if len(detail) > 16*1024+64 {
		t.Fatalf("permInputDetail 未按上限截断: len=%d", len(detail))
	}
	if !utf8.ValidString(detail) {
		t.Fatal("截断后的详情不是合法 UTF-8（可能在多字节字符中间截断）")
	}
	if strings.Contains(detail, marker) || !strings.Contains(detail, "内容过长已截断显示") {
		t.Fatal("超长详情应截掉尾部并给出截断提示")
	}

	tt := ui.NewTester(app.view, 1000, 480)
	expectLabel(t, tt, "拒绝", true)
	expectLabel(t, tt, "本会话允许", true)
	expectLabel(t, tt, "允许一次", true)
	if err := tt.Click("允许一次"); err != nil {
		t.Fatalf("超长内容下「允许一次」必须可点击: %v", err)
	}
	select {
	case dec := <-ch:
		if dec != backend.PermissionAllowOnce {
			t.Fatalf("权限决定 = %v, want AllowOnce", dec)
		}
	default:
		t.Fatal("点击允许一次后应向等待中的回合投递决定")
	}
	if app.perm.pending != nil {
		t.Fatal("结算后 pending 应清空")
	}
}

// 设置关闭按钮遇未保存表单草稿：弹一次确认且不先卸载设置；取消确认后后续帧不会循环重弹；确认放弃后关闭。
func TestSettingsDirtyCloseButtonConfirmOnce(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg.Models = []backend.ModelEntry{{Name: "m1", BaseURL: "https://x", APIKey: "k"}}
	fake.cfg.ActiveModel = "m1"
	app.openSettings()
	_ = renderChatView(app, 1000, 760)

	app.settings.draft.models[0].name = "changed-name"
	if !app.settingsDirty() {
		t.Fatal("修改模型草稿后应为 dirty")
	}
	tt := ui.NewTester(app.view, 1000, 760)
	if err := tt.Click("关闭"); err != nil {
		t.Fatalf("点击设置关闭按钮: %v", err)
	}
	if !app.settings.open || !app.confirm.open || app.confirm.pending == nil {
		t.Fatalf("dirty 关闭应保留设置并弹确认: open=%v confirm=%v", app.settings.open, app.confirm.open)
	}

	app.resolveConfirm(false)
	for i := 0; i < 3; i++ {
		_ = renderChatView(app, 1000, 760)
		if app.confirm.open || app.confirm.pending != nil {
			t.Fatalf("取消放弃修改后第 %d 帧不应再次自动弹确认", i+1)
		}
		if !app.settings.open {
			t.Fatal("取消放弃修改后设置应保持打开")
		}
	}

	// 再次关闭并确认放弃：真正关闭设置。
	tt = ui.NewTester(app.view, 1000, 760)
	if err := tt.Click("关闭"); err != nil {
		t.Fatalf("再次点击关闭: %v", err)
	}
	app.resolveConfirm(true)
	if app.settings.open {
		t.Fatal("确认放弃后设置应关闭")
	}

	// 重新打开（丢弃未保存草稿重建为配置值），干净状态点关闭直接关、不弹确认。
	app.openSettings()
	_ = renderChatView(app, 1000, 760)
	if app.settingsDirty() {
		t.Fatal("重新打开设置后草稿应从已保存配置初始化，不应 dirty")
	}
	tt = ui.NewTester(app.view, 1000, 760)
	if err := tt.Click("关闭"); err != nil {
		t.Fatalf("干净状态点击关闭: %v", err)
	}
	if app.settings.open || app.confirm.open {
		t.Fatal("干净状态点击关闭应直接关闭且不弹确认")
	}
}

// 即时控件只在用户拨动时写后端，渲染期间零写入；保存成功后不残留 dirty；失败回滚控件值。
func TestInstantControlsSaveOnUserActionOnly(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg.SensitiveWordEnabled = false
	fake.cfg.Theme = "system"
	cb := &countingPrefsBackend{Backend: app.backend}
	app.backend = cb
	app.settings.swDraft = false
	app.settings.baseline.sensitiveWord = false
	app.settings.baseline.theme = "system"

	// 审批与安全分组渲染多次不应触发任何 Set 写调用，且该组已无「保存」按钮。
	app.settings.open = true
	app.settings.loaded = true
	app.settings.tab = 4
	for i := 0; i < 3; i++ {
		_ = renderChatView(app, 1000, 760)
	}
	if cb.swCalls != 0 || cb.tzCalls != 0 || cb.themeCalls != 0 {
		t.Fatalf("渲染期间不应写偏好设置: sw=%d tz=%d theme=%d", cb.swCalls, cb.tzCalls, cb.themeCalls)
	}
	expectLabel(t, ui.NewTester(app.view, 1000, 760), "保存", false)

	// 打开敏感词：成功落盘且不 dirty。
	app.settings.swDraft = true
	app.saveSensitiveWord()
	if cb.swCalls != 1 || !app.settings.swStatusOK {
		t.Fatalf("敏感词开关应保存成功: calls=%d status=%q", cb.swCalls, app.settings.swStatus)
	}
	if app.settingsDirty() {
		t.Fatal("敏感词即时保存成功后不应 dirty")
	}

	// 再关闭但写盘失败：回滚到之前已保存的 true。
	cb.swErr = errTestStub("disk full")
	app.settings.swDraft = false
	app.saveSensitiveWord()
	if !app.settings.swDraft {
		t.Fatal("写盘失败后 swDraft 应回滚到上次已保存值 true")
	}
	if app.settings.swStatusOK {
		t.Fatal("保存失败应给出失败状态")
	}
}

type errTestStub string

func (e errTestStub) Error() string { return string(e) }

// 工具开关：渲染工具页不写后端；点击 Switch（按 Label 定位）后才触发后台保存。
func TestToolTogglePersistsOnSwitchClickNotRender(t *testing.T) {
	app, fake := newTestApp("tools")
	fake.tools = []backend.ToolInfo{{Name: "bash", Description: "Run shell", Enabled: true}}
	app.applyStateSnapshots(stateSnapshots{version: 1, tools: fake.tools})
	cb := &countingPrefsBackend{Backend: app.backend}
	app.backend = cb

	for i := 0; i < 3; i++ {
		_ = renderChatView(app, 1200, 800)
	}
	if cb.toolCalls != 0 {
		t.Fatalf("渲染工具页不应调用 SetToolEnabled，calls=%d", cb.toolCalls)
	}

	tt := ui.NewTester(app.view, 1200, 800)
	if err := tt.Click("启用 bash"); err != nil {
		t.Fatalf("点击工具开关失败: %v", err)
	}
	if cb.toolCalls != 1 {
		t.Fatalf("点击开关后应异步调用一次 SetToolEnabled，calls=%d", cb.toolCalls)
	}
	if app.toggles.toolOn.isPending("bash") {
		t.Fatal("同步测试路径下异步保存完成后 pending 应清零")
	}
	if app.toggles.toolOn.sent["bash"] != false {
		t.Fatalf("工具开关 sent 应同步为 false，got %v", app.toggles.toolOn.sent["bash"])
	}
}

// 插件卡片里的 MCP 入口点击后跳到工具页 MCP 分组并按插件名过滤。
func TestPluginMCPJumpToStatusTab(t *testing.T) {
	app, fake := newTestApp("plugins")
	p := backend.PluginInfo{Name: "alpha", MCPServers: []string{"fetch"}, MCPServerCommands: []string{"fetch: npx -y fetch"}}
	fake.plugins = []backend.PluginInfo{p}
	app.applyStateSnapshots(stateSnapshots{version: 1, plugins: []backend.PluginInfo{p}})
	_ = renderChatView(app, 1200, 800)

	tt := ui.NewTester(app.view, 1200, 800)
	if err := tt.Click("查看连接状态"); err != nil {
		t.Fatalf("点击「查看连接状态」失败: %v", err)
	}
	if app.nav != "tools" || app.toolPanel.tab != "mcp" || app.lists.mcpSearch != "alpha" {
		t.Fatalf("跳转状态不符: nav=%q tab=%q search=%q", app.nav, app.toolPanel.tab, app.lists.mcpSearch)
	}
}
