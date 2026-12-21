package backend

import (
	"path/filepath"
	"strings"
	"testing"

	"desktop-agent/backend/config"
	"desktop-agent/backend/plugin"
)

// pluginSubagentCatalog 把启用插件的 agents 与 subagentAccess 汇总成
// Agent 的具名子代理目录与访问策略：停用插件不参与，限定名与唯一短名可解析。
func TestPluginSubagentCatalogResolveAndAccess(t *testing.T) {
	dataDir := t.TempDir()
	cfg := config.LoadConfigFrom(filepath.Join(dataDir, "config.json"))
	plugins := plugin.NewManager(dataDir, cfg)
	catalog := &pluginSubagentCatalog{m: plugins}

	alphaSrc := t.TempDir()
	writePluginFixtureFile(t, alphaSrc, "plugin.json", `{
		"name": "alpha",
		"version": "1.0.0",
		"subagentAccess": {
			"mcpServers": ["fetch", "direct__srv"],
			"skills": ["hello", "other:skill"]
		}
	}`)
	writePluginFixtureFile(t, alphaSrc, "agents/reviewer.md", `---
name: reviewer
description: Alpha 审查者
tools: Read, Bash, mcp__alpha__fetch
---
你是 Alpha 审查者。
`)

	betaSrc := t.TempDir()
	writePluginFixtureFile(t, betaSrc, "plugin.json", `{
		"name": "beta",
		"version": "1.0.0",
		"subagentAccess": {"mcpServers": "*", "skills": true}
	}`)
	writePluginFixtureFile(t, betaSrc, "agents/reviewer.md", `---
name: reviewer
description: Beta 审查者
tools: read_file
---
你是 Beta 审查者。
`)
	writePluginFixtureFile(t, betaSrc, "agents/planner.md", `---
description: Beta 计划者
---
你是计划者。
`)

	if _, err := plugins.InstallDir(alphaSrc); err != nil {
		t.Fatalf("InstallDir alpha: %v", err)
	}
	if _, err := plugins.InstallDir(betaSrc); err != nil {
		t.Fatalf("InstallDir beta: %v", err)
	}

	// 未启用：无具名子代理、无访问权限。
	if _, ok := catalog.ResolveSubagent("alpha:reviewer"); ok {
		t.Error("停用插件不应解析出具名子代理")
	}
	if acc := catalog.SubagentAccess(); len(acc.MCPServers) != 0 || len(acc.Skills) != 0 || acc.AllMCPServers || acc.AllSkills {
		t.Errorf("停用插件不应授予访问权限: %+v", acc)
	}

	if err := plugins.SetEnabled("alpha", true); err != nil {
		t.Fatal(err)
	}
	def, ok := catalog.ResolveSubagent("alpha:reviewer")
	if !ok {
		t.Fatal("应有 alpha:reviewer")
	}
	if def.Type != "alpha:reviewer" || def.Description != "Alpha 审查者" || def.Prompt != "你是 Alpha 审查者。" {
		t.Errorf("具名子代理定义不符: %+v", def)
	}
	if got := strings.Join(def.Tools, ","); got != "read_file,bash,mcp__alpha__fetch" {
		t.Errorf("tools 别名映射不符: %q", got)
	}
	// 短名唯一时可解析。
	if got, ok := catalog.ResolveSubagent("reviewer"); !ok || got.Type != "alpha:reviewer" {
		t.Errorf("唯一短名应解析到 alpha:reviewer: %+v ok=%v", got, ok)
	}
	if _, ok := catalog.ResolveSubagent("planner"); ok {
		t.Error("未启用插件的子代理不应解析")
	}
	if _, ok := catalog.ResolveSubagent("  "); ok {
		t.Error("空名称不应解析")
	}

	acc := catalog.SubagentAccess()
	if acc.AllMCPServers || acc.AllSkills {
		t.Errorf("未声明通配不应置 All 标记: %+v", acc)
	}
	for _, key := range []string{"alpha__fetch", "direct__srv"} {
		if !acc.MCPServers[key] {
			t.Errorf("MCPServers 缺少 %q: %v", key, acc.MCPServers)
		}
	}
	for _, key := range []string{"alpha:hello", "other:skill"} {
		if !acc.Skills[key] {
			t.Errorf("Skills 缺少 %q: %v", key, acc.Skills)
		}
	}

	// 启用 beta：通配置 All；重名短名不再可解析，限定名与唯一短名仍可。
	if err := plugins.SetEnabled("beta", true); err != nil {
		t.Fatal(err)
	}
	if _, ok := catalog.ResolveSubagent("reviewer"); ok {
		t.Error("短名重复时不应解析")
	}
	if got, ok := catalog.ResolveSubagent("beta:reviewer"); !ok || got.Description != "Beta 审查者" {
		t.Errorf("beta:reviewer 解析不符: %+v ok=%v", got, ok)
	}
	if got, ok := catalog.ResolveSubagent("planner"); !ok || got.Type != "beta:planner" || got.Description != "Beta 计划者" {
		t.Errorf("唯一短名 planner 解析不符: %+v ok=%v", got, ok)
	}
	acc = catalog.SubagentAccess()
	if !acc.AllMCPServers || !acc.AllSkills {
		t.Errorf("beta 声明通配应置 All: %+v", acc)
	}
	if !acc.MCPServers["alpha__fetch"] || !acc.Skills["alpha:hello"] {
		t.Errorf("beta 不应覆盖 alpha 的显式声明: %+v", acc)
	}

	// 停用 alpha：仅剩 beta 通配，alpha 的显式键消失。
	if err := plugins.SetEnabled("alpha", false); err != nil {
		t.Fatal(err)
	}
	if _, ok := catalog.ResolveSubagent("alpha:reviewer"); ok {
		t.Error("停用后不应解析 alpha:reviewer")
	}
	acc = catalog.SubagentAccess()
	if _, ok := acc.MCPServers["alpha__fetch"]; ok {
		t.Errorf("停用后不应保留 alpha 的显式 MCP 键: %v", acc.MCPServers)
	}
	if _, ok := acc.Skills["alpha:hello"]; ok {
		t.Errorf("停用后不应保留 alpha 的显式技能键: %v", acc.Skills)
	}
	if !acc.AllMCPServers || !acc.AllSkills {
		t.Errorf("beta 通配仍应生效: %+v", acc)
	}
}

func TestNilPluginSubagentCatalog(t *testing.T) {
	var c *pluginSubagentCatalog
	if _, ok := c.ResolveSubagent("x"); ok {
		t.Error("nil 目录不应解析")
	}
	if acc := c.SubagentAccess(); len(acc.MCPServers) != 0 || len(acc.Skills) != 0 {
		t.Errorf("nil 目录应返回空访问策略: %+v", acc)
	}
}
