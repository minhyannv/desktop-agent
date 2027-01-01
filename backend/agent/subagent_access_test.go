package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"

	"desktop-agent/backend/config"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/plan"
	"desktop-agent/backend/session"
	"desktop-agent/backend/skill"
	"desktop-agent/backend/tools"
	"desktop-agent/backend/workspace"
)

// fakeSubagentCatalog 为单测提供具名子代理定义与访问策略。
// 默认子代理（def == nil）及非 demo:reviewer 定义不授予插件访问权限，用于验证按 def 隔离。
type fakeSubagentCatalog struct {
	defs        map[string]SubagentDef
	access      SubagentAccess
	accessByKey map[string]SubagentAccess
}

func (f *fakeSubagentCatalog) ResolveSubagent(name string) (SubagentDef, bool) {
	def, ok := f.defs[name]
	return def, ok
}

func (f *fakeSubagentCatalog) ListSubagents() []SubagentDef {
	out := make([]SubagentDef, 0, len(f.defs))
	for _, def := range f.defs {
		out = append(out, def)
	}
	return out
}

func (f *fakeSubagentCatalog) SubagentAccess(def *SubagentDef) SubagentAccess {
	if def == nil {
		return SubagentAccess{}
	}
	if f.accessByKey != nil {
		return f.accessByKey[def.Type]
	}
	if def.Type != "demo:reviewer" {
		return SubagentAccess{}
	}
	return f.access
}

// fakeSubagentMCP 实现 Agent 的 MCPToolbox 与 SubagentMCPToolbox，记录子代理池组装参数。
type fakeSubagentMCP struct {
	allowServers map[string]bool
	allowAll     bool
	reserved     map[string]bool
	calls        []string
}

func (f *fakeSubagentMCP) AssembleToolPool(
	builtinDefs []openai.ChatCompletionToolUnionParam, reserved map[string]bool,
) ([]openai.ChatCompletionToolUnionParam, map[string]func(context.Context, map[string]any) string) {
	return builtinDefs, map[string]func(context.Context, map[string]any) string{}
}

func (f *fakeSubagentMCP) ConnectedServers() []string { return nil }

func (f *fakeSubagentMCP) AssembleSubagentToolPool(
	reserved map[string]bool, allowServers map[string]bool, allowAll bool,
) ([]openai.ChatCompletionToolUnionParam, map[string]func(context.Context, map[string]any) string) {
	f.reserved = make(map[string]bool, len(reserved))
	for k, v := range reserved {
		f.reserved[k] = v
	}
	f.allowServers = make(map[string]bool, len(allowServers))
	for k, v := range allowServers {
		f.allowServers[k] = v
	}
	f.allowAll = allowAll
	handler := func(name string) func(context.Context, map[string]any) string {
		return func(_ context.Context, args map[string]any) string {
			f.calls = append(f.calls, name)
			if q, ok := args["q"].(string); ok {
				return name + ":" + q
			}
			return name
		}
	}
	defs := []openai.ChatCompletionToolUnionParam{}
	handlers := map[string]func(context.Context, map[string]any) string{}
	for _, name := range []string{"mcp__demo__fetch", "mcp__demo__secret"} {
		if allowAll || allowServers["demo__fetch"] && name == "mcp__demo__fetch" {
			defs = append(defs, openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{Name: name}))
			handlers[name] = handler(name)
		}
	}
	return defs, handlers
}

const agentTestUserSkill = "---\nname: mine\ndescription: 用户技能\n---\n\nDo user thing.\n"

