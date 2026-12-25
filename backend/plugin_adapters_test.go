package backend

import (
	"path/filepath"
	"strings"
	"testing"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/config"
	"desktop-agent/backend/plugin"
)

// pluginSubagentCatalog 把启用插件的 agents 与 subagentAccess 适配成
// Agent 的具名子代理目录与按所属插件隔离的访问策略：停用插件不参与，
// 通配仅展开该插件自身组件，默认子代理不授予任何插件能力。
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
			"mcpServers": ["fetch"],
			"skills": ["hello"]
		},
		"mcpServers": {
			"fetch": {"type": "http", "url": "https://alpha.example/mcp"}
		}
	}`)
	writePluginFixtureFile(t, alphaSrc, "skills/hello/SKILL.md", pluginTestSkillMD)
	writePluginFixtureFile(t, alphaSrc, "agents/reviewer.md", `---
name: reviewer
description: Alpha 审查者
tools: Read, Bash, mcp__alpha__fetch
model: alpha-model
max_turns: 15
---
你是 Alpha 审查者。
`)

	betaSrc := t.TempDir()
	writePluginFixtureFile(t, betaSrc, "plugin.json", `{
		"name": "beta",
		"version": "1.0.0",
		"subagentAccess": {"mcpServers": "*", "skills": true},
		"mcpServers": {
			"search": {"type": "http", "url": "https://beta.example/mcp"}
		}
	}`)
	writePluginFixtureFile(t, betaSrc, "skills/beta-skill/SKILL.md",
		"---\nname: beta-skill\ndescription: beta skill\n---\n\nDo beta.\n")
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

	// 未启用：无具名子代理、无访问权限；默认子代理与未知定义始终为空策略。
	if _, ok := catalog.ResolveSubagent("alpha:reviewer"); ok {
		t.Error("停用插件不应解析出具名子代理")
	}
	for _, def := range []*agent.SubagentDef{nil, {Type: "alpha:reviewer"}} {
		if acc := catalog.SubagentAccess(def); len(acc.MCPServers) != 0 || len(acc.Skills) != 0 || acc.AllMCPServers || acc.AllSkills {
			t.Errorf("停用插件不应授予访问权限: def=%+v acc=%+v", def, acc)
		}
	}

	if err := plugins.SetEnabled("alpha", true); err != nil {
		t.Fatal(err)
	}
	def, ok := catalog.ResolveSubagent("alpha:reviewer")
	if !ok {
		t.Fatal("应有 alpha:reviewer")
	}
	if def.Type != "alpha:reviewer" || def.Description != "Alpha 审查者" || def.Prompt != "你是 Alpha 审查者。" ||
		def.Model != "alpha-model" || def.MaxTurns != 15 {
		t.Errorf("具名子代理定义不符: %+v", def)
	}
	if got := strings.Join(def.Tools, ","); got != "read_file,bash,mcp__alpha__fetch" {
		t.Errorf("tools 别名映射不符: %q", got)
	}
	list := catalog.ListSubagents()
	if len(list) != 1 || list[0].Type != "alpha:reviewer" || list[0].Description != "Alpha 审查者" {
		t.Errorf("ListSubagents 应只含已启用的 alpha:reviewer: %+v", list)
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

	acc := catalog.SubagentAccess(&def)
	if acc.AllMCPServers || acc.AllSkills {
		t.Errorf("显式声明不应置 All 标记: %+v", acc)
	}
	if len(acc.MCPServers) != 1 || !acc.MCPServers["alpha__fetch"] {
		t.Errorf("MCPServers 应仅含 alpha__fetch: %v", acc.MCPServers)
	}
	if len(acc.Skills) != 1 || !acc.Skills["alpha:hello"] {
		t.Errorf("Skills 应仅含 alpha:hello: %v", acc.Skills)
	}
	// 默认子代理与其他插件定义不得获得 alpha 的权限。
	if acc := catalog.SubagentAccess(nil); len(acc.MCPServers) != 0 || len(acc.Skills) != 0 || acc.AllMCPServers || acc.AllSkills {
		t.Errorf("默认子代理不应获得插件能力: %+v", acc)
	}
	if acc := catalog.SubagentAccess(&agent.SubagentDef{Type: "beta:reviewer"}); len(acc.MCPServers) != 0 || len(acc.Skills) != 0 {
		t.Errorf("未启用/其他插件定义不应获得 alpha 权限: %+v", acc)
	}

	// 启用 beta：通配置 All；重名短名不再可解析，限定名与唯一短名仍可。
	if err := plugins.SetEnabled("beta", true); err != nil {
		t.Fatal(err)
	}
	if _, ok := catalog.ResolveSubagent("reviewer"); ok {
		t.Error("短名重复时不应解析")
	}
	betaReviewer, ok := catalog.ResolveSubagent("beta:reviewer")
	if !ok || betaReviewer.Description != "Beta 审查者" {
		t.Errorf("beta:reviewer 解析不符: %+v ok=%v", betaReviewer, ok)
	}
	betaPlanner, ok := catalog.ResolveSubagent("planner")
	if !ok || betaPlanner.Type != "beta:planner" || betaPlanner.Description != "Beta 计划者" {
		t.Errorf("唯一短名 planner 解析不符: %+v ok=%v", betaPlanner, ok)
	}
	enabled := catalog.ListSubagents()
	if len(enabled) != 3 {
		t.Fatalf("ListSubagents = %+v", enabled)
	}
	for i, want := range []string{"alpha:reviewer", "beta:planner", "beta:reviewer"} {
		if enabled[i].Type != want {
			t.Errorf("ListSubagents[%d] = %q, want %q", i, enabled[i].Type, want)
		}
	}
	// beta 通配只展开自身声明的组件，不跨插件、不置 All。
	betaAcc := catalog.SubagentAccess(&betaReviewer)
	if betaAcc.AllMCPServers || betaAcc.AllSkills {
		t.Errorf("通配应展开为自身集合而非 All: %+v", betaAcc)
	}
	if len(betaAcc.MCPServers) != 1 || !betaAcc.MCPServers["beta__search"] {
		t.Errorf("beta MCPServers 应仅含 beta__search: %v", betaAcc.MCPServers)
	}
	if len(betaAcc.Skills) != 1 || !betaAcc.Skills["beta:beta-skill"] {
		t.Errorf("beta Skills 应仅含 beta:beta-skill: %v", betaAcc.Skills)
	}
	if betaAcc.MCPServers["alpha__fetch"] || betaAcc.Skills["alpha:hello"] {
		t.Errorf("beta 通配不应包含 alpha 组件: %+v", betaAcc)
	}
	// alpha 仍只拿到自己的显式声明。
	alphaAcc := catalog.SubagentAccess(&def)
	if alphaAcc.MCPServers["beta__search"] || alphaAcc.Skills["beta:beta-skill"] {
		t.Errorf("alpha 不应拿到 beta 组件: %+v", alphaAcc)
	}
	if len(alphaAcc.MCPServers) != 1 || len(alphaAcc.Skills) != 1 {
		t.Errorf("alpha 权限在启用 beta 后应保持不变: %+v", alphaAcc)
	}

	// 停用 alpha：仅剩 beta 权限，alpha 的定义与权限消失。
	if err := plugins.SetEnabled("alpha", false); err != nil {
		t.Fatal(err)
	}
	if _, ok := catalog.ResolveSubagent("alpha:reviewer"); ok {
		t.Error("停用后不应解析 alpha:reviewer")
	}
	if got := catalog.ListSubagents(); len(got) != 2 || got[0].Type != "beta:planner" || got[1].Type != "beta:reviewer" {
		t.Errorf("停用 alpha 后 ListSubagents 应只剩 beta: %+v", got)
	}
	if acc := catalog.SubagentAccess(&def); len(acc.MCPServers) != 0 || len(acc.Skills) != 0 {
		t.Errorf("停用后 alpha 定义不应保留权限: %+v", acc)
	}
	betaAcc = catalog.SubagentAccess(&betaReviewer)
	if len(betaAcc.MCPServers) != 1 || !betaAcc.MCPServers["beta__search"] ||
		len(betaAcc.Skills) != 1 || !betaAcc.Skills["beta:beta-skill"] {
		t.Errorf("beta 通配权限应保持: %+v", betaAcc)
	}
}

func TestNilPluginSubagentCatalog(t *testing.T) {
	var c *pluginSubagentCatalog
	if _, ok := c.ResolveSubagent("x"); ok {
		t.Error("nil 目录不应解析")
	}
	if got := c.ListSubagents(); len(got) != 0 {
		t.Errorf("nil 目录不应列出子代理: %+v", got)
	}
	if acc := c.SubagentAccess(nil); len(acc.MCPServers) != 0 || len(acc.Skills) != 0 {
		t.Errorf("nil 目录应返回空访问策略: %+v", acc)
	}
	if acc := c.SubagentAccess(&agent.SubagentDef{Type: "alpha:reviewer"}); len(acc.MCPServers) != 0 || len(acc.Skills) != 0 {
		t.Errorf("nil 目录对具名定义也应返回空访问策略: %+v", acc)
	}
}

// 用户自定义子代理：同名时优先于插件短名，插件限定名仍可解析；
// 其 MCP/技能权限来自自身配置，不沿用插件 subagentAccess 隔离规则。
func TestSubagentCatalogUserDefinedPriorityAndAccess(t *testing.T) {
	dataDir := t.TempDir()
	cfg := config.LoadConfigFrom(filepath.Join(dataDir, "config.json"))
	plugins := plugin.NewManager(dataDir, cfg)
	catalog := &pluginSubagentCatalog{m: plugins, cfg: cfg}

	src := t.TempDir()
	writePluginFixtureFile(t, src, "plugin.json", `{
		"name": "alpha",
		"version": "1.0.0",
		"subagentAccess": {"mcpServers": ["fetch"], "skills": ["hello"]},
		"mcpServers": {"fetch": {"type": "http", "url": "https://alpha.example/mcp"}}
	}`)
	writePluginFixtureFile(t, src, "skills/hello/SKILL.md", pluginTestSkillMD)
	writePluginFixtureFile(t, src, "agents/reviewer.md", `---
