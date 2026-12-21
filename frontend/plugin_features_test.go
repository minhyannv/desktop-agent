package frontend

import (
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"desktop-agent/backend"
)

// 斜杠命令提交：展开后提交给后端，气泡仍显示用户原始输入；未命中命令时原样提交。
func TestSlashCommandSubmitExpandsPrompt(t *testing.T) {
	app, fake := newTestApp("chat")
	app.applyStateSnapshots(stateSnapshots{seq: 1, slashCommands: []backend.SlashCommandInfo{
		{Name: "demo:review", Plugin: "demo", Command: "review", Description: "代码审查"},
	}})
	fake.expandFunc = func(input string) (string, bool) {
		if input == "/demo:review src/a.go" {
			return "请审查 src/a.go", true
		}
		return "", false
	}

	app.draft = "/demo:review src/a.go"
	app.send()
	if len(fake.submitted) != 1 || fake.submitted[0] != "请审查 src/a.go" {
		t.Fatalf("提交内容应为展开后的提示词: %+v", fake.submitted)
	}
	if len(fake.expandedInputs) != 1 || fake.expandedInputs[0] != "/demo:review src/a.go" {
		t.Errorf("ExpandSlashCommand 调用 = %+v", fake.expandedInputs)
	}
	if len(app.entries) != 1 || app.entries[0].turn == nil || app.entries[0].turn.prompt != "/demo:review src/a.go" {
		t.Errorf("气泡应显示原始输入: %+v", app.entries)
	}
	if app.draft != "" {
		t.Errorf("提交后草稿应清空: %q", app.draft)
	}

	// 未命中的斜杠输入原样提交，气泡也是原文。
	app = nil
	app, fake = newTestApp("chat")
	app.draft = "/unknown cmd"
	app.send()
	if len(fake.submitted) != 1 || fake.submitted[0] != "/unknown cmd" {
		t.Errorf("未命中命令应原样提交: %+v", fake.submitted)
	}
	if app.entries[0].turn.prompt != "/unknown cmd" {
		t.Errorf("气泡应显示原文: %q", app.entries[0].turn.prompt)
	}

	// 非斜杠输入不调用展开。
	app = nil
	app, fake = newTestApp("chat")
	app.draft = "普通问题"
	app.send()
	if len(fake.expandedInputs) != 0 {
		t.Errorf("非斜杠输入不应调用 ExpandSlashCommand: %+v", fake.expandedInputs)
	}
	if len(fake.submitted) != 1 || fake.submitted[0] != "普通问题" {
		t.Errorf("普通输入提交不符: %+v", fake.submitted)
	}
}

// 输入框中输入 "/" 前缀时展示匹配的斜杠命令建议，点击后填入命令名；
// 开始输入参数或不匹配时不占位。
func TestSlashHintRendersAndFills(t *testing.T) {
	app, _ := newTestApp("chat")
	app.applyStateSnapshots(stateSnapshots{seq: 1, slashCommands: []backend.SlashCommandInfo{
		{Name: "demo:review", Plugin: "demo", Command: "review", Description: "代码审查"},
		{Name: "demo:ship", Plugin: "demo", Command: "ship", Description: "发布"},
	}})
	app.draft = "/demo:re"
	tt := ui.NewTester(app.view, 1100, 800)
	for _, want := range []string{"斜杠命令：", "/demo:review · 代码审查"} {
		if !tt.HasText(want) {
			t.Errorf("斜杠提示缺少 %q; texts=%v", want, tt.Texts())
		}
	}
	if tt.HasText("/demo:ship · 发布") {
		t.Error("不匹配的命令不应显示")
	}
	if err := tt.Click("/demo:review · 代码审查"); err != nil {
		t.Fatalf("点击斜杠命令失败: %v", err)
	}
	if app.draft != "/demo:review " {
		t.Errorf("点击后草稿 = %q, want /demo:review ", app.draft)
	}

	// 已输入参数后不显示提示。
	app.draft = "/demo:review src"
	noHint := ui.NewTester(app.view, 1100, 800)
	if noHint.HasText("斜杠命令：") {
		t.Error("已输入参数后不应显示斜杠提示")
	}
	// 不匹配前缀也不显示。
	app.draft = "/zzz"
	if ui.NewTester(app.view, 1100, 800).HasText("斜杠命令：") {
		t.Error("无匹配时不应显示斜杠提示")
	}
}

