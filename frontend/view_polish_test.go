package frontend

import (
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/components/chat"

	"desktop-agent/backend"
)

func expectLabel(t *testing.T, tt *ui.Tester, text string, want bool) {
	t.Helper()
	_, ok := tt.Find(text)
	if ok != want {
		t.Fatalf("Find(%q) = %v, want %v; texts=%v", text, ok, want, tt.Texts())
	}
}

func TestWorkspaceSidebarHandlesManyWorkspaces(t *testing.T) {
	app, _ := newTestApp("chat")
	for i := 0; i < 30; i++ {
		app.workspace.list = append(app.workspace.list, backend.Workspace{
			ID:   "ws-long-" + string(rune('a'+i%26)),
			Name: strings.Repeat("x", 20) + string(rune('0'+i%10)),
			Path: "/very/long/path/to/recent/dir/" + strings.Repeat("y", 20) + "/" + string(rune('a'+i%26)),
		})
	}
	nav := ui.NewTester(app.leftNav, 320, 700)
	expectLabel(t, nav, "添加工作区", true)
	expectLabel(t, nav, app.workspace.list[1].Name, true)
}

func TestWorkspaceBase(t *testing.T) {
	cases := map[string]string{
		"":                       "未选择",
		"/work/a":                "a",
		"/work/a/":               "a",
		"/":                      "/",
		`C:\Users\me\project`:    "project",
		`C:\`:                    "C:",
		"/home/user/my project/": "my project",
	}
	for in, want := range cases {
		if got := workspaceBase(in); got != want {
			t.Errorf("workspaceBase(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSidebarUsesCollaborationHeadingAndMeaningfulBadges(t *testing.T) {
	app, _ := newTestApp("chat")
	app.workspace.list = []backend.Workspace{{ID: "ws-1", Name: "demo", Path: "/work/demo"}}
	app.cron.jobs = []backend.CronJob{{ID: "j1"}, {ID: "j2"}, {ID: "j3"}, {ID: "j4"}, {ID: "j5"}, {ID: "j6"}, {ID: "j7"}}
	app.cron.running = map[string]bool{"j1": true, "j2": true, "j3": true}
	app.snapshots.tools = []backend.ToolInfo{
		{Name: "bash", Enabled: true}, {Name: "read_file", Enabled: true}, {Name: "glob", Enabled: true},
		{Name: "grep", Enabled: true}, {Name: "ls", Enabled: true},
	}
	app.snapshots.skills = []backend.SkillEntry{
		{Name: "s1", Enabled: true}, {Name: "s2", Enabled: true}, {Name: "s3", Enabled: true},
		{Name: "s4", Enabled: true}, {Name: "s5", Enabled: true}, {Name: "s6", Enabled: true},
	}
	app.snapshots.mcps = []backend.MCPServerStatus{
		{Name: "m1", LastError: "超时"}, {Name: "m2", LastError: "拒绝连接"},
		{Name: "m3", Connected: true}, {Name: "m4", Connected: true},
	}
	for i := 0; i < 9; i++ {
		app.snapshots.userCommands = append(app.snapshots.userCommands, backend.UserCommandInfo{Name: "cmd"})
	}

	nav := ui.NewTester(app.leftNav, 320, 640)
	expectLabel(t, nav, "工作区", true)
	foundAdd := false
	for _, info := range nav.AccessAll() {
		if strings.Contains(info.Name+" "+info.Description, "添加工作区") {
			foundAdd = true
		}
	}
	if !foundAdd {
		t.Fatal("侧栏顶部应有添加工作区按钮")
	}
	expectLabel(t, nav, "demo", true)
	expectLabel(t, nav, "自动化", false)
	for _, label := range []string{"定时任务", "工具", "技能", "插件", "子代理", "人格", "记忆", "指令"} {
		expectLabel(t, nav, label, true)
	}
	// 工作区/任务列表是最常用入口，放在最上方；全局菜单在其下方并用标题/分隔线明确区分。
	wsRect, _ := nav.Find("工作区")
	cmdRect, _ := nav.Find("指令")
	if wsRect.Y >= cmdRect.Y {
		t.Errorf("工作区应位于全局菜单上方: 工作区=%+v 指令=%+v", wsRect, cmdRect)
	}
	expectLabel(t, nav, "命令", false)
	expectLabel(t, nav, "工作目录", false)
	// 只显示运行中的定时任务数；工具、技能等配置项和连接失败的 MCP 均不占徽标。
	expectLabel(t, nav, "3", true)
	expectLabel(t, nav, "2", false)
	for _, absent := range []string{"2", "4", "5", "6", "7", "9"} {
		expectLabel(t, nav, absent, false)
	}
}

// 设置是弹窗动作而非页面菜单：固定在侧栏导航底部并带分隔线，不参与页面选中态。
func TestSidebarSeparatesSettingsActionFromNavigation(t *testing.T) {
	app, _ := newTestApp("chat")
	nav := ui.NewTester(app.leftNav, 320, 640)
	r, ok := nav.Find("设置")
	if !ok {
		t.Fatalf("侧栏底部应有设置入口，texts=%v", nav.Texts())
	}
	toolRect, okTool := nav.Find("工具")
	if !okTool {
		t.Fatal("导航栏应有工具入口")
	}
	if r.Y <= toolRect.Y {
		t.Errorf("设置入口应固定在导航栏底部: settings=%+v tool=%+v", r, toolRect)
	}
	if err := nav.Click("设置"); err != nil {
		t.Fatalf("点击设置入口: %v", err)
	}
	if !app.settings.open {
		t.Fatal("点击设置入口应打开设置弹窗")
	}
	if app.nav != "chat" {
		t.Errorf("打开设置不应切换当前导航页: nav=%q", app.nav)
	}
}

// 上下文占用不再独占输入框下方一行，而是作为紧凑环塞进 Composer 尾槽、
// 紧挨发送按钮左侧；精确 token、上下文窗口大小与百分比放到悬浮提示和点击弹层里。
func TestContextMeterInlineBeforeSend(t *testing.T) {
	app, _ := newTestApp("chat")
	app.chat.ctxUsage = backend.ContextUsage{Tokens: 12340, ContextWindow: 65536, Percent: 25}
	label := "上下文 ~12.3k / 64k tokens（25%）"
	tt := ui.NewTester(app.view, 900, 700)
	meter, ok := tt.Find(label)
	if !ok {
		t.Fatalf("应渲染上下文占用环，texts=%v", tt.Texts())
	}
	send, ok := tt.Find("发送")
	if !ok {
		t.Fatalf("应渲染发送按钮，texts=%v", tt.Texts())
	}
	if meter.W > 40 || meter.H > 24 {
		t.Errorf("上下文占用应是紧凑控件而不是整行状态条: rect=%+v", meter)
	}
	if meter.X+meter.W > send.X {
		t.Errorf("上下文占用应在发送按钮左侧: meter=%+v send=%+v", meter, send)
	}
	if gap := send.X - meter.X - meter.W; gap < 0 || gap > 12 {
		t.Errorf("上下文占用与发送按钮间距异常: gap=%.1f", gap)
	}
	if dy := (meter.Y + meter.H/2) - (send.Y + send.H/2); dy < -1 || dy > 1 {
		t.Errorf("上下文占用应与发送按钮同一行对齐: meter=%+v send=%+v", meter, send)
	}

	if err := tt.Click(label); err != nil {
		t.Fatalf("点击上下文占用环: %v", err)
	}
	tt = ui.NewTester(app.view, 900, 700)
	expectLabel(t, tt, "上下文占用", true)
	expectLabel(t, tt, "~12.3k / 64k tokens（25%）", true)

	app.chat.ctxMeter.Open = false
	app.chat.compactingNow = true
	tt = ui.NewTester(app.view, 900, 700)
	expectLabel(t, tt, "正在压缩上下文… 上下文 ~12.3k / 64k tokens（25%）", true)
}

// 新会话尚未产生上下文占用时，输入框也应一直显示上下文占用环与窗口大小。
func TestContextMeterAlwaysVisibleOnNewSession(t *testing.T) {
	app, _ := newTestApp("chat")
	app.chat.ctxUsage = backend.ContextUsage{}
	tt := ui.NewTester(app.view, 900, 700)
	if _, ok := tt.Find("上下文 0 / 64k tokens（0%）"); !ok {
		t.Fatalf("新会话也应显示上下文占用环，texts=%v", tt.Texts())
	}
	app.chat.ctxMeter.Open = true
	tt = ui.NewTester(app.view, 900, 700)
	expectLabel(t, tt, "0 / 64k tokens（0%）", true)
}

// 模型选择器只展示模型名称/能力，不再重复展示上下文窗口大小（该信息归属上下文占用环）。
func TestModelPickerDoesNotShowContextWindow(t *testing.T) {
	app, _ := newTestApp("chat")
	app.model.models = []backend.ModelEntry{{Name: "m1", Vision: true, ContextWindow: 65536}}
	app.model.defaultModel = "m1"
	app.model.activeModel = "m1"
	tt := ui.NewTester(app.view, 900, 700)
	if err := tt.Click("模型：m1 · 默认"); err != nil {
		t.Fatalf("点击模型选择器: %v", err)
	}
	tt = ui.NewTester(app.view, 900, 700)
	if tt.HasText("64k · 视觉") || tt.HasText("64k视觉") {
		t.Errorf("模型选择器不应展示上下文窗口，texts=%v", tt.Texts())
	}
	if !tt.HasText("视觉") {
		t.Errorf("模型选择器应保留能力标识，texts=%v", tt.Texts())
	}
}

func TestNoticeToastDoesNotShiftLayout(t *testing.T) {
	app, _ := newTestApp("chat")
	before := ui.NewTester(app.view, 1000, 700)
	r0, ok := before.Find("对话")
	if !ok {
		t.Fatalf("对话页应正常渲染，texts=%v", before.Texts())
	}

	app.showNotice("已保存测试配置", true)
	after := ui.NewTester(app.view, 1000, 700)
	r1, ok := after.Find("对话")
	if !ok {
		t.Fatalf("提示出现后页面仍应正常渲染，texts=%v", after.Texts())
	}
	if r0.X != r1.X || r0.Y != r1.Y || r0.H != r1.H {
		t.Errorf("悬浮提示不应占布局并推动页面：before=%+v after=%+v", r0, r1)
	}
	expectLabel(t, after, "已保存测试配置", true)
}

func TestMCPAddDialogAndServersFilter(t *testing.T) {
	app, _ := newTestApp("tools")
	app.toolPanel.tab = "mcp"
	tt := ui.NewTester(app.view, 1000, 740)
	expectLabel(t, tt, "新增 MCP 服务器", false)
	expectLabel(t, tt, "添加", false)

	// 空态由「添加服务器」打开新增弹窗；有服务器时入口与搜索框同行。
	if err := tt.Click("添加服务器"); err != nil {
		t.Fatalf("点击添加服务器: %v", err)
	}
	if !app.toolPanel.addOpen {
		t.Fatal("点击添加服务器应打开新增弹窗")
	}
	tt = ui.NewTester(app.view, 1000, 740)
	expectLabel(t, tt, "新增 MCP 服务器", true)
	expectLabel(t, tt, "添加", true)
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("点击取消: %v", err)
	}
	if app.toolPanel.addOpen {
		t.Fatal("点击取消应关闭新增弹窗")
	}

	app.snapshots.mcps = []backend.MCPServerStatus{
		{Name: "filesystem", Transport: "stdio", Endpoint: "npx server-fs", Enabled: true, Connected: true, ToolCount: 2, ToolNames: []string{"read_file", "write_file"}},
		{Name: "remote", Transport: "http", Endpoint: "http://example.test/mcp", Enabled: false},
	}
	tt = ui.NewTester(app.view, 1000, 740)
	expectLabel(t, tt, "filesystem", true)
	expectLabel(t, tt, "npx server-fs", true)
	expectLabel(t, tt, "remote", true)
	expectLabel(t, tt, "新增", true)
	// 传输协议（含 stdio）与端点含义标签都应展示。
	expectLabel(t, tt, "stdio", true)
	expectLabel(t, tt, "HTTP", true)
	expectLabel(t, tt, "命令", true)
	expectLabel(t, tt, "地址", true)

	app.lists.mcpSearch = "remote"
	tt = ui.NewTester(app.view, 1000, 740)
	expectLabel(t, tt, "remote", true)
	expectLabel(t, tt, "filesystem", false)

	app.lists.mcpSearch = "no-such-server"
	tt = ui.NewTester(app.view, 1000, 740)
	expectLabel(t, tt, "没有匹配的 MCP 服务器", true)
	if err := tt.Click("清空搜索"); err != nil {
		t.Fatalf("点击清空搜索: %v", err)
	}
	if app.lists.mcpSearch != "" {
		t.Errorf("清空搜索后搜索词 = %q, want 空", app.lists.mcpSearch)
	}

	// 窄窗口下服务器卡片头部应换行而不是溢出窗口。
	app.lists.mcpSearch = ""
	narrow := ui.NewTester(app.view, 520, 740)
	delRect, ok := narrow.Find("⋯")
	if !ok {
		t.Fatalf("窄窗口卡片应渲染操作菜单，texts=%v", narrow.Texts())
	}
	if delRect.X+delRect.W > 520 {
		t.Errorf("窄窗口下卡片操作溢出窗口：menu right=%.1f", delRect.X+delRect.W)
	}
}

// MCP 服务器创建后可编辑：编辑按钮回填完整配置，保存走 upsert 并断开旧连接，
// 校验失败就地报错且保留草稿；名称固定不随编辑修改。
func TestMCPEditPrefillsAndSaves(t *testing.T) {
	app, fake := newTestApp("tools")
	app.toolPanel.tab = "mcp"
	fake.mcpConfigs = map[string]backend.MCPServerConfig{
		"filesystem": {
			Transport: "stdio",
			Command:   "npx",
			Args:      []string{"-y", "@modelcontextprotocol/server-filesystem", "/tmp/with space"},
			Env:       []string{"TOKEN=a=b"},
			Enabled:   true,
		},
	}
	app.snapshots.mcps = []backend.MCPServerStatus{
		{Name: "filesystem", Transport: "stdio", Endpoint: "npx", Enabled: true, Connected: true, ToolCount: 1, ToolNames: []string{"read_file"}},
	}
	tt := ui.NewTester(app.view, 1000, 740)
	if err := tt.Click("⋯"); err != nil {
		t.Fatalf("打开操作菜单: %v", err)
	}
	if err := tt.ChooseMenuItem("编辑"); err != nil {
		t.Fatalf("点击编辑: %v", err)
	}
	if app.toolPanel.editing != "filesystem" || !app.toolPanel.editOpen {
		t.Fatalf("编辑状态 = %q open=%v, want filesystem/true", app.toolPanel.editing, app.toolPanel.editOpen)
	}
	d := app.toolPanel.editDraft
	if d.transport != "stdio" || d.cmd != "npx" || d.env != "TOKEN=a=b" {
		t.Errorf("编辑草稿回填不完整: %+v", d)
	}
	wantArgs := `-y @modelcontextprotocol/server-filesystem "/tmp/with space"`
	if d.args != wantArgs {
		t.Errorf("args 回填 = %q, want %q", d.args, wantArgs)
	}
	tt = ui.NewTester(app.view, 1000, 740)
	expectLabel(t, tt, "编辑 MCP 服务器 · filesystem", true)
	expectLabel(t, tt, "保存", true)

	// 校验失败：就地报错、保留编辑态、不落盘。
	app.toolPanel.editDraft.cmd = " "
	tt = ui.NewTester(app.view, 1000, 740)
	if err := tt.Click("保存"); err != nil {
		t.Fatalf("点击保存(失败用例): %v", err)
	}
	if app.toolPanel.editErr == "" || app.toolPanel.editing != "filesystem" {
		t.Fatalf("校验失败应保留编辑态并报错: editing=%q err=%q", app.toolPanel.editing, app.toolPanel.editErr)
	}
	if len(fake.mcpSaves) != 0 {
		t.Fatalf("校验失败不应调用后端: %+v", fake.mcpSaves)
	}

	// 修正后保存：写入更新后的配置并断开旧连接。
	app.toolPanel.editDraft.cmd = "node"
	app.toolPanel.editDraft.args = `server.js "a b"`
	app.toolPanel.editDraft.env = "TOKEN=xyz"
	tt = ui.NewTester(app.view, 1000, 740)
	if err := tt.Click("保存"); err != nil {
		t.Fatalf("点击保存: %v", err)
	}
	if app.toolPanel.editing != "" || app.toolPanel.editErr != "" || app.toolPanel.editOpen {
		t.Errorf("保存成功后应关闭编辑弹窗: editing=%q err=%q open=%v", app.toolPanel.editing, app.toolPanel.editErr, app.toolPanel.editOpen)
	}
	if len(fake.mcpSaves) != 1 {
		t.Fatalf("保存调用次数 = %d, want 1", len(fake.mcpSaves))
	}
	saved := fake.mcpSaves[0]
	if saved.name != "filesystem" || saved.cfg.Transport != "stdio" || saved.cfg.Command != "node" {
		t.Errorf("保存配置 = %+v", saved)
	}
	if len(saved.cfg.Args) != 2 || saved.cfg.Args[0] != "server.js" || saved.cfg.Args[1] != "a b" {
		t.Errorf("保存 args = %v", saved.cfg.Args)
	}
	if len(saved.cfg.Env) != 1 || saved.cfg.Env[0] != "TOKEN=xyz" {
		t.Errorf("保存 env = %v", saved.cfg.Env)
	}
	if len(fake.mcpDisconnected) != 1 || fake.mcpDisconnected[0] != "filesystem" {
		t.Errorf("已连接服务器保存后应断开旧连接: %v", fake.mcpDisconnected)
	}
	if len(fake.mcpConnects) != 1 || fake.mcpConnects[0] != "filesystem" {
		t.Errorf("已连接服务器保存后应自动重新连接: %v", fake.mcpConnects)
	}
	if app.toolPanel.mcpConnecting("filesystem") {
		t.Error("重连完成后应清理连接中状态")
	}
	if !app.notice.noticeOK || !strings.Contains(app.notice.notice, "重新连接") {
		t.Errorf("重连成功提示 = %q ok=%v", app.notice.notice, app.notice.noticeOK)
	}
}

// MCP 编辑保存后自动重连失败：给出失败提示并清理连接中状态，
// 后端 LastError 会随快照落到卡片，卡片保留「重试」入口。
func TestMCPEditReconnectFailureKeepsRetry(t *testing.T) {
	app, fake := newTestApp("tools")
	app.toolPanel.tab = "mcp"
	fake.mcpConfigs = map[string]backend.MCPServerConfig{
		"filesystem": {Transport: "stdio", Command: "npx", Args: []string{"old"}, Enabled: true},
	}
	app.snapshots.mcps = []backend.MCPServerStatus{
		{Name: "filesystem", Transport: "stdio", Endpoint: "npx", Enabled: true, Connected: true, ToolCount: 1},
	}
	app.toolPanel.editing = "filesystem"
	app.toolPanel.editDraft = newMCPDraftFromConfig(fake.mcpConfigs["filesystem"])
	app.toolPanel.editDraft.cmd = "node"
	fake.mcpConnectErr = "握手超时"

	app.submitMCPEdit()
	if len(fake.mcpDisconnected) != 1 || len(fake.mcpConnects) != 1 {
		t.Fatalf("保存后应先断开再重连，disconnect=%v connect=%v", fake.mcpDisconnected, fake.mcpConnects)
	}
	if app.toolPanel.mcpConnecting("filesystem") {
		t.Error("失败后应清理连接中状态")
	}
	if app.notice.noticeOK || !strings.Contains(app.notice.notice, "握手超时") {
		t.Errorf("重连失败应给出原因: %q ok=%v", app.notice.notice, app.notice.noticeOK)
	}
	// 后端把失败原因写入状态快照；卡片应保留可点击的「重试」。
	app.snapshots.mcps[0].Connected = false
	app.snapshots.mcps[0].LastError = "握手超时"
	tt := ui.NewTester(app.view, 1000, 740)
	expectLabel(t, tt, "重试", true)
	expectLabel(t, tt, "连接失败：握手超时", true)
}

func TestSettingsTabsAndUniformClose(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg.Models = []backend.ModelEntry{{Name: "m1"}, {Name: "m2"}}
	fake.cfg.ActiveModel = "m1"
	app.openSettings()

	tt := ui.NewTester(app.view, 900, 700)
	expectLabel(t, tt, "模型（2）", true)
	expectLabel(t, tt, "自动化", true)
	expectLabel(t, tt, "安全与隐私", true)
	expectLabel(t, tt, "界面与偏好", true)
	expectLabel(t, tt, "系统与维护", true)
	expectLabel(t, tt, "通用", false)

	if app.settings.tab != 0 {
		t.Fatalf("默认应打开模型分组，tab = %d", app.settings.tab)
	}

	if err := tt.Click("自动化"); err != nil {
		t.Fatalf("点击自动化分组: %v", err)
	}
	if app.settings.tab != 1 {
		t.Fatalf("点击自动化分组后 tab = %d, want 1", app.settings.tab)
	}
	expectLabel(t, tt, "联网搜索", false)
	expectLabel(t, tt, "邮件发送", false)
	expectLabel(t, tt, "时区", false)
	expectLabel(t, tt, "脚本 Hooks", true)
	expectLabel(t, tt, "外观", false)

	if err := tt.Click("安全与隐私"); err != nil {
		t.Fatalf("点击安全与隐私分组: %v", err)
	}
	if app.settings.tab != 2 {
		t.Fatalf("点击安全与隐私分组后 tab = %d, want 2", app.settings.tab)
	}
	expectLabel(t, tt, "权限审批", true)
	expectLabel(t, tt, "敏感词检测", true)
	expectLabel(t, tt, "跨会话记忆", true)

	if err := tt.Click("界面与偏好"); err != nil {
		t.Fatalf("点击界面与偏好分组: %v", err)
	}
	if app.settings.tab != 3 {
		t.Fatalf("点击界面与偏好分组后 tab = %d, want 3", app.settings.tab)
	}
	expectLabel(t, tt, "外观", true)
	expectLabel(t, tt, "快捷键", true)
	expectLabel(t, tt, "时区", false)

	if err := tt.Click("系统与维护"); err != nil {
		t.Fatalf("点击系统与维护分组: %v", err)
	}
	if app.settings.tab != 4 {
		t.Fatalf("点击系统与维护分组后 tab = %d, want 4", app.settings.tab)
	}
	expectLabel(t, tt, "环境信息", true)
	expectLabel(t, tt, "用量统计", false)
	expectLabel(t, tt, "外观", false)
	expectLabel(t, tt, "模型（2）", false)

	if err := tt.Click("关闭"); err != nil {
		t.Fatalf("点击弹窗关闭按钮: %v", err)
	}
	if app.settings.open {
		t.Fatal("点击关闭按钮应关闭设置弹窗")
	}
}

// 未配置模型时欢迎页引导用户手动打开设置，启动过程不自动弹出设置模态。
func TestWelcomeWithoutModelsGuidesInsteadOfAutoOpeningSettings(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.cfg.Models = nil
	app.model.models = nil
	if app.settings.open {
		t.Fatal("启动时不应自动打开设置弹窗")
	}
	tt := ui.NewTester(app.view, 900, 700)
	expectLabel(t, tt, "尚未配置模型", true)
	expectLabel(t, tt, "去设置", true)
	if err := tt.Click("去设置"); err != nil {
		t.Fatalf("点击去设置: %v", err)
	}
	if !app.settings.open || app.settings.tab != 0 {
		t.Fatalf("点击去设置应打开设置并停留在模型分组: open=%v tab=%d", app.settings.open, app.settings.tab)
	}
}

func TestBuiltinToolsSearchAndGrouping(t *testing.T) {
	app, fake := newTestApp("tools")
	fake.tools = []backend.ToolInfo{
		{Name: "bash", Description: "Run shell", Enabled: true},
		{Name: "read_file", Description: "Read file", Enabled: true},
		{Name: "web_search", Description: "Search web", Enabled: false},
		{Name: "save_artifact", Description: "Save artifact", Enabled: true},
	}
	app.applyStateSnapshots(stateSnapshots{version: 1, tools: fake.tools})

	tt := ui.NewTester(app.view, 900, 700)
	expectLabel(t, tt, "文件与执行", true)
	expectLabel(t, tt, "产物", true)
	expectLabel(t, tt, "网络", true)
	expectLabel(t, tt, "bash", true)
	expectLabel(t, tt, "save_artifact", true)
	expectLabel(t, tt, "web_search", true)

	app.lists.toolSearch = "web"
	tt = ui.NewTester(app.view, 900, 700)
	expectLabel(t, tt, "web_search", true)
	expectLabel(t, tt, "bash", false)
	expectLabel(t, tt, "文件与执行", false)

	app.lists.toolSearch = "zzzz"
	tt = ui.NewTester(app.view, 900, 700)
	expectLabel(t, tt, "没有匹配的工具", true)
	if err := tt.Click("清空搜索"); err != nil {
		t.Fatalf("点击清空搜索: %v", err)
	}
	if app.lists.toolSearch != "" {
		t.Errorf("清空搜索后搜索词 = %q, want 空", app.lists.toolSearch)
	}
}

func TestCronRunningAccentAndPausedManualRun(t *testing.T) {
	if text, tone := cronStatusBadge(cronStatusRunning); text != "运行中" || tone != components.BadgeAccent {
		t.Errorf("运行中徽标 = %q/%v, want 运行中/BadgeAccent", text, tone)
	}

	app, _ := newTestApp("cron")
	app.cron.jobs = []backend.CronJob{{
		ID: "j1", Kind: backend.CronKindRecurring, Cron: "0 9 * * *",
		Prompt: "总结昨天的进展", State: backend.CronStatePaused, WorkspaceID: "ws-1",
	}}
	tt := ui.NewTester(app.view, 900, 700)
	expectLabel(t, tt, "立即运行", true)
	expectLabel(t, tt, "启用 总结昨天的进展", true)
	expectLabel(t, tt, "已停用", false)
	// 页面只有一个主入口按钮「新建定时任务」；Tester 会把同一个按钮的无障碍标签和文本各计入一次。
	if n := strings.Count(strings.Join(tt.Texts(), "\n"), "新建定时任务"); n != 2 {
		t.Fatalf("定时任务页应只有一个新建按钮，实际出现 %d 次; texts=%v", n, tt.Texts())
	}
	if err := tt.Click("新建定时任务"); err != nil {
		t.Fatalf("点击新建定时任务: %v", err)
	}
	if !app.cron.createOpen {
		t.Fatal("点击新建定时任务应打开新建弹窗")
	}
	tt = ui.NewTester(app.view, 900, 700)
	expectLabel(t, tt, "保存", true)
	expectLabel(t, tt, "任务工作区", true)
	expectLabel(t, tt, "取消", true)
	expectLabel(t, tt, "收起", false)
}

func TestRunningComposerInsertsSteeringMessage(t *testing.T) {
	app, fake := newTestApp("chat")
	tr := app.appendTurn("原始问题", chat.Running)
	app.draft = "补充要求"
	tt := ui.NewTester(app.view, 900, 700)
	expectLabel(t, tt, "发送", true)
	if err := tt.Click("发送"); err != nil {
		t.Fatalf("点击发送按钮: %v", err)
	}
	if len(fake.steerCalls) != 1 || fake.steerCalls[0] != "补充要求" {
		t.Fatalf("Steer 调用 = %v, want [补充要求]", fake.steerCalls)
	}
	if app.draft != "" || len(tr.queued) != 1 || tr.queued[0] != "补充要求" || len(testUserTexts(tr)) != 1 {
		t.Fatalf("插入后应先排队: draft=%q queued=%q items=%q", app.draft, tr.queued, testUserTexts(tr))
	}

	tt = ui.NewTester(app.view, 900, 700)
	expectLabel(t, tt, "原始问题", true)
	expectLabel(t, tt, "补充要求", true)
	expectLabel(t, tt, "排队中…", true)
	expectLabel(t, tt, "原始问题\n\n补充要求", false)
	expectLabel(t, tt, "运行中补充", false)

	// 模型真正消费该输入时后端补发 EventTurnInput，排队态落成普通用户气泡。
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnInput, Text: "补充要求"})
	if len(tr.queued) != 0 || len(testUserTexts(tr)) != 2 || testUserTexts(tr)[0] != "原始问题" || testUserTexts(tr)[1] != "补充要求" {
		t.Fatalf("生效后应落入时间线: queued=%q items=%q", tr.queued, testUserTexts(tr))
	}
	tt = ui.NewTester(app.view, 900, 700)
	expectLabel(t, tt, "原始问题", true)
	expectLabel(t, tt, "补充要求", true)
	expectLabel(t, tt, "排队中…", false)
}

func TestSteerKeepsIntermediateAssistantReply(t *testing.T) {
	app, _ := newTestApp("chat")
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnStart, Text: "原始问题"})
	tr := app.chat.currentTurn
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTextCommit, Text: "第一段答复"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnInput, Text: "插话补充"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTextCommit, Text: "第二段最终回答"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnEnd})

	if tr == nil || len(tr.items) != 3 {
		t.Fatalf("时间线应为 用户/助手/用户 三项: %+v", tr.items)
	}
	if tr.items[0].kind != backend.TurnItemKindUser || tr.items[1].kind != backend.TurnItemKindAssistant ||
		tr.items[1].text != "第一段答复" || tr.items[2].kind != backend.TurnItemKindUser || tr.items[2].text != "插话补充" {
		t.Fatalf("中间助手答复未保留到时间线: %+v", tr.items)
	}
	if tr.final != "第二段最终回答" {
		t.Errorf("最终回复 = %q, want 第二段最终回答", tr.final)
	}
	tt := ui.NewTester(app.view, 900, 700)
	expectLabel(t, tt, "第一段答复", true)
	expectLabel(t, tt, "第二段最终回答", true)
}

func TestQueuedMessageSendNowButton(t *testing.T) {
	app, fake := newTestApp("chat")
	useTestSession(app, fake, "s-queue")
	old := app.appendTurn("旧问题", chat.Running)
	if err := app.steerTurn("排队消息"); err != nil {
		t.Fatalf("Steer: %v", err)
	}
	tt := ui.NewTester(app.view, 900, 700)
	expectLabel(t, tt, "排队中…", true)
	expectLabel(t, tt, "立即发送", true)
	expectLabel(t, tt, acceleratorLabel("CmdOrCtrl+Enter")+" 立即发送", false)
	if err := tt.Click("立即发送"); err != nil {
		t.Fatalf("点击立即发送: %v", err)
	}
	if len(fake.queuedTakeCalls) != 1 || fake.queuedTakeCalls[0][1] != "排队消息" {
		t.Fatalf("SendQueuedNow 调用 = %v", fake.queuedTakeCalls)
	}
	if len(old.queued) != 0 {
		t.Fatalf("旧回合排队列表应移除已发送条目: %v", old.queued)
	}
	if app.chat.currentTurn != old || app.chat.handoffTurn == nil || app.chat.handoffTurn.status != chat.Waiting {
		t.Fatalf("新回合应等待旧回合结束再接管: current=%p handoff=%+v", app.chat.currentTurn, app.chat.handoffTurn)
	}
	newTr := app.chat.handoffTurn
	if got := testUserTexts(newTr); len(got) != 1 || got[0] != "排队消息" {
		t.Fatalf("新回合用户输入 = %v", got)
	}
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnCancel})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnEnd})
	if old.status != chat.Cancelled {
		t.Errorf("旧回合状态 = %v, want Cancelled", old.status)
	}
	if app.chat.currentTurn != newTr || app.chat.handoffTurn != nil {
		t.Fatalf("旧回合结束后应由新回合接管: current=%p handoff=%p", app.chat.currentTurn, app.chat.handoffTurn)
	}
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnStart})
	if newTr.status != chat.Running {
		t.Errorf("新回合状态 = %v, want Running", newTr.status)
	}
}

func TestPromptParagraphs(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"单段输入", []string{"单段输入"}},
		{"第一段\n\n第二段", []string{"第一段", "第二段"}},
		{"第一段\r\n\r\n第二段\r\n续行", []string{"第一段", "第二段\n续行"}},
		{"\n\n开头空行\n\n\n中间多余空行\n尾段\n\n", []string{"开头空行", "中间多余空行\n尾段"}},
		{"   \n\n  ", nil},
	}
	for _, tc := range cases {
		got := promptParagraphs(tc.in)
		if len(got) != len(tc.want) {
			t.Errorf("promptParagraphs(%q) = %q, want %q", tc.in, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("promptParagraphs(%q)[%d] = %q, want %q", tc.in, i, got[i], tc.want[i])
			}
		}
	}
}

func TestSteerFailureKeepsDraftAndShowsReason(t *testing.T) {
	app, fake := newTestApp("chat")
	tr := app.appendTurn("原始问题", chat.Running)
	fake.steerErr = errors.New("当前回合正在收尾，请稍后再发送")
	app.draft = "补充要求"
	app.send()
	if len(fake.steerCalls) != 1 || fake.steerCalls[0] != "补充要求" {
		t.Fatalf("Steer 调用 = %v", fake.steerCalls)
	}
	if app.draft != "补充要求" {
		t.Errorf("插入失败应保留草稿，got %q", app.draft)
	}
	if len(testUserTexts(tr)) != 1 || testUserTexts(tr)[0] != "原始问题" {
		t.Errorf("插入失败不应改动用户输入: %q", testUserTexts(tr))
	}
	if app.notice.noticeOK || !strings.Contains(app.notice.notice, "当前回合正在收尾") {
		t.Errorf("失败回执 = %q ok=%v", app.notice.notice, app.notice.noticeOK)
	}
}

// 会话恢复：回合内的多条用户输入分别恢复为独立普通用户消息。
func TestRestoreHistoryRestoresSteers(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.history = []backend.TurnSummary{{
		Items:  []backend.TurnItem{{Kind: backend.TurnItemKindUser, Text: "问题"}, {Kind: backend.TurnItemKindUser, Text: "运行中补充的约束"}},
		Final:  "答复",
		Result: "done",
	}}
	app.restoreHistory()
	if len(app.chat.entries) != 1 || app.chat.entries[0].turn == nil {
		t.Fatalf("恢复条目 = %+v", app.chat.entries)
	}
	got := testUserTexts(app.chat.entries[0].turn)
	if len(got) != 2 || got[0] != "问题" || got[1] != "运行中补充的约束" {
		t.Fatalf("恢复的用户输入 = %q", got)
	}
	tt := ui.NewTester(app.view, 900, 700)
	expectLabel(t, tt, "问题", true)
	expectLabel(t, tt, "运行中补充的约束", true)
	expectLabel(t, tt, "问题\n\n运行中补充的约束", false)
	expectLabel(t, tt, "运行中补充", false)
}
