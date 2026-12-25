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
		Name:          "reviewer",
		Description:   "  代码审查  ",
		Model:         "  gpt-4.1  ",
		MaxTurns:      12,
		Tools:         []string{" read_file ", "read_file", "", "mcp__demo__*"},
		Prompt:        "  你是审查者。  ",
		MCPServers:    []string{"demo__fetch", " demo__fetch ", "*"},
		Skills:        []string{"alpha:hello", "alpha:hello"},
		AllMCPServers: false,
	}
	if err := c.SaveSubagent(in); err != nil {
		t.Fatalf("SaveSubagent: %v", err)
	}
	got, ok := c.Subagent("reviewer")
	if !ok {
		t.Fatal("应能读到 reviewer")
	}
	if got.Description != "代码审查" || got.Model != "gpt-4.1" || got.MaxTurns != 12 || got.Prompt != "你是审查者。" || !got.AllMCPServers {
		t.Errorf("归一化结果不符: %+v", got)
	}
	if !reflect.DeepEqual(got.Tools, []string{"read_file", "mcp__demo__*"}) {
		t.Errorf("Tools = %v", got.Tools)
	}
	if !reflect.DeepEqual(got.MCPServers, []string{"demo__fetch"}) {
		t.Errorf("MCPServers = %v", got.MCPServers)
	}
	if !reflect.DeepEqual(got.Skills, []string{"alpha:hello"}) {
		t.Errorf("Skills = %v", got.Skills)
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
	if !ok || got.Model != "gpt-4.1" || !got.AllMCPServers || len(got.Skills) != 1 {
		t.Fatalf("重启后配置不符: %+v ok=%v", got, ok)
	}
	got.Skills = []string{"*"}
	got.AllMCPServers = false
	got.MCPServers = nil
	if err := reloaded.SaveSubagent(got); err != nil {
		t.Fatalf("覆盖保存: %v", err)
	}
	got, _ = reloaded.Subagent("reviewer")
	if !got.AllSkills || len(got.Skills) != 0 || got.AllMCPServers || len(got.MCPServers) != 0 {
		t.Errorf("通配符应转为 All 标记: %+v", got)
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
		{"工具项含空白", SubagentDef{Name: "ok", Tools: []string{"read file"}}, "工具"},
		{"非法通配", SubagentDef{Name: "ok", Tools: []string{"a*b"}}, "工具"},
		{"提示超限", SubagentDef{Name: "ok", Prompt: strings.Repeat("x", maxSubagentPromptBytes+1)}, "64KB"},
		{"轮次上限为负", SubagentDef{Name: "ok", MaxTurns: -1}, "轮次上限"},
		{"轮次上限超限", SubagentDef{Name: "ok", MaxTurns: MaxSubagentMaxTurns + 1}, "轮次上限"},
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
