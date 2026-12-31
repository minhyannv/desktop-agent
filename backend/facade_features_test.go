package backend

import (
	"archive/zip"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"desktop-agent/backend/config"
	"desktop-agent/backend/keychain"
	"desktop-agent/backend/session"
	"desktop-agent/backend/usage"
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
	if err := sys.memory.Save("- 偏好：remember this"); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := sys.WriteSoul("备份的人格设定"); err != nil {
		t.Fatalf("WriteSoul: %v", err)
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
	if err := sys.WriteMemory("本机临时记忆"); err != nil {
		t.Fatal(err)
	}
	if err := sys.WriteSoul("本机临时人格"); err != nil {
		t.Fatal(err)
	}
	if err := sys.DeleteUserCommand("hello"); err != nil {
		t.Fatal(err)
	}
	if err := sys.DeleteSkill("demo-skill"); err != nil {
		t.Fatal(err)
	}
	if _, err := sys.ImportBackup(backupPath); err != nil {
		t.Fatalf("ImportBackup: %v", err)
	}
	if sys.cfg.TimezoneInfo() != "Asia/Shanghai" {
		t.Errorf("timezone not restored: %q", sys.cfg.TimezoneInfo())
	}
	if sys.cfg.LLMInfo().APIKey != "sk-super-secret" {
		t.Errorf("API key not preserved: %q", sys.cfg.LLMInfo().APIKey)
	}
	if got := sys.GetMemory(); got != "- 偏好：remember this" {
		t.Errorf("memory not restored: %q", got)
	}
	if got := sys.GetSoul(); got != "备份的人格设定" {
		t.Errorf("soul not restored: %q", got)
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

// 斜杠指令展开下沉到后端 facade：发给模型的是展开提示词，原始输入作为展示文本交给回合执行。
func TestFacadeSlashExpansionKeepsRawDisplayPrompt(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)
	sys.commands = usercommand.NewCatalog(filepath.Join(sys.dataDir, "commands"))
	if err := sys.SaveUserCommand("", "---\nname: hello\ndescription: hi\n---\n\nDeploy $ARGUMENTS"); err != nil {
		t.Fatalf("SaveUserCommand: %v", err)
	}
	spy := &displaySpyAgent{done: make(chan struct{})}
	sys.engine = NewTurnEngine(TurnDeps{Ctx: context.Background(), Agent: spy})

	if !sys.Submit("/hello prod") {
		t.Fatal("Submit 应成功派发")
	}
	select {
	case <-spy.done:
	case <-time.After(time.Second):
		t.Fatal("回合未在预期时间内派发")
	}
	if spy.gotInput != "Deploy prod" || spy.gotDisplay != "/hello prod" {
		t.Errorf("提交展开/展示输入 = (%q, %q), want (Deploy prod, /hello prod)", spy.gotInput, spy.gotDisplay)
	}
	if err := sys.Steer("/hello staging"); err != nil {
		t.Fatalf("Steer: %v", err)
	}
	if spy.steerInput != "Deploy staging" || spy.steerDisp != "/hello staging" {
		t.Errorf("引导展开/展示输入 = (%q, %q), want (Deploy staging, /hello staging)", spy.steerInput, spy.steerDisp)
	}
	// 未命中指令原样传递。
	spy2 := &displaySpyAgent{done: make(chan struct{})}
	sys.engine = NewTurnEngine(TurnDeps{Ctx: context.Background(), Agent: spy2})
	if !sys.Submit("/unknown args") {
		t.Fatal("未命中指令也应正常派发")
	}
	select {
	case <-spy2.done:
	case <-time.After(time.Second):
		t.Fatal("回合未在预期时间内派发")
	}
	if spy2.gotInput != "/unknown args" || spy2.gotDisplay != "/unknown args" {
		t.Errorf("未命中输入 = (%q, %q)", spy2.gotInput, spy2.gotDisplay)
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
	}}, "vision-model"); err != nil {
		t.Fatalf("SaveModels: %v", err)
	}
	m := sys.Config().Models[0]
	if m.ContextWindow != 128000 || !m.Vision || m.SupportsTools == nil || !*m.SupportsTools {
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
	// 默认子代理模型单独保存：只改该字段，辅助模型与回退链保持不变；未知模型拒绝。
	if err := sys.SetDefaultSubagentModel("a"); err != nil {
		t.Fatalf("SetDefaultSubagentModel: %v", err)
	}
	cfg = sys.Config()
	if cfg.SubagentModel != "a" || cfg.UtilityModel != "b" || len(cfg.FallbackModels) != 1 || cfg.FallbackModels[0] != "b" {
		t.Errorf("Config routing after subagent model change = %+v", cfg)
	}
	if err := sys.SetDefaultSubagentModel("missing"); err == nil {
		t.Error("unknown default subagent model should fail")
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

func TestBackupSanitizesModelKeychainMCPAndPluginConfig(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)
	if err := sys.cfg.SetModels([]config.ModelConfig{{
		Name: "m1", BaseURL: "https://example.com/v1", APIKey: "sk-secret", Keychain: true,
	}}, "m1"); err != nil {
		t.Fatal(err)
	}
	if err := sys.AddMCPServer("remote", config.TransportHTTP, "https://mcp.example", "", nil,
		[]string{"API_KEY=env-secret", "PLAIN=value"}, map[string]string{"Authorization": "Bearer hdr-secret"}, ""); err != nil {
		t.Fatal(err)
	}
	if err := sys.cfg.SetPluginUserConfig("demo", map[string]any{"token": "plugin-secret"}); err != nil {
		t.Fatal(err)
	}
	raw, err := sys.sanitizedConfigBytes()
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, secret := range []string{"sk-secret", "env-secret", "hdr-secret", "plugin-secret"} {
		if strings.Contains(text, secret) {
			t.Errorf("导出配置泄露密钥 %q: %s", secret, text)
		}
	}
	if strings.Contains(text, `"keychain": true`) {
		t.Errorf("导出配置应清除 keychain 标记: %s", text)
	}
	if !strings.Contains(text, "API_KEY=") {
		t.Errorf("env 键名丢失: %s", text)
	}
	if strings.Contains(text, "pluginUserConfig") {
		t.Errorf("导出配置不应包含 pluginUserConfig: %s", text)
	}
}

func TestDeleteSessionDropsUsage(t *testing.T) {
	const id = "s-usage"
	sys := newFacadeTestSystem(t, func(store *session.Store) {
		if err := store.Save(id, nil, []TurnSummary{{Items: []TurnItem{{Kind: TurnItemKindUser, Text: "x"}}, Result: "done"}}); err != nil {
			t.Fatal(err)
		}
		store.UpdateIndex(id, "用量测试")
	})
	sys.usage.Record(id, "m1", 10, 5, 0)
	if got := sys.usage.Snapshot(id); got.Session.Calls != 1 {
		t.Fatalf("setup usage = %+v", got)
	}
	if !sys.DeleteSession(id) {
		t.Fatal("DeleteSession failed")
	}
	got := sys.usage.Snapshot(id)
	if got.Session != (usage.Bucket{}) || len(got.SessionModels) != 0 {
		t.Fatalf("会话删除后用量未清理: %+v", got)
	}
}

func TestSaveModelsInvalidDoesNotMutateKeychain(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)
	secretPath := filepath.Join(t.TempDir(), "secrets.json")
	sys.secrets = keychain.NewFileStore(secretPath)
	err := sys.SaveModels([]ModelEntry{
		{Name: "dup", BaseURL: "https://a/v1", APIKey: "secret-1"},
		{Name: "dup", BaseURL: "https://b/v1", APIKey: "secret-2"},
	}, "dup")
	if err == nil {
		t.Fatal("duplicate model names should fail")
	}
	if _, statErr := os.Stat(secretPath); !os.IsNotExist(statErr) {
		t.Fatalf("validation failure mutated keychain: stat err=%v", statErr)
	}
}
