package frontend

import (
	"errors"
	"strings"
	"testing"

	"desktop-agent/backend"
)

// 插件页只展示技能插件信息：名称、版本、来源市场、描述、技能、告警与目录；
// 不再出现本地安装、启用开关或插件配置入口。
func TestPluginsViewSkillOnlyCards(t *testing.T) {
	app, fake := newTestApp("plugins")
	good := backend.PluginInfo{
		Name:        "alpha",
		Marketplace: "official",
		Version:     "v1.2.0",
		Description: "Alpha 技能插件",
		Dir:         "/data/plugins/alpha",
		Skills:      []string{"hello", "helper"},
		Warnings:    []string{"忽略未知文件"},
	}
	bad := backend.PluginInfo{Name: "broken", Error: "缺少 SKILL.md"}
	fake.plugins = []backend.PluginInfo{good, bad}
	app.applyStateSnapshots(stateSnapshots{version: 1, plugins: []backend.PluginInfo{good, bad}})

	tt := renderChatView(app, 1000, 760)
	for _, label := range []string{
		"alpha", "v1.2.0", "official", "Alpha 技能插件",
		"技能：hello、helper", "注意：忽略未知文件", "/data/plugins/alpha",
		"broken", "加载失败：缺少 SKILL.md",
	} {
		expectLabel(t, tt, label, true)
	}
	for _, label := range []string{"从文件夹安装", "导入 zip", "启用 alpha", "配置"} {
		expectLabel(t, tt, label, false)
	}
}

// 已安装为空时点击空状态按钮切换到插件市场，且默认仍从已安装标签进入。
func TestPluginsViewEmptyStateJumpsToMarket(t *testing.T) {
	app, _ := newTestApp("plugins")
	tt := renderChatView(app, 1000, 760)
	expectLabel(t, tt, "暂无已安装插件", true)
	if app.lists.pluginTab != "" {
		t.Fatalf("插件页应默认显示已安装标签，got %q", app.lists.pluginTab)
	}
	if err := tt.Click("去插件市场"); err != nil {
		t.Fatalf("点击去插件市场: %v", err)
	}
	if app.lists.pluginTab != "market" {
		t.Fatalf("应切换到插件市场，got %q", app.lists.pluginTab)
	}
}

// 市场条目展示安装/更新状态，安装与更新调用后端并给出回执；添加市场对话框不再提 npm。
func TestMarketplaceInstallUpdateAndAddDialog(t *testing.T) {
	app, fake := newTestApp("plugins")
	app.lists.pluginTab = "market"
	fake.plugins = []backend.PluginInfo{{Name: "beta", Marketplace: "official", Version: "1.0.0"}}
	fake.marketplaces = []backend.MarketplaceInfo{{
		Name:   "official",
		Source: "anthropics/claude-plugins-official",
		Plugins: []backend.MarketplacePluginInfo{
			{Name: "alpha", Description: "Alpha 技能插件", Version: "0.1.0", SourceKind: "relative"},
			{Name: "beta", Version: "2.0.0", SourceKind: "github", Installed: true, HasUpdate: true},
		},
	}}
	app.applyStateSnapshots(stateSnapshots{
		version:      1,
		plugins:      append([]backend.PluginInfo(nil), fake.plugins...),
		marketplaces: append([]backend.MarketplaceInfo(nil), fake.marketplaces...),
	})

	tt := renderChatView(app, 1000, 760)
	for _, label := range []string{"official", "来源：anthropics/claude-plugins-official", "alpha", "Alpha 技能插件", "已安装", "更新"} {
		expectLabel(t, tt, label, true)
	}
	if err := tt.Click("安装"); err != nil {
		t.Fatalf("点击安装: %v", err)
	}
	if len(fake.marketInstalled) != 1 || fake.marketInstalled[0] != [2]string{"official", "alpha"} {
		t.Fatalf("安装调用 = %v", fake.marketInstalled)
	}
	if !app.notice.noticeOK || !strings.Contains(app.notice.notice, "已安装插件：alpha") {
		t.Fatalf("安装回执 = %q ok=%v", app.notice.notice, app.notice.noticeOK)
	}

	tt = renderChatView(app, 1000, 760)
	if err := tt.Click("更新"); err != nil {
		t.Fatalf("点击更新: %v", err)
	}
	if len(fake.marketUpdated) != 1 || fake.marketUpdated[0] != [2]string{"official", "beta"} {
		t.Fatalf("更新调用 = %v", fake.marketUpdated)
	}

	app.openMarketAdd()
	app.marketAdd.source = "./my-market"
	tt = renderChatView(app, 1000, 760)
	expectLabel(t, tt, "输入本地目录路径或 Git 仓库（owner/repo 或 http(s) Git 地址）。官方市场为 anthropics/claude-plugins-official。", true)
	expectLabel(t, tt, "npm", false)
	if err := tt.Click("添加"); err != nil {
		t.Fatalf("点击添加: %v", err)
	}
	if len(fake.marketAdded) != 1 || fake.marketAdded[0] != "./my-market" {
		t.Fatalf("添加市场调用 = %v", fake.marketAdded)
	}
}

// 移除插件走后端并提示，刷新快照。
func TestPluginRemoveFlow(t *testing.T) {
	app, fake := newTestApp("plugins")
	fake.plugins = []backend.PluginInfo{{Name: "alpha", Skills: []string{"hello"}}}
	app.applyStateSnapshots(stateSnapshots{version: 1, plugins: append([]backend.PluginInfo(nil), fake.plugins...)})

	app.removePluginAsync("alpha")
	if len(fake.pluginRemoved) != 1 || fake.pluginRemoved[0] != "alpha" {
		t.Fatalf("移除调用 = %v", fake.pluginRemoved)
	}
	if !app.notice.noticeOK || !strings.Contains(app.notice.notice, "已移除插件：alpha") {
		t.Fatalf("移除回执 = %q ok=%v", app.notice.notice, app.notice.noticeOK)
	}
}

// 市场页支持按市场或插件过滤；安装失败时错误就地显示在对应插件条目下。
func TestMarketplaceSearchAndInlineError(t *testing.T) {
	app, fake := newTestApp("plugins")
	app.lists.pluginTab = "market"
	fake.marketplaces = []backend.MarketplaceInfo{{
		Name:   "official",
		Source: "anthropics/claude-plugins-official",
		Plugins: []backend.MarketplacePluginInfo{
			{Name: "alpha", Description: "Alpha 技能插件"},
			{Name: "beta", Description: "Beta 数据处理插件"},
		},
	}}
	app.applyStateSnapshots(stateSnapshots{
		version:      1,
		marketplaces: append([]backend.MarketplaceInfo(nil), fake.marketplaces...),
	})

	app.lists.marketSearch = "alpha"
	tt := renderChatView(app, 1000, 760)
	expectLabel(t, tt, "alpha", true)
	expectLabel(t, tt, "beta", false)

	app.lists.marketSearch = "找不到"
	tt = renderChatView(app, 1000, 760)
	expectLabel(t, tt, "没有匹配的插件市场", true)

	app.lists.marketSearch = "alpha"
	fake.marketErr = errors.New("网络不可达")
	tt = renderChatView(app, 1000, 760)
	if err := tt.Click("安装"); err != nil {
		t.Fatalf("点击安装: %v", err)
	}
	if got := app.pluginErrors[marketPluginErrKey("official", "alpha")]; !strings.Contains(got, "从市场安装失败：网络不可达") {
		t.Fatalf("条目错误状态 = %q", got)
	}
	tt = renderChatView(app, 1000, 760)
	expectLabel(t, tt, "从市场安装失败：网络不可达", true)
}
