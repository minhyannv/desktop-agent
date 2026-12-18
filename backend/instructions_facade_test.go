package backend

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/config"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/instructions"
	"desktop-agent/backend/session"
	"desktop-agent/backend/skill"
	"desktop-agent/backend/tools"
	"desktop-agent/backend/workspace"
)

func newFacadeInstructionTestSystem(t *testing.T, dataDir, workDir string) *System {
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
	return &System{cfg: cfg, ws: ws, dataDir: dataDir, agent: ag}
}

func TestSystemConfigExposesInstructionsAndTimezone(t *testing.T) {
	base := t.TempDir()
	dataDir := filepath.Join(base, "data")
	workDir := filepath.Join(base, "work")
	for _, d := range []string{dataDir, workDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	sys := newFacadeInstructionTestSystem(t, dataDir, workDir)

	if err := sys.SetUserInstructions("全局规则"); err != nil {
		t.Fatalf("保存全局指令失败: %v", err)
	}
	if err := os.WriteFile(filepath.Join(workDir, instructions.ProjectFilename), []byte("项目规则"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := sys.SetTimezone("Asia/Shanghai"); err != nil {
		t.Fatalf("保存时区失败: %v", err)
	}

	got := sys.Config()
	if got.UserInstructions != "全局规则" {
		t.Errorf("UserInstructions = %q", got.UserInstructions)
	}
	if got.UserInstructionsPath != instructions.GlobalPath(dataDir) {
		t.Errorf("UserInstructionsPath = %q", got.UserInstructionsPath)
	}
	if got.UserInstructionsError != "" {
		t.Errorf("UserInstructionsError = %q", got.UserInstructionsError)
	}
	if !got.ProjectInstructions.Exists || got.ProjectInstructions.Chars != 4 ||
		got.ProjectInstructions.Path != filepath.Join(workDir, "AGENTS.md") ||
		got.ProjectInstructions.Error != "" {
		t.Errorf("ProjectInstructions = %+v", got.ProjectInstructions)
	}
	if got.Timezone != "Asia/Shanghai" {
		t.Errorf("Timezone = %q", got.Timezone)
	}
	if len(got.TimezoneOptions) == 0 {
		t.Error("TimezoneOptions 不应为空")
	}
	// 全局指令文件确实落盘。
	if content, err := os.ReadFile(instructions.GlobalPath(dataDir)); err != nil || string(content) != "全局规则" {
		t.Errorf("落盘内容 = %q, err=%v", content, err)
	}
}

func TestSetUserInstructionsRejectsOversizeAndReportsReadError(t *testing.T) {
	base := t.TempDir()
	dataDir := filepath.Join(base, "data")
	workDir := filepath.Join(base, "work")
	for _, d := range []string{dataDir, workDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	sys := newFacadeInstructionTestSystem(t, dataDir, workDir)
	big := strings.Repeat("x", MaxInstructionBytes+1)
	if err := sys.SetUserInstructions(big); err == nil {
		t.Fatal("超过上限应返回错误")
	}
	if _, err := os.Stat(instructions.GlobalPath(dataDir)); !os.IsNotExist(err) {
		t.Error("超限内容不应落盘")
	}
	// 手动放入超限文件后 Config 应展示内容与读取错误，供 UI 提示。
	if err := os.WriteFile(instructions.GlobalPath(dataDir), []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := sys.Config()
	if cfg.UserInstructions != big {
		t.Error("超限文件仍应返回内容供编辑")
	}
	if cfg.UserInstructionsError == "" || !strings.Contains(cfg.UserInstructionsError, "超过") {
		t.Errorf("应报告读取错误: %q", cfg.UserInstructionsError)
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
	sys := newFacadeInstructionTestSystem(t, dataDir, workDir)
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
