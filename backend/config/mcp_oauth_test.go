package config

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestValidateMCPServerConfigOAuthRules(t *testing.T) {
	base := MCPServerConfig{Transport: TransportHTTP, URL: "https://mcp.example/mcp"}
	oauth := base
	oauth.AuthType = MCPAuthOAuth
	if err := ValidateMCPServerConfig(oauth); err != nil {
		t.Fatalf("合法 OAuth 配置应通过: %v", err)
	}
	oauthWithHeader := oauth
	oauthWithHeader.Headers = map[string]string{"authorization": "Bearer x"}
	if err := ValidateMCPServerConfig(oauthWithHeader); err == nil {
		t.Error("OAuth 与自定义 Authorization 头不能同时配置")
	}
	stdioOAuth := MCPServerConfig{Transport: TransportStdio, Command: "npx", AuthType: MCPAuthOAuth}
	if err := ValidateMCPServerConfig(stdioOAuth); err == nil {
		t.Error("stdio 不支持 OAuth")
	}
	bad := base
	bad.AuthType = "basic"
	if err := ValidateMCPServerConfig(bad); err == nil {
		t.Error("未知认证方式应报错")
	}

	norm, err := NormalizeMCPServerConfig(MCPServerConfig{
		Transport: TransportHTTP, URL: " https://mcp.example/mcp ", AuthType: " OAUTH ", AuthKey: " key-1 ",
	})
	if err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	if norm.AuthType != MCPAuthOAuth || norm.AuthKey != "key-1" {
		t.Fatalf("归一结果不符: %+v", norm)
	}
	none, err := NormalizeMCPServerConfig(MCPServerConfig{
		Transport: TransportHTTP, URL: "https://mcp.example/mcp", AuthType: "", AuthKey: "stale",
	})
	if err != nil {
		t.Fatal(err)
	}
	if none.AuthType != MCPAuthNone || none.AuthKey != "" {
		t.Fatalf("空认证应归一为 none 且清空 authKey: %+v", none)
	}
}

func TestSetMCPServerOAuthAuthKeyLifecycle(t *testing.T) {
	c := LoadConfigFrom(filepath.Join(t.TempDir(), "config.json"))
	if err := c.SetMCPServer("remote", MCPServerConfig{
		Transport: TransportHTTP, URL: "https://mcp.example/mcp", AuthType: MCPAuthOAuth,
	}); err != nil {
		t.Fatal(err)
	}
	saved := c.MCPServerConfigs()["remote"]
	wantKey := GenerateMCPAuthKey("remote")
	if saved == nil || saved.AuthType != MCPAuthOAuth || saved.AuthKey != wantKey {
		t.Fatalf("新建 OAuth 服务器应生成稳定 authKey: %+v", saved)
	}

	// 编辑时未携带 authKey：保留已有标识，避免已保存的令牌失联。
	if err := c.SetMCPServer("remote", MCPServerConfig{
		Transport: TransportHTTP, URL: "https://mcp2.example/mcp", AuthType: MCPAuthOAuth,
	}); err != nil {
		t.Fatal(err)
	}
	if got := c.MCPServerConfigs()["remote"]; got == nil || got.AuthKey != wantKey || got.URL != "https://mcp2.example/mcp" {
		t.Fatalf("编辑后应保留 authKey 并更新 URL: %+v", got)
	}

	// 切回无认证：清除 authKey。
	if err := c.SetMCPServer("remote", MCPServerConfig{
		Transport: TransportHTTP, URL: "https://mcp2.example/mcp", AuthType: MCPAuthNone,
	}); err != nil {
		t.Fatal(err)
	}
	if got := c.MCPServerConfigs()["remote"]; got == nil || got.AuthType != MCPAuthNone || got.AuthKey != "" {
		t.Fatalf("切回 none 应清空 authKey: %+v", got)
	}
}

func TestLoadAndBackupGenerateAndPreserveOAuthAuthKey(t *testing.T) {
	path := writeRawConfig(t, `{"mcpServers":{"remote":{"transport":"http","url":"https://mcp.example/mcp","enabled":true,"authType":"oauth"}}}`)
	cfg := LoadConfigFrom(path)
	loaded := cfg.MCPServerConfigs()["remote"]
	if loaded == nil || loaded.AuthKey != GenerateMCPAuthKey("remote") {
		t.Fatalf("加载 OAuth 服务器应补齐稳定 authKey: %+v", loaded)
	}
	customKey := loaded.AuthKey

	// 备份中缺少 authKey：保留本机同名 OAuth 服务器的标识；新 OAuth 条目则重新生成。
	backup := map[string]any{
		"mcpServers": map[string]any{
			"remote": map[string]any{"transport": "http", "url": "https://new.example/mcp", "enabled": true, "authType": "oauth"},
			"fresh":  map[string]any{"transport": "http", "url": "https://fresh.example/mcp", "enabled": true, "authType": "oauth"},
		},
	}
	data, _ := json.Marshal(backup)
	if err := cfg.ApplyBackup(data); err != nil {
		t.Fatalf("ApplyBackup: %v", err)
	}
	servers := cfg.MCPServerConfigs()
	if servers["remote"] == nil || servers["remote"].AuthKey != customKey {
		t.Fatalf("备份导入应保留本机 OAuth authKey: %+v", servers["remote"])
	}
	if servers["fresh"] == nil || servers["fresh"].AuthKey != GenerateMCPAuthKey("fresh") {
		t.Fatalf("备份新增 OAuth 服务器应生成 authKey: %+v", servers["fresh"])
	}
}