name: reviewer
description: 插件审查者
tools: read_file
---
插件提示
`)
	if _, err := plugins.InstallDir(src); err != nil {
		t.Fatalf("InstallDir: %v", err)
	}
	if err := plugins.SetEnabled("alpha", true); err != nil {
		t.Fatal(err)
	}

	if err := cfg.SaveSubagent(config.SubagentDef{
		Name:        "reviewer",
		Description: "用户审查者",
		Model:       "user-model",
		MaxTurns:    18,
		Tools:       []string{"read_file", "mcp__alpha__*"},
		Prompt:      "用户提示",
		MCPServers:  []string{"alpha__fetch", "user-fs"},
		Skills:      []string{"alpha:hello"},
	}); err != nil {
		t.Fatalf("SaveSubagent: %v", err)
	}

	// ListSubagents 同时包含用户自定义与插件限定名（按名称排序）。
	listed := catalog.ListSubagents()
	if len(listed) != 2 || listed[0].Type != "alpha:reviewer" || listed[1].Type != "reviewer" ||
		listed[1].Description != "用户审查者" {
		t.Errorf("ListSubagents 应包含用户与插件子代理: %+v", listed)
	}

	// 用户定义优先于插件唯一短名；插件限定名仍指向插件定义。
	def, ok := catalog.ResolveSubagent("reviewer")
	if !ok || def.Type != "reviewer" || def.Description != "用户审查者" || def.Model != "user-model" ||
		def.MaxTurns != 18 || def.Prompt != "用户提示" || strings.Join(def.Tools, ",") != "read_file,mcp__alpha__*" {
		t.Errorf("用户子代理解析不符: %+v ok=%v", def, ok)
	}
	acc := catalog.SubagentAccess(&def)
	if acc.AllMCPServers || acc.AllSkills {
		t.Errorf("显式权限不应置 All: %+v", acc)
	}
	for _, key := range []string{"alpha__fetch", "user-fs"} {
		if !acc.MCPServers[key] {
			t.Errorf("用户子代理 MCPServers 缺少 %q: %v", key, acc.MCPServers)
		}
	}
	if !acc.Skills["alpha:hello"] || len(acc.Skills) != 1 {
		t.Errorf("用户子代理 Skills 不符: %v", acc.Skills)
	}

	pluginDef, ok := catalog.ResolveSubagent("alpha:reviewer")
	if !ok || pluginDef.Type != "alpha:reviewer" || pluginDef.Description != "插件审查者" {
		t.Errorf("插件限定名应仍解析插件定义: %+v ok=%v", pluginDef, ok)
	}
	pluginAcc := catalog.SubagentAccess(&pluginDef)
	if len(pluginAcc.MCPServers) != 1 || !pluginAcc.MCPServers["alpha__fetch"] ||
		len(pluginAcc.Skills) != 1 || !pluginAcc.Skills["alpha:hello"] {
		t.Errorf("插件子代理隔离权限不应变化: %+v", pluginAcc)
	}

	// 删除用户定义后短名回落到插件短名；缺失用户配置的普通名称无插件权限。
	if err := cfg.DeleteSubagent("reviewer"); err != nil {
		t.Fatal(err)
	}
	if got, ok := catalog.ResolveSubagent("reviewer"); !ok || got.Type != "alpha:reviewer" {
		t.Errorf("删除后短名应回落到插件子代理: %+v ok=%v", got, ok)
	}
	if acc := catalog.SubagentAccess(&agent.SubagentDef{Type: "missing-user"}); len(acc.MCPServers) != 0 ||
		len(acc.Skills) != 0 || acc.AllMCPServers || acc.AllSkills {
		t.Errorf("不存在的用户子代理应返回空权限: %+v", acc)
	}

	// 用户显式通配权限转换为 All 标记。
	if err := cfg.SaveSubagent(config.SubagentDef{
		Name: "all-access", MCPServers: []string{"*"}, Skills: []string{"*"},
	}); err != nil {
		t.Fatal(err)
	}
	allDef, ok := catalog.ResolveSubagent("all-access")
	if !ok {
		t.Fatal("all-access 应解析")
	}
	allAcc := catalog.SubagentAccess(&allDef)
	if !allAcc.AllMCPServers || !allAcc.AllSkills {
		t.Errorf("通配权限应转 All: %+v", allAcc)
	}
}
