package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"desktop-agent/backend/config"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/mcp"
	"desktop-agent/backend/plan"
	"desktop-agent/backend/safego"
	"desktop-agent/backend/session"
	"desktop-agent/backend/skill"
	"desktop-agent/backend/tools"
	"desktop-agent/backend/workspace"
)

func TestAgentSystemPromptRefreshesAfterWorkspaceSwitch(t *testing.T) {
	base := t.TempDir()
	a := filepath.Join(base, "a")
	b := filepath.Join(base, "b")
	for _, d := range []string{a, b} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	root := workspace.NewRoot(a, workspace.Options{})
	cfg := config.LoadConfigFrom(filepath.Join(base, "config.json"))
	ag := NewAgent(Params{
		Cfg:       cfg,
		Tools:     tools.NewToolRegistry(),
		Hooks:     hooks.NewHookSystem(),
		Catalog:   skill.NewSkillCatalog(filepath.Join(base, "skills")),
		Workspace: root,
		DataDir:   base,
		MCP:       mcp.NewMCPManager(cfg, context.Background()),
		Todos:     plan.NewStore(),
		Sessions:  session.NewStore(filepath.Join(base, "sessions")),
	})
	ag.Start()
	if prompt := ag.systemPrompt(); !strings.Contains(prompt, "Working directory: "+root.Current()) {
		t.Fatalf("初始系统提示未包含工作区目录:\n%s", prompt)
	}
	wantA := root.Current()
	if err := root.Switch(b); err != nil {
		t.Fatal(err)
	}
	// 切换后需显式刷新（由 System.SwitchWorkspace 调用）。
	ag.RefreshContext()
	prompt := ag.systemPrompt()
	if !strings.Contains(prompt, "Working directory: "+root.Current()) || strings.Contains(prompt, "Working directory: "+wantA) {
		t.Errorf("RefreshContext 后系统提示未切到新工作区:\n%s", prompt)
	}
}

func TestRunHoldsWorkspaceUntilTurnEnds(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatCompletionJSON("完成"))
	}))
	defer srv.Close()

	base := t.TempDir()
	a := filepath.Join(base, "a")
	b := filepath.Join(base, "b")
	for _, d := range []string{a, b} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	root := workspace.NewRoot(a, workspace.Options{})
	ag := buildRunTestAgentIn(t, srv.URL, t.TempDir(), root)

	done := make(chan struct{})
	safego.Go("test.agent.run", func() {
		ag.Run(context.Background(), "运行中的任务")
		close(done)
	})
	<-started
	if err := root.Switch(b); !errors.Is(err, workspace.ErrBusy) {
		t.Fatalf("回合运行中 Switch = %v, want ErrBusy", err)
	}
	close(release)
	<-done
	if err := root.Switch(b); err != nil {
		t.Fatalf("回合结束后应可切换: %v", err)
	}
}
