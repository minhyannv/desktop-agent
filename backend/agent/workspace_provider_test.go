package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"desktop-agent/backend/config"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/mcp"
	"desktop-agent/backend/plan"
	"desktop-agent/backend/session"
	"desktop-agent/backend/skill"
	"desktop-agent/backend/tools"
	"desktop-agent/backend/workspace"
)

// TestAgentSystemPromptUsesPerSessionWorkspace 锁住多会话隔离的基础：
// 每个 Agent 持有自己的只读 workspace.Provider，系统提示始终反映自身工作目录。
func TestAgentSystemPromptUsesPerSessionWorkspace(t *testing.T) {
	base := t.TempDir()
	a := filepath.Join(base, "a")
	b := filepath.Join(base, "b")
	for _, d := range []string{a, b} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	newAgent := func(dir string) *Agent {
		cfg := config.LoadConfigFrom(filepath.Join(base, "config.json"))
		ag := NewAgent(Params{
			Cfg:       cfg,
			Tools:     tools.NewToolRegistry(),
			Hooks:     hooks.NewHookSystem(),
			Catalog:   skill.NewSkillCatalog(filepath.Join(base, "skills")),
			Workspace: workspace.Static(dir),
			DataDir:   base,
			MCP:       mcp.NewMCPManager(cfg, context.Background()),
			Todos:     plan.NewStore(),
			Sessions:  session.NewStore(filepath.Join(base, "sessions")),
		})
		ag.Start()
		return ag
	}
	agA := newAgent(a)
	agB := newAgent(b)
	promptA := agA.systemPrompt()
	promptB := agB.systemPrompt()
	if !strings.Contains(promptA, "Working directory: "+a) || strings.Contains(promptA, "Working directory: "+b) {
		t.Fatalf("agent A 系统提示工作目录错误:\n%s", promptA)
	}
	if !strings.Contains(promptB, "Working directory: "+b) || strings.Contains(promptB, "Working directory: "+a) {
		t.Fatalf("agent B 系统提示工作目录错误:\n%s", promptB)
	}
	agA.RefreshContext()
	if prompt := agA.systemPrompt(); !strings.Contains(prompt, "Working directory: "+a) {
		t.Errorf("RefreshContext 后工作目录不应变化:\n%s", prompt)
	}
}

func TestStaticProviderHold(t *testing.T) {
	p := workspace.Static("/tmp/demo")
	dir, release := p.Hold()
	if dir != "/tmp/demo" {
		t.Fatalf("Hold dir = %q", dir)
	}
	release()
	if p.Current() != "/tmp/demo" {
		t.Fatalf("Current = %q", p.Current())
	}
}
