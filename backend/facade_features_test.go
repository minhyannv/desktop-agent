package backend

import (
	"archive/zip"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"desktop-agent/backend/config"
	"desktop-agent/backend/usercommand"
)

func TestBackupExportRedactsSecretsAndImportRestoresData(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)
	if err := sys.cfg.SetModels([]config.ModelConfig{{
		Name: "m1", BaseURL: "https://example.com/v1", APIKey: "sk-super-secret",
	}}, "m1"); err != nil {
		t.Fatal(err)
	}
	sys.commands = usercommand.NewCatalog(filepath.Join(sys.dataDir, "commands"))
	if err := sys.SaveUserCommand("", "---\nname: hello\ndescription: hi\n---\n\nHello $ARGUMENTS"); err != nil {
		t.Fatalf("SaveUserCommand: %v", err)
	}
	if err := sys.WriteMemory("pref", "remember this"); err != nil {
		t.Fatalf("WriteMemory: %v", err)
	}
	skillMD := "---\nname: demo-skill\ndescription: demo\n---\n\nDo demo\n"
	if err := sys.WriteSkill("", skillMD); err != nil {
		t.Fatalf("WriteSkill: %v", err)
	}
	if err := sys.SetTimezone("Asia/Shanghai"); err != nil {
		t.Fatal(err)
	}

	backupPath := filepath.Join(t.TempDir(), "backup.zip")
	if err := sys.ExportBackup(backupPath); err != nil {
		t.Fatalf("ExportBackup: %v", err)
	}
	zr, err := zip.OpenReader(backupPath)
	if err != nil {
		t.Fatal(err)
	}
	var cfgRaw string
	for _, f := range zr.File {
		if f.Name == "config.json" {
			rc, _ := f.Open()
			buf := make([]byte, f.UncompressedSize64)
			_, _ = rc.Read(buf)
			rc.Close()
			cfgRaw = string(buf)
		}
	}
	zr.Close()
	if strings.Contains(cfgRaw, "sk-super-secret") {
		t.Error("backup config leaked API key")
	}
	if !strings.Contains(cfgRaw, `"theme"`) && !strings.Contains(cfgRaw, `"timezone"`) {
		t.Errorf("backup config missing settings: %s", cfgRaw)
	}

	// 修改现状后导入备份：配置恢复且本机密钥保留，记忆/命令/技能恢复。
	if err := sys.SetTimezone("UTC"); err != nil {
		t.Fatal(err)
	}
	if err := sys.DeleteMemory("pref"); err != nil {
		t.Fatal(err)
	}
	if err := sys.DeleteUserCommand("hello"); err != nil {
		t.Fatal(err)
	}
	if err := sys.DeleteSkill("demo-skill"); err != nil {
		t.Fatal(err)
	}
	if err := sys.ImportBackup(backupPath); err != nil {
		t.Fatalf("ImportBackup: %v", err)
	}
	if sys.cfg.TimezoneInfo() != "Asia/Shanghai" {
		t.Errorf("timezone not restored: %q", sys.cfg.TimezoneInfo())
	}
	if sys.cfg.LLMInfo().APIKey != "sk-super-secret" {
		t.Errorf("API key not preserved: %q", sys.cfg.LLMInfo().APIKey)
	}
	if _, ok := sys.GetMemory("pref"); !ok {
		t.Error("memory not restored")
	}
	if _, ok := sys.GetUserCommand("hello"); !ok {
		t.Error("user command not restored")
	}
	if _, ok := sys.GetSkill("demo-skill"); !ok {
		t.Error("skill not restored")
	}
	if expanded, ok := sys.ExpandSlashCommand("/hello world"); !ok || !strings.Contains(expanded, "Hello world") {
		t.Errorf("user command expand = (%q, %v)", expanded, ok)
	}
}

func TestUIAndModelPreferences(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)
	if err := sys.SetTheme("dark"); err != nil {
		t.Fatal(err)
	}
	if err := sys.SetLanguage("en"); err != nil {
		t.Fatal(err)
	}
	if err := sys.SetUpdateSource("https://example.com/update.json"); err != nil {
		t.Fatal(err)
	}
	cfg := sys.Config()
	if cfg.Theme != "dark" || cfg.Language != "en" || cfg.UpdateSource != "https://example.com/update.json" {
		t.Errorf("Config prefs = %+v", cfg)
	}
	// 模型能力字段持久化与回读。
	ok := true
	if err := sys.SaveModels([]ModelEntry{{
		Name: "vision-model", BaseURL: "https://example.com/v1", APIKey: "k",
		ContextWindow: 128000, Vision: true, SupportsTools: &ok,
		InputPrice: 1.5, OutputPrice: 3,
	}}, "vision-model"); err != nil {
		t.Fatalf("SaveModels: %v", err)
	}
	m := sys.Config().Models[0]
	if m.ContextWindow != 128000 || !m.Vision || m.InputPrice != 1.5 || m.OutputPrice != 3 {
		t.Errorf("model capabilities not persisted: %+v", m)
	}
	data, _ := os.ReadFile(filepath.Join(sys.dataDir, "config.json"))
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		t.Fatal(err)
	}
}

func TestModelRoutingSessionModelAndCronModel(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)
	if err := sys.SaveModels([]ModelEntry{
		{Name: "a", BaseURL: "https://a/v1", APIKey: "ka"},
		{Name: "b", BaseURL: "https://b/v1", APIKey: "kb"},
	}, "a"); err != nil {
		t.Fatal(err)
	}
	if err := sys.SetSessionModel("b"); err != nil {
		t.Fatalf("SetSessionModel: %v", err)
	}
	if got := sys.SessionModel(); got != "b" {
		t.Errorf("SessionModel = %q, want b", got)
	}
	if err := sys.SetModelRouting("b", "b", []string{"b"}); err != nil {
		t.Fatalf("SetModelRouting: %v", err)
	}
	cfg := sys.Config()
	if cfg.UtilityModel != "b" || cfg.SubagentModel != "b" || len(cfg.FallbackModels) != 1 || cfg.FallbackModels[0] != "b" {
		t.Errorf("Config routing = %+v", cfg)
	}
	job, err := sys.CreateCronJob(JobSpec{Kind: CronKindRecurring, Cron: "0 * * * *", Prompt: "x", Model: "b"})
	if err != nil {
		t.Fatalf("CreateCronJob: %v", err)
	}
	if job.Model != "b" {
		t.Errorf("cron job model = %q, want b", job.Model)
	}
	usagePath := filepath.Join(t.TempDir(), "usage.json")
	if err := sys.ExportUsage(usagePath); err != nil {
		t.Fatalf("ExportUsage: %v", err)
	}
	if data, err := os.ReadFile(usagePath); err != nil || !strings.Contains(string(data), "today") {
		t.Errorf("usage export = %q err=%v", data, err)
	}
}