// 插件页渲染市场区域与市场条目（含插件来源徽标、已安装徽标、错误提示）。
func TestPluginsViewRendersMarketplaces(t *testing.T) {
	app, _ := newTestApp("plugins")
	app.applyStateSnapshots(stateSnapshots{
		seq: 1,
		plugins: []backend.PluginInfo{
			{Name: "alpha", Version: "1.0.0", Enabled: true, Commands: []string{"deploy"},
				Agents: []string{"reviewer"}, ConfigFields: []string{"apiKey"}},
		},
		marketplaces: []backend.MarketplaceInfo{
			{
				Name:   "official",
				Source: "anthropics/claude-plugins-official",
				Dir:    "/data/plugins/marketplaces/official",
				Plugins: []backend.MarketplacePluginInfo{
					{Name: "alpha", Description: "Alpha 插件", Version: "1.0.0", SourceKind: "local", Installed: true},
					{Name: "beta", Description: "Beta 插件", Version: "0.2.0", SourceKind: "npm"},
				},
			},
			{Name: "broken-market", Source: "./local", Error: "市场清单 JSON 解析失败"},
		},
	})

	tt := ui.NewTester(app.view, 1000, 900)
	for _, want := range []string{
		"插件市场", "添加官方市场", "添加市场",
		"支持本地目录、Git 仓库（owner/repo 或 Git 地址）与 npm:包名；添加后可在市场条目中安装插件。",
		"official", "来源", "anthropics/claude-plugins-official",
		"alpha", "Alpha 插件", "local", "已安装",
		"beta", "Beta 插件", "v0.2.0", "npm", "安装",
		"broken-market", "清单异常", "读取失败：市场清单 JSON 解析失败",
		"命令：/alpha:deploy", "子代理：alpha:reviewer", "配置项：apiKey",
	} {
		if !tt.HasText(want) {
			t.Errorf("插件页缺少文本 %q; texts=%v", want, tt.Texts())
		}
	}
	// 已安装条目显示「已安装」徽标而非安装按钮；未安装条目渲染安装按钮。
	if _, ok := tt.Find("安装"); !ok {
		t.Error("应存在至少一个安装按钮（beta）")
	}

	// 无市场时显示空态。
	empty, _ := newTestApp("plugins")
	empty.snapshots.marketplaces = nil
	if et := ui.NewTester(empty.view, 1000, 800); !et.HasText("尚未添加插件市场。") {
		t.Errorf("无市场应显示空态; texts=%v", et.Texts())
	}
}

// 添加市场对话框与插件配置对话框随状态渲染；取消关闭，错误就地展示。
func TestMarketAddAndPluginConfigDialogsRender(t *testing.T) {
	app, fake := newTestApp("plugins")
	fake.pluginConfigs = map[string]backend.PluginConfigInfo{
		"demo": {
			Plugin: "demo",
			Fields: []backend.PluginConfigField{
				{Key: "apiKey", Type: "string", Title: "API Key", Description: "服务密钥", Required: true, Sensitive: true},
				{Key: "limit", Type: "number", Title: "上限", Default: float64(3)},
				{Key: "verbose", Type: "boolean", Title: "详细输出", Default: true},
				{Key: "workdir", Type: "directory", Title: "工作目录"},
			},
			Values: map[string]any{"limit": float64(5), "verbose": false},
		},
	}

	app.marketAdd.open = true
	app.marketAdd.source = "owner/repo"
	tt := ui.NewTester(app.view, 1000, 800)
	for _, want := range []string{"添加插件市场", "取消", "添加"} {
		if !tt.HasText(want) {
			t.Errorf("添加市场对话框缺少 %q; texts=%v", want, tt.Texts())
		}
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("点击取消失败: %v", err)
	}
	if app.marketAdd.open {
		t.Error("取消后应关闭添加市场对话框")
	}

	// 打开插件配置：同步加载字段与当前值。
	app.openPluginConfig("demo")
	if !app.pluginConfig.open || app.pluginConfig.loading || app.pluginConfig.err != "" {
		t.Fatalf("配置对话框状态不符: %+v", app.pluginConfig)
	}
	if len(app.pluginConfig.fields) != 4 {
		t.Fatalf("fields = %+v", app.pluginConfig.fields)
	}
	if got := *app.pluginConfig.values["limit"]; got != "5" {
		t.Errorf("limit 输入框初始值 = %q, want 5", got)
	}
	if got := *app.pluginConfig.values["apiKey"]; got != "" {
		t.Errorf("敏感字段初始值应为空: %q", got)
	}
	if got := *app.pluginConfig.values["workdir"]; got != "" {
		t.Errorf("未设置字段初始值应为空: %q", got)
	}
	if app.pluginConfig.bools["verbose"] == nil || *app.pluginConfig.bools["verbose"] {
		t.Errorf("boolean 当前值应为 false: %+v", app.pluginConfig.bools)
	}

	ct := ui.NewTester(app.view, 1000, 800)
	for _, want := range []string{
		"插件配置 · demo", "API Key", "服务密钥", "必填", "敏感",
		"上限", "详细输出", "工作目录", "保存",
	} {
		if !ct.HasText(want) {
			t.Errorf("插件配置对话框缺少 %q; texts=%v", want, ct.Texts())
		}
	}
}

