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

type fakeSoulReader struct{ text string }

func (f *fakeSoulReader) Read() string { return f.text }

func TestAssembleSystemPromptInjectsSoulAfterIdentity(t *testing.T) {
	prompt := assembleSystemPrompt(map[string]any{
		"enabled_tools": []string{"bash"},
		"soul":          "  语气简洁直接，有明确观点。  ",
		"workspace":     "/w",
	})
	soul := renderSoulSection("语气简洁直接，有明确观点。")
	if !strings.Contains(prompt, soul) {
		t.Fatalf("系统提示缺少人格段:\n%s", prompt)
	}
	identityIdx := strings.Index(prompt, identitySection)
	soulIdx := strings.Index(prompt, soul)
	workspaceIdx := strings.Index(prompt, "Working directory: /w")
	if identityIdx < 0 || soulIdx < identityIdx || workspaceIdx < soulIdx {
		t.Errorf("人格段应位于身份段之后、工作目录之前: identity=%d soul=%d workspace=%d\n%s",
			identityIdx, soulIdx, workspaceIdx, prompt)
	}
	// 空白人格不注入。
	empty := assembleSystemPrompt(map[string]any{
		"enabled_tools": []string{"bash"},
		"soul":          "  \n\t ",
	})
	if strings.Contains(empty, soulSectionPrefix) {
		t.Errorf("空人格不应注入人格段:\n%s", empty)
	}
}

func TestAgentSoulInjectedIntoMainPromptButNotSubagent(t *testing.T) {
	dataDir := t.TempDir()
	cfg := config.LoadConfigFrom(filepath.Join(dataDir, "config.json"))
	soul := &fakeSoulReader{text: "保持温和，回答先给结论。"}
	ag := NewAgent(Params{
		Cfg:       cfg,
		Tools:     tools.NewToolRegistry(),
		Hooks:     hooks.NewHookSystem(),
		Catalog:   skill.NewSkillCatalog(filepath.Join(dataDir, "skills")),
		Soul:      soul,
		Workspace: workspace.Static(dataDir),
		DataDir:   dataDir,
		Todos:     plan.NewStore(),
		Sessions:  session.NewStore(filepath.Join(dataDir, "sessions")),
	})
	ag.RefreshContext()
	if got := ag.systemPrompt(); !strings.Contains(got, soul.text) {
		t.Errorf("主系统提示未注入 SOUL:\n%s", got)
	}
	if got := ag.subagentSystemPromptFor(ag.defaultSubagentDef()); strings.Contains(got, soul.text) {
		t.Errorf("子代理系统提示不应注入 SOUL:\n%s", got)
	}
	// 外部更新 SOUL 后，下一次刷新上下文即生效。
	soul.text = "新的语气设定。"
	ag.RefreshContext()
	got := ag.systemPrompt()
	if !strings.Contains(got, "新的语气设定。") || strings.Contains(got, "保持温和") {
		t.Errorf("刷新后主系统提示未更新 SOUL:\n%s", got)
	}
}
