package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// 自定义子代理定义持久化在 config.json，支持新增/覆盖/删除、权限列表归一化与副本隔离。
func TestSubagentPersistenceAndNormalization(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	c := LoadConfigFrom(path)
	if got := c.Subagents(); len(got) != 0 {
		t.Fatalf("默认不应预置子代理: %+v", got)
	}

	in := SubagentDef{
		Name:        "reviewer",
		Description: "  代码审查  ",
		Model:       "  gpt-4.1  ",
		MaxTurns:    12,
		Tools:       []string{" read_file ", "read_file", "", "mcp__demo__*"},
		Prompt:      "  你是审查者。  ",
		MCPServers:  []string{"demo__fetch", " demo__fetch "},
	}
	if err := c.SaveSubagent(in); err != nil {
		t.Fatalf("SaveSubagent: %v", err)
	}
	got, ok := c.Subagent("reviewer")
	if !ok {
		t.Fatal("应能读到 reviewer")
	}
	if got.Description != "代码审查" || got.Model != "gpt-4.1" || got.MaxTurns != 12 || got.Prompt != "你是审查者。" {
		t.Errorf("归一化结果不符: %+v", got)
	}
	if !reflect.DeepEqual(got.Tools, []string{"read_file", "mcp__demo__*"}) {
		t.Errorf("Tools = %v", got.Tools)
	}
	if !reflect.DeepEqual(got.MCPServers, []string{"demo__fetch"}) {
		t.Errorf("MCPServers = %v", got.MCPServers)
	}

	// 返回副本：外部修改不污染内部状态。
	list := c.Subagents()
	list[0].Tools[0] = "mutated"
	got, _ = c.Subagent("reviewer")
	if got.Tools[0] != "read_file" {
		t.Errorf("Subagent 应返回副本: %v", got.Tools)
	}

	// 重启后恢复；同名保存覆盖。
	reloaded := LoadConfigFrom(path)
	got, ok = reloaded.Subagent("reviewer")
	if !ok || got.Model != "gpt-4.1" || !reflect.DeepEqual(got.MCPServers, []string{"demo__fetch"}) {
		t.Fatalf("重启后配置不符: %+v ok=%v", got, ok)
	}
	got.MCPServers = nil
	if err := reloaded.SaveSubagent(got); err != nil {
		t.Fatalf("覆盖保存: %v", err)
	}
	got, _ = reloaded.Subagent("reviewer")
	if len(got.MCPServers) != 0 {
		t.Errorf("清空后不应保留 MCP 服务器: %+v", got)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"subagents"`) || !strings.Contains(string(raw), `"name": "reviewer"`) {
		t.Errorf("config.json 应写入 subagents: %s", raw)
	}

	if err := reloaded.DeleteSubagent("reviewer"); err != nil {
		t.Fatalf("DeleteSubagent: %v", err)
	}
	if _, ok := LoadConfigFrom(path).Subagent("reviewer"); ok {
		t.Error("删除未落盘")
	}
	if err := reloaded.DeleteSubagent("missing"); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Errorf("删除不存在的子代理应报错: %v", err)
	}
}

// 非法定义被拒绝；配置文件中损坏/非法的历史记录加载时跳过而不阻断启动。
func TestSubagentValidationAndNoise(t *testing.T) {
	c := LoadConfigFrom(filepath.Join(t.TempDir(), "config.json"))
	for _, tc := range []struct {
		name string
		def  SubagentDef
		want string
	}{
		{"空名称", SubagentDef{Name: "  "}, "不能为空"},
		{"非法名称", SubagentDef{Name: "Bad_Name"}, "非法"},
		{"保留名称", SubagentDef{Name: DefaultSubagentName}, "保留"},
		{"工具项含空白", SubagentDef{Name: "ok", Tools: []string{"read file"}}, "工具"},
		{"非法通配", SubagentDef{Name: "ok", Tools: []string{"a*b"}}, "工具"},
		{"提示超限", SubagentDef{Name: "ok", Prompt: strings.Repeat("x", maxSubagentPromptBytes+1)}, "64KB"},
		{"轮次上限为负", SubagentDef{Name: "ok", MaxTurns: -1}, "轮次上限"},
		{"轮次上限超限", SubagentDef{Name: "ok", MaxTurns: MaxSubagentMaxTurns + 1}, "轮次上限"},
		{"MCP 通配符", SubagentDef{Name: "ok", MCPServers: []string{"*"}}, "通配符"},
		{"描述超限", SubagentDef{Name: "ok", Description: strings.Repeat("字", MaxSubagentDescRunes+1)}, "描述超过"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := c.SaveSubagent(tc.def); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want contains %q", err, tc.want)
			}
		})
	}
	path := filepath.Join(t.TempDir(), "config.json")
	data := `{"subagents":[
		{"name":"Bad_Name","prompt":"x"},
		{"name":"good","description":"ok","model":"m","tools":["read_file"],"prompt":"p"}
	]}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded := LoadConfigFrom(path)
	all := loaded.Subagents()
	if len(all) != 1 || all[0].Name != "good" || all[0].Model != "m" {
		t.Errorf("应跳过非法记录并保留合法子代理: %+v", all)
	}
}

// 默认子代理配置可编辑并持久化：描述/模型/工具/提示/轮次上限与 MCP 权限落盘，
// 失效模型与非法名称/轮次被拒绝，空模型表示跟随默认模型。
func TestDefaultSubagentConfigPersistenceAndValidation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	c := LoadConfigFrom(path)
	if err := c.SetModels([]ModelConfig{
		{Name: "m1", BaseURL: "https://example.com/v1", APIKey: "k"},
		{Name: "m2", BaseURL: "https://example.com/v1", APIKey: "k"},
	}, "m1"); err != nil {
		t.Fatal(err)
	}
	got := c.DefaultSubagent()
	if got.Name != DefaultSubagentName || got.Description != DefaultSubagentDescription ||
		got.Model != "" || got.Prompt != DefaultSubagentPrompt || got.MaxTurns != 0 ||
		len(got.Tools) != 0 || len(got.MCPServers) != 0 || got.Skills == nil || len(got.Skills) != 0 {
		t.Fatalf("初始默认子代理应为内置默认值（内置通用提示，权限默认不勾选）: %+v", got)
	}

	in := SubagentDef{
		Name:        DefaultSubagentName,
		Description: "  团队默认子代理  ",
		Model:       " m2 ",
		Tools:       []string{" read_file ", "read_file", "grep"},
		Prompt:      "  默认提示正文  ",
		MaxTurns:    15,
		MCPServers:  []string{"demo__fetch"},
	}
	if err := c.SaveDefaultSubagent(in); err != nil {
		t.Fatalf("SaveDefaultSubagent: %v", err)
	}
	got = c.DefaultSubagent()
	if got.Name != DefaultSubagentName || got.Description != "团队默认子代理" ||
		got.Model != "m2" || got.Prompt != "默认提示正文" || got.MaxTurns != 15 {
		t.Errorf("默认子代理归一化结果不符: %+v", got)
	}
	if !reflect.DeepEqual(got.Tools, []string{"read_file", "grep"}) {
		t.Errorf("Tools = %v", got.Tools)
	}
	if !reflect.DeepEqual(got.MCPServers, []string{"demo__fetch"}) {
		t.Errorf("默认子代理 MCP 权限未保存: %+v", got)
	}

	reloaded := LoadConfigFrom(path).DefaultSubagent()
	if reloaded.Description != "团队默认子代理" || reloaded.Model != "m2" ||
		reloaded.Prompt != "默认提示正文" || reloaded.MaxTurns != 15 ||
		!reflect.DeepEqual(reloaded.Tools, []string{"read_file", "grep"}) ||
		!reflect.DeepEqual(reloaded.MCPServers, []string{"demo__fetch"}) {
		t.Errorf("重启后默认子代理配置不符: %+v", reloaded)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"defaultSubagent"`) {
		t.Errorf("config.json 应写入 defaultSubagent: %s", raw)
	}

	for _, tc := range []struct {
		name string
		def  SubagentDef
		want string
	}{
		{"改名", SubagentDef{Name: "other"}, "固定"},
		{"失效模型", SubagentDef{Name: DefaultSubagentName, Model: "gone"}, "不存在"},
		{"轮次超限", SubagentDef{Name: DefaultSubagentName, MaxTurns: MaxSubagentMaxTurns + 1}, "轮次上限"},
		{"非法工具", SubagentDef{Name: DefaultSubagentName, Tools: []string{"a*b"}}, "工具"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := c.SaveDefaultSubagent(tc.def); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want contains %q", err, tc.want)
			}
		})
	}
	// 失败保存不应破坏已有配置。
	if got := c.DefaultSubagent(); got.Model != "m2" || got.MaxTurns != 15 || got.Prompt != "默认提示正文" {
		t.Errorf("校验失败后默认配置被改动: %+v", got)
	}

	// 清空模型与各可选项：跟随默认模型并使用内置默认。
	if err := c.SaveDefaultSubagent(SubagentDef{Name: ""}); err != nil {
		t.Fatalf("清空默认配置: %v", err)
	}
	cleared := LoadConfigFrom(path).DefaultSubagent()
	if cleared.Name != DefaultSubagentName || cleared.Description != DefaultSubagentDescription ||
		cleared.Model != "" || cleared.Prompt != DefaultSubagentPrompt || cleared.MaxTurns != 0 ||
		len(cleared.Tools) != 0 || len(cleared.MCPServers) != 0 || cleared.Skills == nil || len(cleared.Skills) != 0 {
		t.Errorf("清空后应回到内置默认: %+v", cleared)
	}
	if c.ModelRoutingInfo().SubagentModel != "" {
		t.Errorf("清空模型应同步清空路由 SubagentModel: %+v", c.ModelRoutingInfo())
	}
}

// 可用工具显式持久化：列表原样保留；未配置与空列表都表示零工具。
func TestSubagentToolsPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	c := LoadConfigFrom(path)
	wantTools := []string{"read_file", "grep"}
	if err := c.SaveSubagent(SubagentDef{Name: "all", Tools: wantTools}); err != nil {
		t.Fatalf("SaveSubagent all: %v", err)
	}
	if err := c.SaveSubagent(SubagentDef{Name: "chat-only", Prompt: "纯对话"}); err != nil {
		t.Fatalf("SaveSubagent chat-only: %v", err)
	}
	if err := c.SaveDefaultSubagent(SubagentDef{Name: DefaultSubagentName, Prompt: "默认"}); err != nil {
		t.Fatalf("SaveDefaultSubagent: %v", err)
	}
	reloaded := LoadConfigFrom(path)
	if all, ok := reloaded.Subagent("all"); !ok || !reflect.DeepEqual(all.Tools, wantTools) {
		t.Errorf("可用工具应完整持久化: %+v ok=%v", all, ok)
	}
	if zero, ok := reloaded.Subagent("chat-only"); !ok || len(zero.Tools) != 0 || zero.Prompt != "纯对话" {
		t.Errorf("零工具子代理应回读为空工具列表: %+v ok=%v", zero, ok)
	}
	if def := reloaded.DefaultSubagent(); len(def.Tools) != 0 || def.Prompt != "默认" {
		t.Errorf("零工具默认子代理应回读为空工具列表: %+v", def)
	}
}

// 可用技能显式持久化：未配置与空列表都表示不允许任何技能，缺失字段不会隐式放开全部技能。
func TestSubagentSkillsPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	c := LoadConfigFrom(path)
	if err := c.SaveSubagent(SubagentDef{Name: "unset-skills", Prompt: "未配置技能"}); err != nil {
		t.Fatalf("SaveSubagent unset: %v", err)
	}
	if err := c.SaveSubagent(SubagentDef{Name: "no-skills", Prompt: "无技能", Skills: []string{}}); err != nil {
		t.Fatalf("SaveSubagent none: %v", err)
	}
	if err := c.SaveSubagent(SubagentDef{Name: "some-skills", Prompt: "部分技能", Skills: []string{"mine", " demo:hello ", "mine"}}); err != nil {
		t.Fatalf("SaveSubagent some: %v", err)
	}
	reloaded := LoadConfigFrom(path)
	if unset, ok := reloaded.Subagent("unset-skills"); !ok || unset.Skills == nil || len(unset.Skills) != 0 {
		t.Errorf("未配置技能应规整为非 nil 空切片（零技能）: %+v ok=%v", unset, ok)
	}
	if none, ok := reloaded.Subagent("no-skills"); !ok || none.Skills == nil || len(none.Skills) != 0 {
		t.Errorf("显式空技能列表应保持非 nil 空切片: %+v ok=%v", none, ok)
	}
	if some, ok := reloaded.Subagent("some-skills"); !ok || !reflect.DeepEqual(some.Skills, []string{"mine", "demo:hello"}) {
		t.Errorf("可用技能未规整/持久化: %+v ok=%v", some, ok)
	}
	if err := c.SaveSubagent(SubagentDef{Name: "bad", Skills: []string{"*"}}); err == nil || !strings.Contains(err.Error(), "技能") {
		t.Errorf("可用技能通配符应拒绝: %v", err)
	}

	// 手写/旧配置缺少 skills 字段时按零技能处理，不得隐式放大权限。
	rawPath := filepath.Join(t.TempDir(), "config.json")
	raw := `{"subagents":[{"name":"legacy","prompt":"p"}]}`
	if err := os.WriteFile(rawPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	legacy, ok := LoadConfigFrom(rawPath).Subagent("legacy")
	if !ok || legacy.Skills == nil || len(legacy.Skills) != 0 {
		t.Errorf("缺少 skills 字段的配置应回读为零技能: %+v ok=%v", legacy, ok)
	}
}
