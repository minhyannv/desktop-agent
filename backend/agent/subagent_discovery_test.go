package agent

import (
	"path/filepath"
	"strings"
	"testing"

	"desktop-agent/backend/config"
)

// 具名子代理目录注入系统提示：只有 spawn_subagent 可用时才展示名称与描述，
// 让模型能按真实名称调用；禁用该工具后对应段落消失。
func TestSystemPromptListsAvailableSubagents(t *testing.T) {
	ag, _, _ := newSubagentAccessFixture(t, SubagentAccess{})
	ctx := ag.updateContext()
	list, _ := ctx["subagents"].(string)
	if !strings.Contains(list, "demo:reviewer") || !strings.Contains(list, "代码审查子代理") {
		t.Fatalf("updateContext subagents 列表缺少名称/描述: %q", list)
	}
	ag.RefreshContext()
	prompt := ag.systemPrompt()
	for _, want := range []string{
		"Named subagents available via spawn_subagent",
		"demo:reviewer: 代码审查子代理",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("系统提示缺少 %q:\n%s", want, prompt)
		}
	}

	// 设置页禁用 spawn_subagent：提示不再列出子代理。
	if err := ag.cfg.(*config.Config).SetToolEnabled("spawn_subagent", false); err != nil {
		t.Fatalf("SetToolEnabled: %v", err)
	}
	ag.RefreshContext()
	prompt = ag.systemPrompt()
	if strings.Contains(prompt, "Named subagents available via spawn_subagent") ||
		strings.Contains(prompt, "demo:reviewer") {
		t.Errorf("禁用 spawn_subagent 后不应列出子代理:\n%s", prompt)
	}
}

// 子代理显式 model 按名称解析到配置中该模型的独立连接参数与采样参数；
// 未知模型直接报错而不是拿当前端点硬发。
func TestResolveSubagentLLMByConfiguredModel(t *testing.T) {
	cfg := config.LoadConfigFrom(filepath.Join(t.TempDir(), "config.json"))
	if err := cfg.SetModels([]config.ModelConfig{
		{Name: "alpha", BaseURL: "https://alpha.example/v1", APIKey: "key-alpha"},
		{Name: "beta", BaseURL: "https://beta.example/v1", APIKey: "key-beta"},
	}, "alpha"); err != nil {
		t.Fatalf("SetModels: %v", err)
	}
	ag := NewAgent(Params{Cfg: cfg})

	_, model, modelCfg, err := ag.resolveSubagentLLM(&SubagentDef{Model: " beta "})
	if err != nil {
		t.Fatalf("resolveSubagentLLM(beta): %v", err)
	}
	if model != "beta" || modelCfg == nil || modelCfg.BaseURL != "https://beta.example/v1" ||
		modelCfg.APIKey != "key-beta" {
		t.Errorf("beta 解析不符: model=%q cfg=%+v", model, modelCfg)
	}

	// 空 model 沿用当前主模型（不额外解析配置项）。
	_, model, modelCfg, err = ag.resolveSubagentLLM(&SubagentDef{})
	if err != nil || model != "alpha" || modelCfg == nil || modelCfg.Name != "alpha" {
		t.Errorf("默认模型解析不符: model=%q cfg=%+v err=%v", model, modelCfg, err)
	}

	// 配置默认子代理模型后：默认子代理使用它；自定义具名子代理未指定模型时跟随设置默认模型，
	// 不继承默认子代理配置。
	if err := cfg.SetSubagentModel("beta"); err != nil {
		t.Fatalf("SetSubagentModel: %v", err)
	}
	_, model, modelCfg, err = ag.resolveSubagentLLM(nil)
	if err != nil || model != "beta" || modelCfg == nil || modelCfg.Name != "beta" {
		t.Errorf("默认子代理应使用默认子代理模型: model=%q cfg=%+v err=%v", model, modelCfg, err)
	}
	_, model, modelCfg, err = ag.resolveSubagentLLM(&SubagentDef{Type: config.DefaultSubagentName})
	if err != nil || model != "beta" || modelCfg == nil || modelCfg.Name != "beta" {
		t.Errorf("按名称调用的默认子代理应使用默认子代理模型: model=%q cfg=%+v err=%v", model, modelCfg, err)
	}
	_, model, modelCfg, err = ag.resolveSubagentLLM(&SubagentDef{Type: "reviewer"})
	if err != nil || model != "alpha" || modelCfg == nil || modelCfg.Name != "alpha" {
		t.Errorf("自定义子代理未指定模型应跟随设置默认模型: model=%q cfg=%+v err=%v", model, modelCfg, err)
	}

	// 未知模型报错并列出已配置名称。
	_, _, _, err = ag.resolveSubagentLLM(&SubagentDef{Model: "missing"})
	if err == nil || (!strings.Contains(err.Error(), "未知模型") && !strings.Contains(err.Error(), "unknown model")) ||
		!strings.Contains(err.Error(), "alpha") || !strings.Contains(err.Error(), "beta") {
		t.Errorf("未知模型应报错并列出配置: %v", err)
	}
}

// 子代理技能目录由 Skills 可用技能列表控制（不再看可用工具列表）；未配置与空列表都表示无技能；
// 时间始终只靠工具调用。
func TestSubagentPromptHonorsSkillSelection(t *testing.T) {
	ag, _, _ := newSubagentAccessFixture(t, SubagentAccess{
		MCPServers: map[string]bool{},
	})
	// Skills 未配置(nil) => 与空列表一致，不注入任何技能。
	unset := &SubagentDef{Type: "restricted", Tools: []string{"read_file"}}
	prompt := ag.subagentSystemPromptFor(unset)
	if strings.Contains(prompt, "<available_skills>") || strings.Contains(prompt, "demo:hello") || strings.Contains(prompt, "mine") {
		t.Errorf("Skills 未配置时不应注入技能说明/目录:\n%s", prompt)
	}
	// 显式空技能列表 => 不注入技能说明。
	none := &SubagentDef{Type: "restricted", Tools: []string{"read_file"}, Skills: []string{}}
	prompt = ag.subagentSystemPromptFor(none)
	if strings.Contains(prompt, "<available_skills>") || strings.Contains(prompt, "demo:hello") {
		t.Errorf("Skills 为空时不应注入技能说明/目录:\n%s", prompt)
	}
	// 只选部分技能 => 只注入选中的技能。
	full := &SubagentDef{Type: "demo:reviewer", Tools: []string{"read_file"}, Skills: []string{"demo:hello"}}
	prompt = ag.subagentSystemPromptFor(full)
	if !strings.Contains(prompt, "demo:hello") || strings.Contains(prompt, "<name>\nmine") {
		t.Errorf("应只注入选中技能:\n%s", prompt)
	}
}