// 插件配置表单保存：按类型收集值、敏感留空跳过、数字校验、失败保留对话框并展示原因。
func TestPluginConfigSaveFlow(t *testing.T) {
	app, fake := newTestApp("plugins")
	fake.pluginConfigs = map[string]backend.PluginConfigInfo{
		"demo": {
			Plugin: "demo",
			Fields: []backend.PluginConfigField{
				{Key: "apiKey", Type: "string", Title: "API Key", Required: true, Sensitive: true},
				{Key: "limit", Type: "number", Title: "上限"},
				{Key: "verbose", Type: "boolean", Title: "详细输出", Default: true},
				{Key: "workdir", Type: "directory", Title: "工作目录"},
			},
		},
	}
	app.openPluginConfig("demo")
	app.pluginConfig.values["apiKey"] = strPtr("secret-key")
	app.pluginConfig.values["limit"] = strPtr(" 7 ")
	app.pluginConfig.values["workdir"] = strPtr(" /tmp/work ")
	trueVal := true
	app.pluginConfig.bools["verbose"] = &trueVal
	app.savePluginConfig()

	if len(fake.pluginConfigSet) != 1 {
		t.Fatalf("SetPluginConfig 调用次数 = %d", len(fake.pluginConfigSet))
	}
	call := fake.pluginConfigSet[0]
	if call.name != "demo" {
		t.Errorf("插件名 = %q", call.name)
	}
	if call.values["apiKey"] != "secret-key" || call.values["limit"] != float64(7) ||
		call.values["verbose"] != true || call.values["workdir"] != " /tmp/work " {
		t.Errorf("保存值不符: %+v", call.values)
	}
	if app.pluginConfig.open || app.pluginConfig.saving {
		t.Errorf("保存成功后应关闭对话框并复位 saving: %+v", app.pluginConfig)
	}
	if !app.notice.noticeOK || !strings.Contains(app.notice.notice, "已保存插件配置：demo") {
		t.Errorf("保存回执不符: ok=%v notice=%q", app.notice.noticeOK, app.notice.notice)
	}

	// 敏感字段留空：提交时省略该键（后端保持旧值）；数字空值跳过。
	app.openPluginConfig("demo")
	app.pluginConfig.values["apiKey"] = strPtr("")
	app.pluginConfig.values["limit"] = strPtr("  ")
	app.savePluginConfig()
	call = fake.pluginConfigSet[len(fake.pluginConfigSet)-1]
	if _, ok := call.values["apiKey"]; ok {
		t.Errorf("敏感空值不应提交: %+v", call.values)
	}
	if _, ok := call.values["limit"]; ok {
		t.Errorf("数字空值不应提交: %+v", call.values)
	}

	// 数字非法：本地拦截，不调用后端，显示错误。
	before := len(fake.pluginConfigSet)
	app.openPluginConfig("demo")
	app.pluginConfig.values["limit"] = strPtr("abc")
	app.savePluginConfig()
	if len(fake.pluginConfigSet) != before {
		t.Error("数字非法不应调用后端")
	}
	if !app.pluginConfig.open || !strings.Contains(app.pluginConfig.err, "需要数字") {
		t.Errorf("数字非法应就地报错: %+v", app.pluginConfig)
	}
	if app.pluginConfig.saving {
		t.Error("校验失败后不应卡在 saving")
	}

	// 读取配置失败：对话框保留并展示原因。
	fake.pluginConfigErr = errors.New("插件不存在")
	app.openPluginConfig("missing")
	if !app.pluginConfig.open || app.pluginConfig.loading || !strings.Contains(app.pluginConfig.err, "读取配置失败：插件不存在") {
		t.Errorf("读取失败状态不符: %+v", app.pluginConfig)
	}
	fake.pluginConfigErr = nil

	// 后端保存失败：保留对话框并显示原因。
	app.notice.notice = ""
	app.openPluginConfig("demo")
	fake.pluginConfigErr = errors.New("写盘失败")
	app.savePluginConfig()
	if !app.pluginConfig.open || !strings.Contains(app.pluginConfig.err, "保存失败：写盘失败") {
		t.Errorf("保存失败应保留对话框并展示原因: %+v", app.pluginConfig)
	}
	if app.notice.notice != "" {
		t.Errorf("保存失败不应显示成功回执: %q", app.notice.notice)
	}
	if app.pluginConfig.saving {
		t.Error("失败后应复位 saving")
	}
}

