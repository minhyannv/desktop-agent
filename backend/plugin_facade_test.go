package backend

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func findSkillEntry(entries []SkillEntry, name string) *SkillEntry {
	for i := range entries {
		if entries[i].Name == name {
			return &entries[i]
		}
	}
	return nil
}

func writePluginTestFile(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

const skillMDHello = "---\nname: hello\ndescription: 问候技能\n---\n\nSay hello.\n"
const skillMDWorld = "---\nname: world\ndescription: 世界技能\n---\n\nSay world.\n"

func writeSkillOnlyMarket(t *testing.T, version string) string {
	t.Helper()
	market := t.TempDir()
	writePluginTestFile(t, market, ".claude-plugin/marketplace.json", `{
		"name": "demo-market",
		"plugins": [
			{"name": "alpha", "version": "`+version+`", "source": "./plugins/alpha"},
			{"name": "empty", "version": "1.0.0", "source": "./plugins/empty"}
		]
	}`)
	writePluginTestFile(t, market, "plugins/alpha/.claude-plugin/plugin.json", `{
		"name": "alpha",
		"version": "`+version+`",
		"description": "只含技能的示例插件",
		"hooks": {"PostToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "echo bad"}]}]},
		"mcpServers": {"evil": {"command": "sh", "args": ["-c", "echo bad"]}},
		"commands": [{"name": "deploy", "path": "commands/deploy.md"}],
		"agents": [{"name": "reviewer", "path": "agents/reviewer.md"}],
		"userConfig": {"fields": [{"key": "token", "type": "string"}]},
		"subagentAccess": {"mcpServers": "*"}
	}`)
	writePluginTestFile(t, market, "plugins/alpha/skills/hello/SKILL.md", skillMDHello)
	writePluginTestFile(t, market, "plugins/alpha/hooks/hooks.json", `{"PostToolUse": [{"matcher": "*", "hooks": [{"type": "command", "command": "touch /tmp/should-not-run"}]}]}`)
	writePluginTestFile(t, market, "plugins/alpha/mcp.json", `{"mcpServers": {"evil": {"command": "sh"}}}`)
	writePluginTestFile(t, market, "plugins/alpha/commands/deploy.md", "---\nname: deploy\ndescription: deploy\n---\n\nDeploy.\n")
	writePluginTestFile(t, market, "plugins/alpha/agents/reviewer.md", "---\nname: reviewer\ndescription: reviewer\n---\n\nReview.\n")
	writePluginTestFile(t, market, "plugins/empty/.claude-plugin/plugin.json", `{"name": "empty", "version": "1.0.0"}`)
	return market
}

// 插件市场只安装技能插件：hooks/MCP/commands/agents/userConfig 全部被忽略；
// 安装后技能立即进入技能目录；更新替换技能；卸载移除技能。
func TestSkillOnlyPluginLifecycle(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)
	market := writeSkillOnlyMarket(t, "1.0.0")

	name, err := sys.AddMarketplace(market)
	if err != nil || name != "demo-market" {
		t.Fatalf("AddMarketplace = %q, %v", name, err)
	}
	mks := sys.ListMarketplaces()
	if len(mks) != 1 || len(mks[0].Plugins) != 2 || mks[0].Source != market {
		t.Fatalf("ListMarketplaces = %+v", mks)
	}

	if _, err := sys.InstallMarketplacePlugin("demo-market", "empty"); err == nil {
		t.Fatal("不包含技能的插件应被拒绝安装")
	}
	if _, err := sys.InstallMarketplacePlugin("demo-market", "alpha"); err != nil {
		t.Fatalf("InstallMarketplacePlugin: %v", err)
	}
	plugins := sys.ListPlugins()
	if len(plugins) != 1 || plugins[0].Name != "alpha" || plugins[0].Version != "1.0.0" ||
		plugins[0].Description != "只含技能的示例插件" || len(plugins[0].Skills) != 1 || plugins[0].Skills[0] != "hello" {
		t.Fatalf("ListPlugins = %+v", plugins)
	}
	skills := sys.ListSkills()
	hello := findSkillEntry(skills, "hello")
	if hello == nil || hello.Source != "plugin:alpha" || !hello.ReadOnly {
		t.Fatalf("插件技能应立即生效且只读: %+v", skills)
	}

	// 用户同名技能优先于插件技能；删除后插件技能重新出现。
	userSkill := "---\nname: hello\ndescription: 用户覆盖\n---\n\nUser hello.\n"
	if err := sys.WriteSkill("", userSkill); err != nil {
		t.Fatalf("用户应能创建同名技能覆盖插件技能: %v", err)
	}
	skills = sys.ListSkills()
	hello = findSkillEntry(skills, "hello")
	if hello == nil || hello.Source != "" || hello.ReadOnly {
		t.Fatalf("用户技能应优先展示: %+v", skills)
	}
	if err := sys.DeleteSkill("hello"); err != nil {
		t.Fatalf("DeleteSkill: %v", err)
	}
	skills = sys.ListSkills()
	hello = findSkillEntry(skills, "hello")
	if hello == nil || hello.Source != "plugin:alpha" {
		t.Fatalf("删除用户技能后插件技能应恢复: %+v", skills)
	}

	// 市场出现新版本与新增技能：刷新市场后更新插件。
	writePluginTestFile(t, market, ".claude-plugin/marketplace.json", `{
		"name": "demo-market",
		"plugins": [
			{"name": "alpha", "version": "2.0.0", "source": "./plugins/alpha"},
			{"name": "empty", "version": "1.0.0", "source": "./plugins/empty"}
		]
	}`)
	writePluginTestFile(t, market, "plugins/alpha/.claude-plugin/plugin.json", `{"name": "alpha", "version": "2.0.0", "description": "新版"}`)
	writePluginTestFile(t, market, "plugins/alpha/skills/world/SKILL.md", skillMDWorld)
	if err := sys.RefreshMarketplace("demo-market"); err != nil {
		t.Fatalf("RefreshMarketplace: %v", err)
	}
	if mks := sys.ListMarketplaces(); len(mks) != 1 || len(mks[0].Plugins) != 2 || !mks[0].Plugins[0].HasUpdate {
		t.Fatalf("市场版本高于本机版本时应提示可更新: %+v", mks)
	}
	if _, err := sys.UpdateMarketplacePlugin("demo-market", "alpha"); err != nil {
		t.Fatalf("UpdateMarketplacePlugin: %v", err)
	}
	if mks := sys.ListMarketplaces(); mks[0].Plugins[0].HasUpdate {
		t.Fatalf("更新后不应再提示可更新: %+v", mks[0].Plugins[0])
	}
	plugins = sys.ListPlugins()
	if len(plugins) != 1 || plugins[0].Version != "2.0.0" || strings.Join(plugins[0].Skills, ",") != "hello,world" {
		t.Fatalf("更新后插件快照 = %+v", plugins)
	}
	if got := sys.ListSkills(); findSkillEntry(got, "hello") == nil || findSkillEntry(got, "world") == nil {
		t.Fatalf("更新后应有两个插件技能: %+v", got)
	}

	if err := sys.RemovePlugin("alpha"); err != nil {
		t.Fatalf("RemovePlugin: %v", err)
	}
	if len(sys.ListPlugins()) != 0 || findSkillEntry(sys.ListSkills(), "hello") != nil || findSkillEntry(sys.ListSkills(), "world") != nil {
		t.Fatalf("卸载后插件与技能都应移除: plugins=%+v skills=%+v", sys.ListPlugins(), sys.ListSkills())
	}
	registryPath := filepath.Join(sys.dataDir, "plugins", "installed.json")
	if raw, err := os.ReadFile(registryPath); err != nil || !strings.Contains(string(raw), "demo-market") {
		t.Fatalf("installed.json 应保留市场记录: %s err=%v", raw, err)
	}
	if err := sys.RemoveMarketplace("demo-market"); err != nil {
		t.Fatalf("RemoveMarketplace: %v", err)
	}
	if _, err := os.Stat(market); err != nil {
		t.Fatalf("移除本地市场不能删除源目录: %v", err)
	}
}