// newSubagentAccessFixture 构造带用户技能、两个插件技能、配置中心与 fake 子代理目录的 Agent。
func newSubagentAccessFixture(t *testing.T, access SubagentAccess) (*Agent, *fakeSubagentMCP, *skill.SkillCatalog) {
	t.Helper()
	dataDir := t.TempDir()
	cfg := config.LoadConfigFrom(filepath.Join(dataDir, "config.json"))
	if err := os.MkdirAll(filepath.Join(dataDir, "skills", "mine"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "skills", "mine", "SKILL.md"), []byte(agentTestUserSkill), 0o644); err != nil {
		t.Fatal(err)
	}
	catalog := skill.NewSkillCatalog(filepath.Join(dataDir, "skills"))
	extDir := filepath.Join(dataDir, "ext")
	if err := os.MkdirAll(filepath.Join(extDir, "references"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extDir, "references", "a.txt"), []byte("ext ref"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := catalog.SetExternalSkills(map[string][]skill.ExternalSkill{
		"plugin:demo": {
			{Name: "demo:hello", Dir: extDir, Skill: skill.Skill{
				Frontmatter:  skill.Frontmatter{Name: "hello", Description: "插件技能 hello"},
				Instructions: "Do hello thing.",
			}},
			{Name: "demo:other", Dir: extDir, Skill: skill.Skill{
				Frontmatter:  skill.Frontmatter{Name: "other", Description: "未开放技能"},
				Instructions: "Do secret thing.",
			}},
		},
	}); err != nil {
		t.Fatalf("SetExternalSkills: %v", err)
	}
	mcpFake := &fakeSubagentMCP{}
	ag := NewAgent(Params{
		Cfg:       cfg,
		Tools:     tools.NewToolRegistry(),
		Hooks:     hooks.NewHookSystem(),
		Catalog:   catalog,
		Workspace: workspace.NewRoot(dataDir, workspace.Options{}),
		DataDir:   dataDir,
		Todos:     plan.NewStore(),
		Sessions:  session.NewStore(filepath.Join(dataDir, "sessions")),
		Subagents: &fakeSubagentCatalog{
			defs: map[string]SubagentDef{
				"demo:reviewer": {
					Type:        "demo:reviewer",
					Description: "代码审查子代理",
					Tools:       []string{"read_file", "get_current_time", "load_skill", "mcp__demo__fetch", "mystery"},
					Prompt:      "你是审查者。",
				},
			},
			access: access,
		},
	})
	ag.mcp = mcpFake
	return ag, mcpFake, catalog
}

// 未配置技能（nil）与空列表同义：不注入技能目录、不开放技能工具；只有显式选中的技能才可见。
func TestSubagentPromptExcludesUnconfiguredSkills(t *testing.T) {
	ag, _, _ := newSubagentAccessFixture(t, SubagentAccess{
		MCPServers: map[string]bool{},
	})
	def := &SubagentDef{Type: "demo:reviewer", Prompt: "你是审查者。", Tools: []string{"read_file", "grep"}}
	prompt := ag.subagentSystemPromptFor(def)
	if !strings.HasPrefix(prompt, "你是审查者。") {
		t.Errorf("具名提示应位于最前:\n%s", prompt)
	}
	for _, skillName := range []string{"mine", "demo:hello", "demo:other"} {
		if strings.Contains(prompt, skillName) {
			t.Errorf("未配置技能时不应出现技能 %q:\n%s", skillName, prompt)
		}
	}
	defs, _, _ := ag.subagentRuntime(def)
	visible := map[string]bool{}
	for _, d := range defs {
		if d.OfFunction != nil {
			visible[d.OfFunction.Function.Name] = true
		}
	}
	if !visible["read_file"] || !visible["grep"] || visible["load_skill"] || visible["list_skills"] || visible["bash"] {
		t.Errorf("零技能子代理只应暴露已允许的普通工具: %v", visible)
	}

	// 默认子代理以及其他未配置技能的具名子代理同样默认零技能。
	strictAg, _, _ := newSubagentAccessFixture(t, SubagentAccess{
		MCPServers: map[string]bool{"demo__fetch": true},
	})
	strict := strictAg.subagentSystemPromptFor(nil)
	for _, skillName := range []string{"mine", "demo:hello", "demo:other"} {
		if strings.Contains(strict, skillName) {
			t.Errorf("默认子代理(未配置)不应可见技能 %q:\n%s", skillName, strict)
		}
	}
	other := strictAg.subagentSystemPromptFor(&SubagentDef{Type: "other:reviewer", Prompt: "其他", Tools: []string{"read_file", "grep"}})
	for _, skillName := range []string{"mine", "demo:hello", "demo:other"} {
		if strings.Contains(other, skillName) {
			t.Errorf("未配置技能的具名子代理不应可见技能 %q:\n%s", skillName, other)
		}
	}
	_, _, defaultMCP := strictAg.subagentRuntime(nil)
	if len(defaultMCP) != 0 {
		t.Errorf("默认子代理不应组装 MCP handler: %+v", defaultMCP)
	}

	// 显式选中技能后才注入目录并开放技能工具。
	selected := &SubagentDef{Type: "demo:reviewer", Prompt: "你是审查者。", Tools: []string{"read_file"}, Skills: []string{"demo:hello"}}
	picked := ag.subagentSystemPromptFor(selected)
	if !strings.Contains(picked, "demo:hello") {
		t.Errorf("选中技能应出现在提示中:\n%s", picked)
	}
	for _, skillName := range []string{"mine", "demo:other"} {
		if strings.Contains(picked, skillName) {
			t.Errorf("未选中技能 %q 不应出现在提示中:\n%s", skillName, picked)
		}
	}
}

func TestSubagentRuntimeToolPermissionsAndMCPAccess(t *testing.T) {
	ag, mcpFake, _ := newSubagentAccessFixture(t, SubagentAccess{
		MCPServers: map[string]bool{"demo__fetch": true},
	})
	// MCP 工具由 可用 MCP 服务器单独控制，不需要出现在可用工具列表中。
	def := &SubagentDef{
		Type:   "demo:reviewer",
		Tools:  []string{"read_file", "get_current_time", "mystery"},
		Skills: []string{"demo:hello"},
		Prompt: "你是审查者。",
	}
	defs, reg, handlers := ag.subagentRuntime(def)

	visible := map[string]bool{}
	for _, d := range defs {
		if d.OfFunction != nil {
			visible[d.OfFunction.Function.Name] = true
		}
	}
	for _, want := range []string{"read_file", "load_skill", "list_skills", "load_skill_resource", "get_current_time", "mcp__demo__fetch"} {
		if !visible[want] {
			t.Errorf("子代理工具定义缺少 %q: %v", want, visible)
		}
	}
	for _, unwanted := range []string{"bash", "write_file", "mcp__demo__secret"} {
		if visible[unwanted] {
			t.Errorf("子代理工具定义不应包含 %q: %v", unwanted, visible)
		}
	}

	// 传给 MCP 子代理池的允许集合来自访问策略；reserved 包含内置工具名。
	if mcpFake.allowAll || !mcpFake.allowServers["demo__fetch"] || mcpFake.allowServers["demo__secret"] {
		t.Errorf("MCP allowServers 不符: %+v all=%v", mcpFake.allowServers, mcpFake.allowAll)
	}
	if !mcpFake.reserved["read_file"] || !mcpFake.reserved["load_skill"] {
		t.Errorf("reserved 应包含子代理工具名: %+v", mcpFake.reserved)
	}
	if reg.Get("bash") == nil {
		// reg 是克隆的完整工具表，执行层再用 allowTools 过滤；bash 仍存在于表内但不能执行。
		t.Log("克隆工具表未包含 bash")
	}

	ctx := context.Background()
	// 可用工具内的调用可执行。
	out := ag.runSubagentToolCall(ctx, "run-1",
		fakeToolCall("get_current_time", `{}`), reg, handlers, def.Tools)
	if strings.Contains(out, "not available") || strings.Contains(out, "Unknown:") {
		t.Errorf("允许范围内 get_current_time 应可执行: %q", out)
	}
	// 允许范围外内置工具被拒绝。
	out = ag.runSubagentToolCall(ctx, "run-1",
		fakeToolCall("bash", `{"command":"echo hi"}`), reg, handlers, def.Tools)
	if !strings.Contains(out, `tool "bash" is not available to this subagent`) {
		t.Errorf("不在可用工具内的工具应拒绝: %q", out)
	}
	// 可用工具内但未注册的工具返回 Unknown。
	out = ag.runSubagentToolCall(ctx, "run-1",
		fakeToolCall("mystery", `{}`), reg, handlers, def.Tools)
	if !strings.Contains(out, "Unknown: mystery") {
		t.Errorf("未知工具应返回 Unknown: %q", out)
	}
	// MCP handler 经子代理运行时分发。
	out = ag.runSubagentToolCall(ctx, "run-1",
		fakeToolCall("mcp__demo__fetch", `{"q":"abc"}`), reg, handlers, def.Tools)
	if out != "mcp__demo__fetch:abc" {
		t.Errorf("MCP handler 分发结果不符: %q", out)
	}
	if len(mcpFake.calls) != 1 || mcpFake.calls[0] != "mcp__demo__fetch" {
		t.Errorf("MCP handler 调用记录 = %v", mcpFake.calls)
	}

	// 技能工具由 def.Skills 可用技能列表控制：选中的可加载，未选中的拒绝，且不依赖可用工具列表。
	allowOut := ag.runSubagentToolCall(ctx, "run-1",
		fakeToolCall("load_skill", `{"name":"demo:hello"}`), reg, handlers, def.Tools)
	if !strings.Contains(allowOut, "Do hello thing.") {
		t.Errorf("选中技能应可加载: %q", allowOut)
	}
	otherOut := ag.runSubagentToolCall(ctx, "run-1",
		fakeToolCall("load_skill", `{"name":"demo:other"}`), reg, handlers, def.Tools)
	if !strings.Contains(otherOut, "not found") {
		t.Errorf("未选中技能应拒绝加载: %q", otherOut)
	}
	userOut := ag.runSubagentToolCall(ctx, "run-1",
		fakeToolCall("load_skill", `{"name":"mine"}`), reg, handlers, def.Tools)
	if !strings.Contains(userOut, "not found") {
		t.Errorf("未选中的用户技能应拒绝加载: %q", userOut)
	}
}

func TestToolAllowedPatterns(t *testing.T) {
	if toolAllowed(nil, "anything") || toolAllowed([]string{}, "anything") {
		t.Error("空工具列表应不允许任何工具")
	}
	if !toolAllowed([]string{"read_file"}, "read_file") {
		t.Error("精确匹配应允许")
	}
	if toolAllowed([]string{"read_file"}, "write_file") {
		t.Error("不匹配应拒绝")
	}
	if !toolAllowed([]string{"mcp__demo__*"}, "mcp__demo__fetch") {
		t.Error("* 后缀通配应匹配前缀")
	}
	if toolAllowed([]string{"mcp__demo__*"}, "mcp__other__fetch") {
		t.Error("通配不应匹配其他前缀")
	}
	if !toolAllowed([]string{"a*", "b"}, "abc") || !toolAllowed([]string{"a*", "b"}, "b") {
		t.Error("多项可用工具任一匹配即允许")
	}
}

func TestSpawnNamedSubagentUnknownType(t *testing.T) {
	ag, _, _ := newSubagentAccessFixture(t, SubagentAccess{})
	out := ag.SpawnNamedSubagent(context.Background(), "missing:type", "do work")
	if !strings.Contains(out, `unknown subagent_type "missing:type"`) {
		t.Errorf("未知具名子代理应返回错误: %q", out)
	}
	// nil 目录同样返回未知类型错误，不去启动 LLM。
	bare := &Agent{}
	if got := bare.SpawnNamedSubagent(context.Background(), "x", "y"); !strings.Contains(got, "unknown subagent_type") {
		t.Errorf("无目录时也应返回未知类型错误: %q", got)
	}
}

// 零工具子代理不暴露任何工具定义，也不注入技能说明。
func TestSubagentRuntimeZeroTools(t *testing.T) {
	ag, _, _ := newSubagentAccessFixture(t, SubagentAccess{
		MCPServers: map[string]bool{"demo__fetch": true},
	})
	def := &SubagentDef{Type: "chat-only", Prompt: "纯对话", Skills: []string{}}
	defs, _, handlers := ag.subagentRuntime(def)
	if len(defs) != 0 || len(handlers) != 0 {
		t.Errorf("零工具子代理不应有工具定义或 MCP handler: defs=%d handlers=%v", len(defs), handlers)
	}
	prompt := ag.subagentSystemPromptFor(def)
	if strings.Contains(prompt, "<available_skills>") || strings.Contains(prompt, "demo:hello") {
		t.Errorf("零工具子代理不应注入技能说明:\n%s", prompt)
	}
}

// 子代理可用技能只注入选中的技能，并拒绝 load_skill 加载未选中的技能。
func TestSubagentSkillSelectionFiltersCatalogAndTools(t *testing.T) {
	ag, _, _ := newSubagentAccessFixture(t, SubagentAccess{})
	def := &SubagentDef{
		Type:   "scoped",
		Prompt: "只用一个技能",
		Tools:  []string{"read_file"},
		Skills: []string{"demo:hello"},
	}
	prompt := ag.subagentSystemPromptFor(def)
	if !strings.Contains(prompt, "demo:hello") {
		t.Fatalf("选中技能应出现在提示中:\n%s", prompt)
	}
	for _, unwanted := range []string{"mine", "demo:other"} {
		if strings.Contains(prompt, "<name>\n"+unwanted) {
			t.Errorf("未选中技能 %q 不应出现在提示中:\n%s", unwanted, prompt)
		}
	}
	defs, reg, _ := ag.subagentRuntime(def)
	visible := map[string]bool{}
	for _, d := range defs {
		if d.OfFunction != nil {
			visible[d.OfFunction.Function.Name] = true
		}
	}
	if !visible["load_skill"] || !visible["list_skills"] || visible["bash"] {
		t.Errorf("技能工具应自动加入且普通工具仍按可用工具过滤: %v", visible)
	}
	tool := reg.Get("list_skills")
	if tool == nil {
		t.Fatal("工具表缺少 list_skills")
	}
	out, _ := tool.Execute("{}")
	if !strings.Contains(out, "demo:hello") || strings.Contains(out, "mine") || strings.Contains(out, "demo:other") {
		t.Errorf("list_skills 应只返回选中的技能:\n%s", out)
	}
	load := reg.Get("load_skill")
	if load == nil {
		t.Fatal("工具表缺少 load_skill")
	}
	if out, status := load.Execute(`{"name":"mine"}`); status == "success" && !strings.Contains(out, "not found") {
		t.Errorf("未选中技能应被拒绝: %s", out)
	}
	if _, status := load.Execute(`{"name":"demo:hello"}`); status != "success" {
		t.Errorf("选中技能应可加载: status=%s", status)
	}
}
