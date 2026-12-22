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

func TestSubagentPromptFiltersSkillsByAccess(t *testing.T) {
	ag, _, _ := newSubagentAccessFixture(t, SubagentAccess{
		MCPServers: map[string]bool{},
		Skills:     map[string]bool{"demo:hello": true},
	})
	def := &SubagentDef{Type: "demo:reviewer", Prompt: "你是审查者。"}
	prompt := ag.subagentSystemPromptFor(def)
	if !strings.HasPrefix(prompt, "你是审查者。") {
		t.Errorf("具名提示应位于最前:\n%s", prompt)
	}
	if !strings.Contains(prompt, "mine") || !strings.Contains(prompt, "demo:hello") {
		t.Errorf("可见技能应包含用户技能与已开放插件技能:\n%s", prompt)
	}
	if strings.Contains(prompt, "demo:other") {
		t.Errorf("未开放插件技能不应出现在提示中:\n%s", prompt)
	}
	if !strings.Contains(prompt, timeSection) {
		t.Errorf("提示应包含时间说明:\n%s", prompt)
	}

	// 默认子代理（nil 定义）即使目录声明了访问策略，也不可见任何插件技能；
	// 非所属插件的 def 同样拿不到权限。
	strictAg, _, _ := newSubagentAccessFixture(t, SubagentAccess{
		MCPServers: map[string]bool{"demo__fetch": true},
		Skills:     map[string]bool{"demo:hello": true},
	})
	strict := strictAg.subagentSystemPromptFor(nil)
	if !strings.Contains(strict, "mine") {
		t.Errorf("用户技能应始终可见:\n%s", strict)
	}
	if strings.Contains(strict, "demo:hello") || strings.Contains(strict, "demo:other") {
		t.Errorf("默认子代理不应可见插件技能:\n%s", strict)
	}
	other := strictAg.subagentSystemPromptFor(&SubagentDef{Type: "other:reviewer", Prompt: "其他插件"})
	if strings.Contains(other, "demo:hello") {
		t.Errorf("其他插件子代理不应拿到 demo 权限:\n%s", other)
	}
	_, _, defaultMCP := strictAg.subagentRuntime(nil)
	if len(defaultMCP) != 0 {
		t.Errorf("默认子代理不应组装 MCP handler: %+v", defaultMCP)
	}
}

func TestSubagentRuntimeToolAllowlistAndMCPAccess(t *testing.T) {
	ag, mcpFake, _ := newSubagentAccessFixture(t, SubagentAccess{
		MCPServers: map[string]bool{"demo__fetch": true},
		Skills:     map[string]bool{"demo:hello": true},
	})
	def := &SubagentDef{
		Type:   "demo:reviewer",
		Tools:  []string{"read_file", "load_skill", "mcp__demo__fetch", "get_current_time", "mystery"},
		Prompt: "你是审查者。",
	}
	defs, reg, handlers := ag.subagentRuntime(def)

	visible := map[string]bool{}
	for _, d := range defs {
		if d.OfFunction != nil {
			visible[d.OfFunction.Function.Name] = true
		}
	}
	for _, want := range []string{"read_file", "load_skill", "get_current_time", "mcp__demo__fetch"} {
		if !visible[want] {
			t.Errorf("子代理工具定义缺少 %q: %v", want, visible)
		}
	}
	for _, unwanted := range []string{"bash", "write_file", "list_skills", "mcp__demo__secret"} {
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
	// 白名单内工具可执行。
	out := ag.runSubagentToolCall(ctx, "run-1",
		fakeToolCall("get_current_time", `{}`), reg, handlers, def.Tools)
	if strings.Contains(out, "not available") || strings.Contains(out, "Unknown:") {
		t.Errorf("白名单内 get_current_time 应可执行: %q", out)
	}
	// 白名单外内置工具被拒绝。
	out = ag.runSubagentToolCall(ctx, "run-1",
		fakeToolCall("bash", `{"command":"echo hi"}`), reg, handlers, def.Tools)
	if !strings.Contains(out, `tool "bash" is not available to this subagent`) {
		t.Errorf("白名单外工具应拒绝: %q", out)
	}
	// 白名单内但未注册的工具返回 Unknown。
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

	// load_skill 经受限技能视图：允许的技能可加载，未允许的插件技能报 not found。
	allowOut := ag.runSubagentToolCall(ctx, "run-1",
		fakeToolCall("load_skill", `{"name":"demo:hello"}`), reg, handlers, def.Tools)
	if !strings.Contains(allowOut, "Do hello thing.") {
		t.Errorf("允许的插件技能应可加载: %q", allowOut)
	}
	denyOut := ag.runSubagentToolCall(ctx, "run-1",
		fakeToolCall("load_skill", `{"name":"demo:other"}`), reg, handlers, def.Tools)
	if !strings.Contains(denyOut, "skill not found") {
		t.Errorf("未开放插件技能应拒绝加载: %q", denyOut)
	}
	// 用户技能不受限制。
	userOut := ag.runSubagentToolCall(ctx, "run-1",
		fakeToolCall("load_skill", `{"name":"mine"}`), reg, handlers, def.Tools)
	if !strings.Contains(userOut, "Do user thing.") {
		t.Errorf("用户技能应可加载: %q", userOut)
	}
}

func TestSubagentSkillsRestrictedView(t *testing.T) {
	_, _, catalog := newSubagentAccessFixture(t, SubagentAccess{})
	view := &subagentSkills{
		catalog: catalog,
		allow:   func(name string) bool { return name == "demo:hello" },
	}
	xml := view.ListXML()
	if !strings.Contains(xml, "demo:hello") || !strings.Contains(xml, "mine") || strings.Contains(xml, "demo:other") {
		t.Errorf("受限视图 XML 不符:\n%s", xml)
	}
	if fm, body, err := view.LoadSkill("demo:hello"); err != nil || fm.Name != "demo:hello" || !strings.Contains(body, "Do hello thing.") {
		t.Errorf("允许技能加载失败: fm=%+v body=%q err=%v", fm, body, err)
	}
	if _, _, err := view.LoadSkill("demo:other"); err == nil || !strings.Contains(err.Error(), "skill not found") {
		t.Errorf("未允许技能应报 not found: %v", err)
	}
	if _, err := view.LoadResource("demo:other", "references/a.txt"); err == nil || !strings.Contains(err.Error(), "skill not found") {
		t.Errorf("未允许技能资源应报 not found: %v", err)
	}
	if data, err := view.LoadResource("demo:hello", "references/a.txt"); err != nil || string(data) != "ext ref" {
		t.Errorf("允许技能资源读取失败: %q err=%v", data, err)
	}
	if _, _, err := view.LoadSkill("mine"); err != nil {
		t.Errorf("用户技能应始终可加载: %v", err)
	}

	// 不允许任何插件技能。
	none := &subagentSkills{catalog: catalog, allow: func(string) bool { return false }}
	if strings.Contains(none.ListXML(), "demo:") {
		t.Errorf("不允许时 XML 不应含插件技能:\n%s", none.ListXML())
	}
	if _, _, err := none.LoadSkill("demo:hello"); err == nil {
		t.Error("不允许时插件技能加载应失败")
	}
}

func TestToolAllowedPatterns(t *testing.T) {
	if !toolAllowed(nil, "anything") || !toolAllowed([]string{}, "anything") {
		t.Error("空白名单应允许全部工具")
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
		t.Error("多项白名单任一匹配即允许")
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