// 插件市场操作：添加/移除/刷新/安装的成功与失败回执、对话框状态与忙碌标记复位。
func TestMarketplaceActionFlows(t *testing.T) {
	app, fake := newTestApp("plugins")

	app.marketAdd.err = "旧错误"
	app.openMarketAdd()
	if !app.marketAdd.open || app.marketAdd.err != "" {
		t.Errorf("openMarketAdd 状态不符: %+v", app.marketAdd)
	}
	app.addMarketplaceAsync("   ")
	if app.marketAdd.err != "请输入市场来源" || len(fake.marketAdded) != 0 || app.pluginBusy {
		t.Errorf("空来源应本地拦截: state=%+v calls=%v busy=%v", app.marketAdd, fake.marketAdded, app.pluginBusy)
	}

	app.addMarketplaceAsync("owner/my-market")
	if len(fake.marketAdded) != 1 || fake.marketAdded[0] != "owner/my-market" {
		t.Fatalf("AddMarketplace 调用 = %v", fake.marketAdded)
	}
	if app.marketAdd.open || app.marketAdd.source != "" || app.marketAdd.err != "" {
		t.Errorf("添加成功后对话框应关闭并清空: %+v", app.marketAdd)
	}
	if !app.notice.noticeOK || !strings.Contains(app.notice.notice, "已添加插件市场：my-market") {
		t.Errorf("添加成功回执不符: ok=%v notice=%q", app.notice.noticeOK, app.notice.notice)
	}
	if app.pluginBusy {
		t.Error("添加成功后应复位 pluginBusy")
	}

	// 对话框打开时失败：错误留在对话框内，不显示成功提示。
	app.openMarketAdd()
	app.marketAdd.source = "bad"
	fake.marketErr = errors.New("网络失败")
	app.addMarketplaceAsync("bad")
	if !app.marketAdd.open || !strings.Contains(app.marketAdd.err, "添加失败：网络失败") {
		t.Errorf("失败应保留对话框并展示原因: %+v", app.marketAdd)
	}
	if app.notice.noticeOK || !strings.Contains(app.notice.notice, "添加失败：网络失败") {
		// 对话框打开时只写 marketAdd.err，不写 notice；上一轮成功提示应仍在。
		if app.marketAdd.err == "" {
			t.Error("失败原因未记录")
		}
	}
	if app.pluginBusy {
		t.Error("添加失败后应复位 pluginBusy")
	}
	// 对话框关闭时失败：走全局失败提示。
	app.marketAdd.open = false
	app.notice.notice = ""
	app.addMarketplaceAsync("bad2")
	if app.notice.noticeOK || !strings.Contains(app.notice.notice, "添加插件市场失败：网络失败") {
		t.Errorf("关闭对话框失败回执不符: ok=%v notice=%q", app.notice.noticeOK, app.notice.notice)
	}

	fake.marketErr = nil
	app.removeMarketplaceAsync("official")
	if len(fake.marketRemoved) != 1 || fake.marketRemoved[0] != "official" {
		t.Errorf("RemoveMarketplace 调用 = %v", fake.marketRemoved)
	}
	if !app.notice.noticeOK || !strings.Contains(app.notice.notice, "已移除插件市场：official") {
		t.Errorf("移除成功回执不符: ok=%v notice=%q", app.notice.noticeOK, app.notice.notice)
	}
	fake.marketErr = errors.New("市场不存在")
	app.removeMarketplaceAsync("official")
	if app.notice.noticeOK || !strings.Contains(app.notice.notice, "移除插件市场失败：市场不存在") || app.pluginBusy {
		t.Errorf("移除失败回执不符: busy=%v ok=%v notice=%q", app.pluginBusy, app.notice.noticeOK, app.notice.notice)
	}

	fake.marketErr = nil
	app.refreshMarketplaceAsync("official")
	if len(fake.marketRefreshed) != 1 || fake.marketRefreshed[0] != "official" {
		t.Errorf("RefreshMarketplace 调用 = %v", fake.marketRefreshed)
	}
	if !app.notice.noticeOK || !strings.Contains(app.notice.notice, "已刷新插件市场：official") {
		t.Errorf("刷新成功回执不符: %q", app.notice.notice)
	}
	fake.marketErr = errors.New("拉取失败")
	app.refreshMarketplaceAsync("official")
	if app.notice.noticeOK || !strings.Contains(app.notice.notice, "刷新插件市场失败：拉取失败") || app.pluginBusy {
		t.Errorf("刷新失败回执不符: ok=%v notice=%q busy=%v", app.notice.noticeOK, app.notice.notice, app.pluginBusy)
	}

	fake.marketErr = nil
	app.installMarketplacePluginAsync("official", "alpha")
	if len(fake.marketInstalled) != 1 || fake.marketInstalled[0] != [2]string{"official", "alpha"} {
		t.Errorf("InstallMarketplacePlugin 调用 = %v", fake.marketInstalled)
	}
	if !app.notice.noticeOK || !strings.Contains(app.notice.notice, "已安装插件：alpha（默认停用") {
		t.Errorf("安装成功回执不符: %q", app.notice.notice)
	}
	fake.marketErr = errors.New("下载失败")
	app.installMarketplacePluginAsync("official", "alpha")
	if app.notice.noticeOK || !strings.Contains(app.notice.notice, "从市场安装失败：下载失败") || app.pluginBusy {
		t.Errorf("安装失败回执不符: ok=%v notice=%q busy=%v", app.notice.noticeOK, app.notice.notice, app.pluginBusy)
	}
}

