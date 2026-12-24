package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeRawConfig(t *testing.T, raw string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// 非敏感段类型损坏只重置该段（权限段回最严 ask），保留密钥模型且允许保存其余设置。
func TestNonSecretSectionTypeErrorDoesNotBlockSaves(t *testing.T) {
	path := writeRawConfig(t, `{
		"model": {"active":"m1","models":[{"name":"m1","baseUrl":"https://m1/v1","apiKey":"sk-secret"}]},
		"smtp": {"password":"smtp-secret"},
		"hooks": {"PreToolUse": []},
		"disabledTools": "not-a-list",
		"permissions": "bad-permissions",
		"timezone": 123
	}`)
	cfg := LoadConfigFrom(path)
	if ok, reason := cfg.LoadDegraded(); ok {
		t.Fatalf("非敏感段类型错误不应全局禁写: %s", reason)
	}
	if cfg.LLMInfo().APIKey != "sk-secret" || cfg.smtp.Password != "smtp-secret" {
		t.Fatal("有效密钥段不应受影响")
	}
	if len(cfg.ScriptHooksInfo()) != 0 {
		t.Error("hooks 类型损坏应清空脚本 hook")
	}
	if p := cfg.Permissions(); p.Default != PermissionAsk || p.OutsideWorkspace != PermissionAsk || cfg.ToolPermission("read_file") != PermissionAsk {
		t.Fatalf("权限段损坏应回最严 ask: %+v", p)
	}
	if _, err := os.Stat(path + ".corrupt"); err != nil {
		t.Errorf("非敏感段损坏也应备份原文件供找回: %v", err)
	}

	if err := cfg.SetSensitiveWordEnabled(true); err != nil {
		t.Fatalf("非敏感段损坏后保存其他设置应成功: %v", err)
	}
	reloaded := LoadConfigFrom(path)
	if reloaded.LLMInfo().APIKey != "sk-secret" || !reloaded.SensitiveWordEnabled() {
		t.Fatalf("重载后密钥与新保存设置应保留: key=%q sw=%v", reloaded.LLMInfo().APIKey, reloaded.SensitiveWordEnabled())
	}
}

// 含密钥段的 JSON 类型损坏仍必须全局禁写保护，不能覆盖磁盘凭据。
func TestSecretSectionTypeErrorBlocksSaves(t *testing.T) {
	cases := map[string]string{
		"model 类型错":          `"model": {"models":"bad"}, "smtp":{"password":"pw"}`,
		"model 内 apiKey 类型错": `"model": {"models":[{"name":"m","apiKey":123}]}`,
		"smtp 类型错":           `"smtp": "bad", "model":{"models":[{"name":"m","apiKey":"sk"}]}`,
		"mcpServers 类型错":     `"mcpServers": [], "model":{"models":[{"name":"m","apiKey":"sk"}]}`,
		"webSearch 类型错":      `"webSearch": "bad"`,
		"pluginUserConfig 错": `"pluginUserConfig": []`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			raw := "{" + body + "}"
			path := writeRawConfig(t, raw)
			cfg := LoadConfigFrom(path)
			if ok, _ := cfg.LoadDegraded(); !ok {
				t.Fatal("含密钥段类型错误应置 loadDegraded")
			}
			if err := cfg.SetSensitiveWordEnabled(true); err == nil {
				t.Fatal("禁写保护下保存应失败")
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != raw {
				t.Fatalf("原文件不应被覆盖: %v", err)
			}
			if _, err := os.Stat(path + ".corrupt"); err != nil {
				t.Errorf("应有 .corrupt 备份: %v", err)
			}
		})
	}
}

// 顶层不是 JSON 对象（null、数组）也视为损坏配置并禁写。
func TestNonObjectTopLevelConfigBlocksSaves(t *testing.T) {
	for _, raw := range []string{`null`, `[1,2]`} {
		path := writeRawConfig(t, raw)
		cfg := LoadConfigFrom(path)
		if ok, _ := cfg.LoadDegraded(); !ok {
			t.Fatalf("顶层非对象应降级禁写: %s", raw)
		}
	}
}

