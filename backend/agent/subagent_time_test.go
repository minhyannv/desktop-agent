package agent

import (
	"path/filepath"
	"strings"
	"testing"

	"desktop-agent/backend/config"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/plan"
	"desktop-agent/backend/session"
	"desktop-agent/backend/skill"
	"desktop-agent/backend/tools"
	"desktop-agent/backend/workspace"
)

// newSubagentTimeTestAgent 构造带完整依赖的最小 Agent，用于验证子代理时间工具对齐。
func newSubagentTimeTestAgent(t *testing.T) (*Agent, *config.Config) {
	t.Helper()
	dataDir := t.TempDir()
	cfg := config.LoadConfigFrom(filepath.Join(dataDir, "config.json"))
	ag := NewAgent(Params{
		Cfg:       cfg,
		Tools:     tools.NewToolRegistry(),
		Hooks:     hooks.NewHookSystem(),
		Catalog:   skill.NewSkillCatalog(filepath.Join(dataDir, "skills")),
		Workspace: workspace.NewRoot(dataDir, workspace.Options{}),
		DataDir:   dataDir,
		Todos:     plan.NewStore(),
		Sessions:  session.NewStore(filepath.Join(dataDir, "sessions")),
	})
	return ag, cfg
}

func TestSubagentHasTimeToolAndPromptSection(t *testing.T) {
	ag, cfg := newSubagentTimeTestAgent(t)
	if !ag.subagentHasTimeTool() {
		t.Fatal("子代理应注册 get_current_time")
	}
	prompt := ag.subagentSystemPrompt()
	if !strings.Contains(prompt, timeSection) {
		t.Errorf("子代理系统提示缺少时间使用说明:\n%s", prompt)
	}

	// 子代理工具定义应包含时间工具，且仍不含递归/计划工具。
	names := map[string]bool{}
	for _, def := range ag.subToolDefinitions() {
		if def.OfFunction != nil {
			names[def.OfFunction.Function.Name] = true
		}
	}
	if !names["get_current_time"] {
		t.Errorf("子代理工具定义缺少 get_current_time: %v", names)
	}
	if names["spawn_subagent"] || names["todo_write"] {
		t.Errorf("子代理不应拥有递归/计划工具: %v", names)
	}

	// 设置页禁用后：工具定义与提示说明同步消失。
	if err := cfg.SetToolEnabled("get_current_time", false); err != nil {
		t.Fatal(err)
	}
	if ag.subagentHasTimeTool() {
		t.Error("禁用后 subagentHasTimeTool 应为 false")
	}
	if strings.Contains(ag.subagentSystemPrompt(), timeSection) {
		t.Error("禁用后子代理提示不应再注入时间说明")
	}
	for _, def := range ag.subToolDefinitions() {
		if def.OfFunction != nil && def.OfFunction.Function.Name == "get_current_time" {
			t.Error("禁用后子代理工具定义不应包含 get_current_time")
		}
	}
}

func TestSubagentTimeToolReadsLatestTimezone(t *testing.T) {
	ag, cfg := newSubagentTimeTestAgent(t)
	tool := ag.subTools.Get("get_current_time")
	if tool == nil {
		t.Fatal("子代理工具表缺少 get_current_time")
	}
	if err := cfg.SetTimezone("Asia/Shanghai"); err != nil {
		t.Fatal(err)
	}
	out, status := tool.Execute("{}")
	if status != tools.ToolStatusSuccess || !strings.Contains(out, "Timezone: Asia/Shanghai") {
		t.Fatalf("子代理时间工具未使用配置时区: status=%v\n%s", status, out)
	}
	// 时区配置热更新：下一次执行立即生效。
	if err := cfg.SetTimezone("UTC"); err != nil {
		t.Fatal(err)
	}
	out, _ = tool.Execute("{}")
	if !strings.Contains(out, "Timezone: UTC") {
		t.Errorf("子代理时间工具未热更新时区:\n%s", out)
	}
}