// 快照裁剪：对话页拉取斜杠命令不拉市场；插件页同时拉取插件、市场与斜杠命令；
// nil 字段应用时沿用缓存。
func TestPluginFeatureSnapshotsScoped(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.slashCommands = []backend.SlashCommandInfo{{Name: "demo:review", Plugin: "demo", Command: "review"}}
	fake.marketplaces = []backend.MarketplaceInfo{{Name: "official", Source: "anthropics/claude-plugins-official"}}

	chatSnap := app.fetchStateSnapshots("chat")
	if len(chatSnap.slashCommands) != 1 || chatSnap.slashCommands[0].Name != "demo:review" {
		t.Errorf("对话页应拉取斜杠命令: %+v", chatSnap.slashCommands)
	}
	if chatSnap.marketplaces != nil {
		t.Errorf("对话页不应拉取插件市场: %+v", chatSnap.marketplaces)
	}

	pluginsSnap := app.fetchStateSnapshots("plugins")
	if len(pluginsSnap.marketplaces) != 1 || pluginsSnap.marketplaces[0].Name != "official" {
		t.Errorf("插件页应拉取市场: %+v", pluginsSnap.marketplaces)
	}
	if len(pluginsSnap.slashCommands) != 1 {
		t.Errorf("插件页应拉取斜杠命令: %+v", pluginsSnap.slashCommands)
	}

	app.applyStateSnapshots(stateSnapshots{seq: 1, slashCommands: pluginsSnap.slashCommands, marketplaces: pluginsSnap.marketplaces})
	if len(app.snapshots.slashCommands) != 1 || len(app.snapshots.marketplaces) != 1 {
		t.Fatalf("快照未落地: cmds=%+v markets=%+v", app.snapshots.slashCommands, app.snapshots.marketplaces)
	}
	// nil 字段表示本轮未拉取，不应清空缓存。
	app.applyStateSnapshots(stateSnapshots{seq: 2})
	if len(app.snapshots.slashCommands) != 1 || len(app.snapshots.marketplaces) != 1 {
		t.Errorf("nil 快照字段不应清空缓存: cmds=%+v markets=%+v", app.snapshots.slashCommands, app.snapshots.marketplaces)
	}
	// 空切片表示已拉取且为空，应清空。
	app.applyStateSnapshots(stateSnapshots{seq: 3, slashCommands: []backend.SlashCommandInfo{}, marketplaces: []backend.MarketplaceInfo{}})
	if len(app.snapshots.slashCommands) != 0 || len(app.snapshots.marketplaces) != 0 {
		t.Errorf("空切片应清空缓存: cmds=%+v markets=%+v", app.snapshots.slashCommands, app.snapshots.marketplaces)
	}
}

// strPtr 返回字符串指针（测试构造输入值用）。
func strPtr(s string) *string { return &s }
