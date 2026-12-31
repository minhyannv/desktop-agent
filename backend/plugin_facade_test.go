package backend

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"desktop-agent/backend/config"
	"desktop-agent/backend/mcp"
	"desktop-agent/backend/plugin"
	"desktop-agent/backend/skill"
)

// writePluginFixtureFile 在插件源目录下写入测试文件（自动建父目录）。
// pluginSkillEntries 过滤出插件来源的技能：目录中始终有内置技能（如 skill-creator），
// 插件开关断言只看插件来源条目。
func pluginSkillEntries(list []SkillEntry) []SkillEntry {
	out := make([]SkillEntry, 0, len(list))
	for _, e := range list {
		if strings.HasPrefix(e.Source, "plugin:") {
			out = append(out, e)
		}
	}
	return out
}

func writePluginFixtureFile(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", rel, err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

const pluginTestSkillMD = "---\nname: hello\ndescription: plugin skill\n---\n\nDo the thing.\n"

// 门面插件流程：安装副本（默认停用）→ 启用挂载技能/hooks → 停用卸载 → 移除清理。
func TestPluginFacadeEnableDisableRemove(t *testing.T) {
	dataDir := t.TempDir()
	cfg := config.LoadConfigFrom(filepath.Join(dataDir, "config.json"))
	catalog := skill.NewSkillCatalog(filepath.Join(dataDir, "skills"))
	catalog.SetEnabledFn(cfg.IsSkillEnabled)
	plugins := plugin.NewManager(dataDir, cfg)
	mcpMgr := mcp.NewMCPManager(&pluginMCPCatalog{cfg: cfg, plugins: plugins}, context.Background())
	t.Cleanup(mcpMgr.CloseAll)
	sys := &System{cfg: cfg, plugins: plugins, skills: catalog, mcp: mcpMgr}

	src := t.TempDir()
	writePluginFixtureFile(t, src, "plugin.json",
		`{"name":"demo","version":"1.0.0","description":"演示插件"}`)
	writePluginFixtureFile(t, src, "skills/hello/SKILL.md", pluginTestSkillMD)
	writePluginFixtureFile(t, src, "hooks/hooks.json",
		`{"hooks":{"UserPromptSubmit":[{"hooks":[{"type":"command","command":"echo hi"}]}]}}`)

	name, err := sys.InstallPluginDir(src)
	if err != nil {
		t.Fatalf("InstallPluginDir: %v", err)
	}
	if name != "demo" {
		t.Fatalf("安装返回插件名 = %q", name)
	}

	list := sys.ListPlugins()
	if len(list) != 1 {
		t.Fatalf("ListPlugins = %+v", list)
	}
	info := list[0]
	if info.Name != "demo" || info.Version != "1.0.0" || info.Description != "演示插件" ||
		info.Enabled || info.Error != "" {
		t.Errorf("安装后快照不符: %+v", info)
	}
	if len(info.Skills) != 1 || info.Skills[0] != "hello" ||
		len(info.HookCommands) != 1 || !strings.Contains(info.HookCommands[0], "echo hi") {
		t.Errorf("组件摘要不符: %+v", info)
	}
	// 默认停用：技能与 hooks 均不挂载。
	if got := pluginSkillEntries(sys.ListSkills()); len(got) != 0 {
		t.Errorf("停用插件的技能不应出现在目录中: %+v", got)
	}
	if got := pluginHooksProvider(plugins)(); len(got) != 0 {
		t.Errorf("停用插件的 hooks 不应生效: %+v", got)
	}

	if err := sys.SetPluginEnabled("demo", true); err != nil {
		t.Fatalf("SetPluginEnabled(true): %v", err)
	}
	if !sys.ListPlugins()[0].Enabled {
		t.Error("启用后 Enabled 应为 true")
	}
	skills := pluginSkillEntries(sys.ListSkills())
	if len(skills) != 1 || skills[0].Name != "demo:hello" ||
		skills[0].Source != "plugin:demo" || !skills[0].ReadOnly || !skills[0].Enabled {
		t.Fatalf("启用后技能目录不符: %+v", skills)
	}
	if _, ok := sys.GetSkill("demo:hello"); !ok {
		t.Error("GetSkill 应能读取插件技能")
	}
	if err := sys.WriteSkill("demo:hello", pluginTestSkillMD); err == nil {
		t.Error("插件技能不应可写")
	}
	if err := sys.DeleteSkill("demo:hello"); err == nil {
		t.Error("插件技能不应可删")
	}
	hooks := pluginHooksProvider(plugins)()
	if len(hooks) != 1 || hooks[0].Event != "UserPromptSubmit" || hooks[0].Command != "echo hi" {
		t.Errorf("启用后插件 hooks 不符: %+v", hooks)
	}
	// 用户脚本 hooks 与插件 hooks 合并（用户在前）。
	if err := cfg.SetScriptHooks([]ScriptHookConfig{{Event: "Stop", Command: "echo user"}}); err != nil {
		t.Fatal(err)
	}
	merged := scriptHookProvider(cfg, pluginHooksProvider(plugins))()
	if len(merged) != 2 || merged[0].Command != "echo user" || merged[1].Command != "echo hi" {
		t.Errorf("合并后 hooks 顺序/数量不符: %+v", merged)
	}

	if err := sys.SetPluginEnabled("demo", false); err != nil {
		t.Fatalf("SetPluginEnabled(false): %v", err)
	}
	if got := pluginSkillEntries(sys.ListSkills()); len(got) != 0 {
		t.Errorf("停用后技能应卸载: %+v", got)
	}
	if got := pluginHooksProvider(plugins)(); len(got) != 0 {
		t.Errorf("停用后 hooks 应卸载: %+v", got)
	}

	// 启用状态下直接移除：由门面先停用再清理安装目录与数据。
	if err := sys.SetPluginEnabled("demo", true); err != nil {
		t.Fatal(err)
	}
	if err := sys.RemovePlugin("demo"); err != nil {
		t.Fatalf("RemovePlugin: %v", err)
	}
	if got := sys.ListPlugins(); len(got) != 0 {
		t.Errorf("移除后应无插件: %+v", got)
	}
	if got := pluginSkillEntries(sys.ListSkills()); len(got) != 0 {
		t.Errorf("移除后技能应卸载: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "plugins", "installed", "demo")); !os.IsNotExist(err) {
		t.Errorf("移除后安装目录应删除，stat err=%v", err)
	}
	if err := sys.RemovePlugin("demo"); err == nil {
		t.Error("重复移除应报错")
	}
	if err := sys.SetPluginEnabled("missing", true); err == nil {
		t.Error("启用不存在的插件应报错")
	}
}

// 插件 MCP 服务器以 插件名__服务器名 进入合并目录与状态快照，标注来源插件；
// 插件停用后从目录与状态中消失，用户配置服务器不受影响。
func TestPluginMCPCatalogAndStatuses(t *testing.T) {
	dataDir := t.TempDir()
	cfg := config.LoadConfigFrom(filepath.Join(dataDir, "config.json"))
	if err := cfg.SetMCPServer("user-fs", config.MCPServerConfig{Transport: "stdio", Command: "echo"}); err != nil {
		t.Fatalf("准备用户 MCP 配置: %v", err)
	}
	plugins := plugin.NewManager(dataDir, cfg)

	src := t.TempDir()
	writePluginFixtureFile(t, src, "plugin.json", `{"name":"demo","version":"1.0.0"}`)
	writePluginFixtureFile(t, src, "mcp.json", `{
		"mcpServers": {
			"fetch": {"command": "echo", "args": ["hi", "${CLAUDE_PLUGIN_ROOT}/x"]},
			"remote": {"type": "http", "url": "https://example.com/mcp"}
		}
	}`)
	if _, err := plugins.InstallDir(src); err != nil {
		t.Fatalf("InstallDir: %v", err)
	}

	catalog := &pluginMCPCatalog{cfg: cfg, plugins: plugins}
	// 停用状态：插件服务器不可见，只保留用户服务器。
	if got := catalog.MCPServerConfigs(); len(got) != 1 || got["user-fs"] == nil {
		t.Fatalf("插件停用时配置应只有用户服务器: %+v", got)
	}
	if catalog.MCPServerOrigin("user-fs") != "" {
		t.Error("用户服务器来源应为空")
	}

	if err := plugins.SetEnabled("demo", true); err != nil {
		t.Fatalf("SetEnabled: %v", err)
	}
	configs := catalog.MCPServerConfigs()
	if len(configs) != 3 {
		t.Fatalf("启用后合并配置应有 3 个服务器: %+v", configs)
	}
	fetch := configs["demo__fetch"]
	if fetch == nil || fetch.Transport != "stdio" || fetch.Command != "echo" || !fetch.Enabled {
		t.Fatalf("demo__fetch 配置不符: %+v", fetch)
	}
	if len(fetch.Args) != 2 || !strings.HasSuffix(filepath.ToSlash(fetch.Args[1]), "/x") {
		t.Errorf("demo__fetch 参数未展开插件根变量: %+v", fetch.Args)
	}
	remote := configs["demo__remote"]
	if remote == nil || remote.Transport != "http" || remote.URL != "https://example.com/mcp" || !remote.Enabled {
		t.Fatalf("demo__remote 配置不符: %+v", remote)
	}
	if !catalog.MCPServerEnabled("demo__fetch") {
		t.Error("启用的插件服务器 MCPServerEnabled 应为 true")
	}
	if got := catalog.MCPServerDisabledTools("demo__fetch"); len(got) != 0 {
		t.Errorf("插件服务器 v1 不支持逐工具禁用: %+v", got)
	}
	if catalog.MCPServerOrigin("demo__fetch") != "demo" {
		t.Errorf("MCPServerOrigin = %q, want demo", catalog.MCPServerOrigin("demo__fetch"))
	}
	if catalog.MCPServerOrigin("user-fs") != "" {
		t.Error("用户服务器不应标注插件来源")
	}

	// 状态快照经 ServerCatalog 读取并标注插件来源（不发起真实连接）。
	mcpMgr := mcp.NewMCPManager(catalog, context.Background())
	t.Cleanup(mcpMgr.CloseAll)
	statuses := mcpMgr.ServerStatuses()
	byName := map[string]MCPServerStatus{}
	for _, st := range statuses {
		byName[st.Name] = st
	}
	if len(statuses) != 3 {
		t.Fatalf("ServerStatuses = %+v", statuses)
	}
	if st := byName["demo__fetch"]; st.Plugin != "demo" || !st.Enabled || st.Transport != "stdio" || st.Endpoint != "echo" {
		t.Errorf("插件 stdio 状态不符: %+v", st)
	}
	if st := byName["demo__remote"]; st.Plugin != "demo" || st.Transport != "http" || st.Endpoint != "https://example.com/mcp" {
		t.Errorf("插件远程状态不符: %+v", st)
	}
	if st := byName["user-fs"]; st.Plugin != "" {
		t.Errorf("用户服务器状态不应带插件来源: %+v", st)
	}

	// 停用后插件服务器立即从合并目录与状态快照消失。
	if err := plugins.SetEnabled("demo", false); err != nil {
		t.Fatal(err)
	}
	if got := mcpMgr.ServerStatuses(); len(got) != 1 || got[0].Name != "user-fs" {
		t.Errorf("停用后状态应只剩用户服务器: %+v", got)
	}
}

// newPluginFacadeSys 构造最小 System（配置中心、插件管理器、技能目录、MCP 管理器）。
func newPluginFacadeSys(t *testing.T, dataDir string) (*System, *config.Config, *plugin.Manager) {
	t.Helper()
	cfg := config.LoadConfigFrom(filepath.Join(dataDir, "config.json"))
	catalog := skill.NewSkillCatalog(filepath.Join(dataDir, "skills"))
	catalog.SetEnabledFn(cfg.IsSkillEnabled)
	plugins := plugin.NewManager(dataDir, cfg)
	mcpMgr := mcp.NewMCPManager(&pluginMCPCatalog{cfg: cfg, plugins: plugins}, context.Background())
	t.Cleanup(mcpMgr.CloseAll)
	sys := &System{cfg: cfg, plugins: plugins, skills: catalog, mcp: mcpMgr}
	return sys, cfg, plugins
}

// 插件 userConfig：必填项未配置时禁止启用；保存后启用；配置快照不回显敏感值。
func TestPluginConfigRequiredBeforeEnable(t *testing.T) {
	dataDir := t.TempDir()
	sys, cfg, _ := newPluginFacadeSys(t, dataDir)

	src := t.TempDir()
	writePluginFixtureFile(t, src, "plugin.json", `{
		"name": "cfg-demo",
		"version": "1.0.0",
		"userConfig": {
			"apiKey": {"type": "string", "title": "API Key", "required": true, "sensitive": true},
			"limit": {"type": "number", "title": "上限", "default": 5}
		}
	}`)
	writePluginFixtureFile(t, src, "skills/hello/SKILL.md", pluginTestSkillMD)
	if _, err := sys.InstallPluginDir(src); err != nil {
		t.Fatalf("InstallPluginDir: %v", err)
	}

	info, err := sys.GetPluginConfig("cfg-demo")
	if err != nil {
		t.Fatalf("GetPluginConfig: %v", err)
	}
	if len(info.Fields) != 2 || len(info.Missing) != 1 || info.Missing[0] != "apiKey" {
		t.Fatalf("初始配置快照不符: %+v", info)
	}
	if info.Values["limit"] != float64(5) {
		t.Errorf("默认值应出现在 Values: %+v", info.Values)
	}
	if _, ok := info.Values["apiKey"]; ok {
		t.Errorf("敏感字段不应回显: %+v", info.Values)
	}

	// 必填配置缺失时启用被拒绝，并保持停用。
	if err := sys.SetPluginEnabled("cfg-demo", true); err == nil || !strings.Contains(err.Error(), "缺少必填配置：apiKey") {
		t.Fatalf("缺少必填配置应拒绝启用: %v", err)
	}
	if sys.ListPlugins()[0].Enabled {
		t.Error("启用失败后插件应保持停用")
	}
	if got := pluginSkillEntries(sys.ListSkills()); len(got) != 0 {
		t.Errorf("启用失败后不应挂载技能: %+v", got)
	}

	// 类型校验错误透传，不落盘。
	if err := sys.SetPluginConfig("cfg-demo", map[string]any{"apiKey": 123}); err == nil {
		t.Error("字符串字段传数字应报错")
	}
	if cfg.PluginUserConfig("cfg-demo") != nil {
		t.Error("校验失败不应落盘")
	}

	// 保存必填项后启用成功。
	if err := sys.SetPluginConfig("cfg-demo", map[string]any{"apiKey": "k-1"}); err != nil {
		t.Fatalf("SetPluginConfig: %v", err)
	}
	if got := cfg.PluginUserConfig("cfg-demo"); got["apiKey"] != "k-1" {
		t.Errorf("配置未持久化: %+v", got)
	}
	info, _ = sys.GetPluginConfig("cfg-demo")
	if len(info.Missing) != 0 {
		t.Errorf("保存后不应再有缺失项: %+v", info.Missing)
	}
	if _, ok := info.Values["apiKey"]; ok {
		t.Errorf("保存后敏感值仍不应回显: %+v", info.Values)
	}
	if err := sys.SetPluginEnabled("cfg-demo", true); err != nil {
		t.Fatalf("SetPluginEnabled: %v", err)
	}
	if got := pluginSkillEntries(sys.ListSkills()); len(got) != 1 || got[0].Name != "cfg-demo:hello" {
		t.Errorf("启用后应挂载插件技能: %+v", got)
	}
	// 启用中更新配置（敏感值留空保持旧值）应成功且不丢旧值。
	if err := sys.SetPluginConfig("cfg-demo", map[string]any{"apiKey": "", "limit": 9}); err != nil {
		t.Fatalf("更新配置失败: %v", err)
	}
	got := cfg.PluginUserConfig("cfg-demo")
	if got["apiKey"] != "k-1" || got["limit"] != float64(9) {
		t.Errorf("更新配置结果不符: %+v", got)
	}

	// 未知插件。
	if _, err := sys.GetPluginConfig("missing"); err == nil {
		t.Error("未知插件 GetPluginConfig 应报错")
	}
	if err := sys.SetPluginConfig("missing", nil); err == nil {
		t.Error("未知插件 SetPluginConfig 应报错")
	}
}

// 门面斜杠命令与市场方法：启用插件后命令可见并可展开，停用后消失；
// 市场添加/刷新/安装/移除走通，安装的插件默认停用。
func TestPluginSlashCommandsAndMarketplaceFacade(t *testing.T) {
	dataDir := t.TempDir()
	sys, _, _ := newPluginFacadeSys(t, dataDir)

	market := t.TempDir()
	writePluginFixtureFile(t, market, ".claude-plugin/marketplace.json", `{
		"name": "facade-market",
		"plugins": [{"name": "cmd-demo", "description": "带命令的插件", "version": "1.0.0", "source": "./plugins/cmd-demo"}]
	}`)
	writePluginFixtureFile(t, market, "plugins/cmd-demo/plugin.json", `{"name":"cmd-demo","version":"1.0.0"}`)
	writePluginFixtureFile(t, market, "plugins/cmd-demo/commands/deploy.md", `---
description: 部署
argument-hint: <env>
---
部署到 $1
`)

	name, err := sys.AddMarketplace(market)
	if err != nil || name != "facade-market" {
		t.Fatalf("AddMarketplace = %q, %v", name, err)
	}
	markets := sys.ListMarketplaces()
	if len(markets) != 1 || markets[0].Name != "facade-market" || len(markets[0].Plugins) != 1 ||
		markets[0].Plugins[0].Name != "cmd-demo" || markets[0].Plugins[0].SourceKind != "local" {
		t.Fatalf("ListMarketplaces = %+v", markets)
	}
	if err := sys.RefreshMarketplace("facade-market"); err != nil {
		t.Fatalf("RefreshMarketplace: %v", err)
	}
	installed, err := sys.InstallMarketplacePlugin("facade-market", "cmd-demo")
	if err != nil || installed != "cmd-demo" {
		t.Fatalf("InstallMarketplacePlugin = %q, %v", installed, err)
	}
	plugins := sys.ListPlugins()
	if len(plugins) != 1 || plugins[0].Name != "cmd-demo" || plugins[0].Enabled {
		t.Fatalf("安装后插件应存在且默认停用: %+v", plugins)
	}
	if len(plugins[0].Commands) != 1 || plugins[0].Commands[0] != "deploy" {
		t.Errorf("插件命令摘要不符: %+v", plugins[0].Commands)
	}

	// 未启用：命令不可见、不可展开。
	if got := sys.ListSlashCommands(); len(got) != 0 {
		t.Errorf("停用时不应有斜杠命令: %+v", got)
	}
	if _, ok := sys.ExpandSlashCommand("/cmd-demo:deploy prod"); ok {
		t.Error("停用时不应展开命令")
	}
	if err := sys.SetPluginEnabled("cmd-demo", true); err != nil {
		t.Fatalf("SetPluginEnabled: %v", err)
	}
	cmds := sys.ListSlashCommands()
	if len(cmds) != 1 || cmds[0].Name != "cmd-demo:deploy" || cmds[0].Description != "部署" ||
		cmds[0].ArgumentHint != "<env>" {
		t.Fatalf("ListSlashCommands = %+v", cmds)
	}
	if expanded, ok := sys.ExpandSlashCommand("/cmd-demo:deploy prod"); !ok || expanded != "部署到 prod" {
		t.Errorf("ExpandSlashCommand = %q, %v", expanded, ok)
	}
	if err := sys.SetPluginEnabled("cmd-demo", false); err != nil {
		t.Fatal(err)
	}
	if len(sys.ListSlashCommands()) != 0 {
		t.Error("停用后斜杠命令应消失")
	}

	// 移除市场不影响已安装插件；刷新/移除未知市场报错。
	if err := sys.RemoveMarketplace("facade-market"); err != nil {
		t.Fatalf("RemoveMarketplace: %v", err)
	}
	if len(sys.ListMarketplaces()) != 0 {
		t.Errorf("移除后市场列表应为空: %+v", sys.ListMarketplaces())
	}
	if len(sys.ListPlugins()) != 1 {
		t.Error("移除市场不应卸载已安装插件")
	}
	if err := sys.RemoveMarketplace("facade-market"); err == nil {
		t.Error("重复移除市场应报错")
	}
	if err := sys.RefreshMarketplace("facade-market"); err == nil {
		t.Error("刷新已移除市场应报错")
	}
	if _, err := sys.InstallMarketplacePlugin("facade-market", "cmd-demo"); err == nil {
		t.Error("从已移除市场安装应报错")
	}
}

// MCP 操作代际序号：同一服务器每次启用/停用推进一代，旧代际的异步连接任务据此跳过。
func TestSystemMCPOpGeneration(t *testing.T) {
	var s System
	first := s.beginMCPOp("srv")
	if !s.mcpOpCurrent("srv", first) {
		t.Fatal("最新代际应判定为当前")
	}
	second := s.beginMCPOp("srv")
	if s.mcpOpCurrent("srv", first) {
		t.Error("推进后旧代际不应再判定为当前")
	}
	if !s.mcpOpCurrent("srv", second) {
		t.Error("新代际应判定为当前")
	}
	if other := s.beginMCPOp("other"); other != 1 || s.mcpOpCurrent("srv", other) {
		t.Errorf("不同服务器代际应相互独立: other=%d", other)
	}
}
