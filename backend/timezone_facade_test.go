package backend

import (
	"os"
	"path/filepath"
	"testing"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/config"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/session"
	"desktop-agent/backend/skill"
	"desktop-agent/backend/tools"
	"desktop-agent/backend/workspace"
)

func newFacadeConfigTestSystem(t *testing.T, dataDir, workDir string) *System {
	t.Helper()
	cfg := config.LoadConfigFrom(filepath.Join(dataDir, "config.json"))
	ws := workspace.NewRoot(workDir, workspace.Options{})
	ag := agent.NewAgent(agent.Params{
		Cfg:       cfg,
		Tools:     tools.NewToolRegistry(),
		Hooks:     hooks.NewHookSystem(),
		Catalog:   skill.NewSkillCatalog(filepath.Join(dataDir, "skills")),
		Workspace: ws,
		DataDir:   dataDir,
		Sessions:  session.NewStore(filepath.Join(dataDir, "sessions")),
	})
	ag.Start()
	return &System{cfg: cfg, ws: ws, dataDir: dataDir, agent: ag}
}

func TestSystemConfigExposesTimezone(t *testing.T) {
	base := t.TempDir()
	dataDir := filepath.Join(base, "data")
	workDir := filepath.Join(base, "work")
	for _, d := range []string{dataDir, workDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	sys := newFacadeConfigTestSystem(t, dataDir, workDir)

	if err := sys.SetTimezone("Asia/Shanghai"); err != nil {
		t.Fatalf("保存时区失败: %v", err)
	}

	got := sys.Config()
	if got.Timezone != "Asia/Shanghai" {
		t.Errorf("Timezone = %q", got.Timezone)
	}
	if len(got.TimezoneOptions) == 0 {
		t.Error("TimezoneOptions 不应为空")
	}
}

func TestSetTimezoneValidationThroughFacade(t *testing.T) {
	base := t.TempDir()
	dataDir := filepath.Join(base, "data")
	workDir := filepath.Join(base, "work")
	for _, d := range []string{dataDir, workDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	sys := newFacadeConfigTestSystem(t, dataDir, workDir)
	if err := sys.SetTimezone("Bad/Zone"); err == nil {
		t.Fatal("非法时区应返回错误")
	}
	if got := sys.Config().Timezone; got != "" {
		t.Errorf("非法时区不应生效: %q", got)
	}
	if err := sys.SetTimezone("UTC"); err != nil {
		t.Fatal(err)
	}
	if got := sys.Config().Timezone; got != "UTC" {
		t.Errorf("Timezone = %q, want UTC", got)
	}
}
