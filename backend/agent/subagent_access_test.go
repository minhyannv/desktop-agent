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

func TestSubagentPromptIncludesAllSkills(t *testing.T) {
	ag, _, _ := newSubagentAccessFixture(t, SubagentAccess{
		MCPServers: map[string]bool{},
	})
	def := &SubagentDef{Type: "demo:reviewer", Prompt: "你是审查者。", Tools: config.DefaultSubagentTools()}
	prompt := ag.subagentSystemPromptFor(def)
	if !strings.HasPrefix(prompt, "你是审查者。") {
		t.Errorf("具名提示应位于最前:\n%s", prompt)
	}
	for _, skillName := range []string{"mine", "demo:hello", "demo:other"} {
		if !strings.Contains(prompt, skillName) {
			t.Errorf("全部已启用技能都应出现在提示中，缺少 %q:\n%s", skillName, prompt)
		}
	}
	if !strings.Contains(prompt, timeSection) {
		t.Errorf("提示应包含时间说明:\n%s", prompt)
	}

	// 默认子代理与其他插件子代理同样能看到全部技能；MCP 仍按访问策略隔离。
	strictAg, _, _ := newSubagentAccessFixture(t, SubagentAccess{
		MCPServers: map[string]bool{"demo__fetch": true},
	})
	strict := strictAg.subagentSystemPromptFor(nil)
	for _, skillName := range []string{"mine", "demo:hello", "demo:other"} {
		if !strings.Contains(strict, skillName) {
			t.Errorf("默认子代理应可见全部技能，缺少 %q:\n%s", skillName, strict)
		}
	}
	other := strictAg.subagentSystemPromptFor(&SubagentDef{Type: "other:reviewer", Prompt: "其他插件", Tools: config.DefaultSubagentTools()})
	for _, skillName := range []string{"mine", "demo:hello", "demo:other"} {
		if !strings.Contains(other, skillName) {
			t.Errorf("其他插件子代理应可见全部技能，缺少 %q:\n%s", skillName, other)
		}
	}
	_, _, defaultMCP := strictAg.subagentRuntime(nil)
	if len(defaultMCP) != 0 {
		t.Errorf("默认子代理不应组装 MCP handler: %+v", defaultMCP)
	}
}

func TestSubagentRuntimeToolAllowlistAndMCPAccess(t *testing.T) {
	ag, mcpFake, _ := newSubagentAccessFixture(t, SubagentAccess{
		MCPServers: map[string]bool{"demo__fetch": true},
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

	// 技能工具不按插件维度限制：用户技能与各插件技能都可加载。
	allowOut := ag.runSubagentToolCall(ctx, "run-1",
		fakeToolCall("load_skill", `{"name":"demo:hello"}`), reg, handlers, def.Tools)
	if !strings.Contains(allowOut, "Do hello thing.") {
		t.Errorf("插件技能应可加载: %q", allowOut)
	}
	otherOut := ag.runSubagentToolCall(ctx, "run-1",
		fakeToolCall("load_skill", `{"name":"demo:other"}`), reg, handlers, def.Tools)
	if !strings.Contains(otherOut, "Do secret thing.") {
		t.Errorf("其他插件技能也应可加载: %q", otherOut)
	}
	userOut := ag.runSubagentToolCall(ctx, "run-1",
		fakeToolCall("load_skill", `{"name":"mine"}`), reg, handlers, def.Tools)
	if !strings.Contains(userOut, "Do user thing.") {
		t.Errorf("用户技能应可加载: %q", userOut)
	}
}

func TestToolAllowedPatterns(t *testing.T) {
	if toolAllowed(nil, "anything") || toolAllowed([]string{}, "anything") {
		t.Error("空白名单应不允许任何工具")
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

// 零工具子代理不暴露任何工具定义，也不注入时间/技能说明。
func TestSubagentRuntimeZeroTools(t *testing.T) {
	ag, _, _ := newSubagentAccessFixture(t, SubagentAccess{
		MCPServers: map[string]bool{"demo__fetch": true},
	})
	def := &SubagentDef{Type: "chat-only", Prompt: "纯对话"}
	defs, _, handlers := ag.subagentRuntime(def)
	if len(defs) != 0 || len(handlers) != 0 {
		t.Errorf("零工具子代理不应有工具定义或 MCP handler: defs=%d handlers=%v", len(defs), handlers)
	}
	prompt := ag.subagentSystemPromptFor(def)
	if strings.Contains(prompt, timeSection) || strings.Contains(prompt, skillSection) || strings.Contains(prompt, "demo:hello") {
		t.Errorf("零工具子代理不应注入时间/技能说明:\n%s", prompt)
	}
}