// 模型与 MCP 加载语义校验与 Set 共用同一规则：规范化有效项、跳过非法项并落盘一致。
func TestLoadNormalizesModelsAndSkipsInvalidMCPServers(t *testing.T) {
	path := writeRawConfig(t, `{
		"model": {
			"active": "bad-temp",
			"models": [
				{"name":" m1 ","baseUrl":"https://m1/v1","apiKey":" sk-1 "},
				{"name":"bad-temp","apiKey":"sk-2","temperature":99},
				{"name":"m1","apiKey":"sk-dup"}
			]
		},
		"mcpServers": {
			"ok-stdio": {"transport":"stdio","command":"npx","env":["A=1"," B = 2 "]},
			"bad-transport": {"transport":"bogus","command":"npx"},
			"no-cmd": {"transport":"stdio"},
			"bad-url": {"transport":"http","url":"ftp://host/mcp"},
			"ok-local-http": {"transport":"http","url":"http://localhost:8080/mcp"}
		}
	}`)
	cfg := LoadConfigFrom(path)
	if ok, reason := cfg.LoadDegraded(); ok {
		t.Fatalf("合法 JSON 类型下语义非法条目不应全局禁写: %s", reason)
	}
	info := cfg.LLMInfo()
	if len(info.Models) != 1 || info.Models[0].Name != "m1" || info.Models[0].APIKey != "sk-1" {
		t.Fatalf("非法/重复模型应被跳过: %+v", info.Models)
	}
	if info.Model != "m1" || info.Models[0].APIKind != APIKindChat || info.Models[0].ModelID != "m1" {
		t.Fatalf("active 回退与 APIKind/ModelID 默认归一不符: %+v", info)
	}

	servers := cfg.MCPServerConfigs()
	if len(servers) != 2 || servers["ok-stdio"] == nil || servers["ok-local-http"] == nil {
		t.Fatalf("非法 MCP 服务器应被跳过: %+v", servers)
	}
	if got := servers["ok-stdio"].Env; len(got) != 2 || got[0] != "A=1" || got[1] != "B=2" {
		t.Errorf("MCP env 归一不符: %v", got)
	}
	// active 修正已落盘，重启读回一致。
	reloaded := LoadConfigFrom(path)
	if reloaded.LLMInfo().Model != "m1" || len(reloaded.MCPServerConfigs()) != 2 {
		t.Errorf("重载结果不一致: %+v", reloaded.LLMInfo())
	}
}

// ApplyBackup：备份中语义非法的 MCP 条目跳过而不影响其他服务器；整体校验失败不留半改内存状态。
func TestApplyBackupMCPServerValidationAndAtomicMemory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	c := LoadConfigFrom(path)
	if err := c.SetModels([]ModelConfig{{Name: "m1", APIKey: "sk-local"}}, "m1"); err != nil {
		t.Fatal(err)
	}
	before := c.LLMInfo()

	// 备份模型列表自身非法（重名）时，ApplyBackup 返回错误且不得改动内存配置或时区等字段。
	badModelBackup := map[string]any{
		"timezone": "Asia/Tokyo",
		"model": map[string]any{
			"active": "m1",
			"models": []map[string]any{{"name": "m1"}, {"name": "m1"}},
		},
	}
	raw, _ := json.Marshal(badModelBackup)
	if err := c.ApplyBackup(raw); err == nil {
		t.Fatal("重名模型的备份应返回错误")
	}
	after := c.LLMInfo()
	if after.APIKey != before.APIKey || len(after.Models) != 1 || c.timezone == "Asia/Tokyo" {
		t.Fatalf("失败的导入不应半改内存配置: before=%+v after=%+v tz=%q", before, after, c.timezone)
	}

	mcpBackup := map[string]any{
		"mcpServers": map[string]any{
			"good": map[string]any{"transport": "stdio", "command": "npx"},
			"bad":  map[string]any{"transport": "stdio"}, // 缺 command，应跳过
		},
	}
	raw, _ = json.Marshal(mcpBackup)
	if err := c.ApplyBackup(raw); err != nil {
		t.Fatalf("含单条坏 MCP 的备份导入应跳过坏条目而不整体失败: %v", err)
	}
	servers := c.MCPServerConfigs()
	if len(servers) != 1 || servers["good"] == nil {
		t.Fatalf("备份 MCP 合并结果不符: %+v", servers)
	}
}

func TestPermissionsMissingStillStrictestAfterSectionDecoder(t *testing.T) {
	cfg := LoadConfigFrom(writeRawConfig(t, `{"model":{"active":"m","models":[{"name":"m","apiKey":"k"}]}}`))
	if cfg.ToolPermission("read_file") != PermissionAsk {
		t.Fatalf("已有配置缺 permissions 段应回最严 ask，got %v", cfg.ToolPermission("read_file"))
	}
	if strings.TrimSpace(cfg.Permissions().Default) != PermissionAsk {
		t.Errorf("Default = %q", cfg.Permissions().Default)
	}
}
