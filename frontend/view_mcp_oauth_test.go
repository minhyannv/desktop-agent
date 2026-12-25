package frontend

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"desktop-agent/backend"
)

// MCP 新增/编辑表单支持 OAuth 认证方式：草稿校验与保存均传递 authType；
// OAuth 与自定义 Authorization 请求头冲突时在前端即报错。
func TestMCPOAuthDraftSaveAndValidation(t *testing.T) {
	app, fake := newTestApp("tools")
	app.toolPanel.tab = "mcp"
	app.toolPanel.draft = mcpServerDraft{
		name:      "oauth-srv",
		transport: "http",
		url:       "https://mcp.example/mcp",
		authType:  backend.MCPAuthOAuth,
	}
	app.submitMCPAdd()
	if app.toolPanel.draftErr != "" {
		t.Fatalf("合法 OAuth 草稿提交失败: %s", app.toolPanel.draftErr)
	}
	if len(fake.mcpSaves) != 1 {
		t.Fatalf("保存调用次数 = %d, want 1", len(fake.mcpSaves))
	}
	if got := fake.mcpSaves[0].cfg.AuthType; got != backend.MCPAuthOAuth {
		t.Fatalf("保存的认证方式 = %q, want oauth", got)
	}

	err := app.saveMCPServer("oauth-srv", mcpServerDraft{
		transport: "http",
		url:       "https://mcp.example/mcp",
		authType:  backend.MCPAuthOAuth,
		headers:   "Authorization: Bearer x",
	})
	if err == nil || !strings.Contains(err.Error(), "Authorization") {
		t.Fatalf("OAuth 与 Authorization 头冲突应校验失败, got %v", err)
	}

	// 编辑回填保留认证方式；切回 stdio 后按 none 保存。
	cfg := newMCPDraftFromConfig(backend.MCPServerConfig{
		Transport: "http", URL: "https://mcp.example/mcp", AuthType: backend.MCPAuthOAuth,
	})
	if cfg.authType != backend.MCPAuthOAuth {
		t.Fatalf("编辑回填认证方式 = %q, want oauth", cfg.authType)
	}
	if err := app.saveMCPServer("stdio-srv", mcpServerDraft{
		transport: "stdio", cmd: "npx", authType: backend.MCPAuthOAuth,
	}); err != nil {
		t.Fatalf("stdio 草稿保存失败: %v", err)
	}
	saved := fake.mcpSaves[len(fake.mcpSaves)-1].cfg
	if saved.AuthType != backend.MCPAuthNone {
		t.Fatalf("stdio 保存应归一为 none, got %q", saved.AuthType)
	}
}

// OAuth 服务器卡片提供「授权并连接」入口并展示授权等待提示；
// 点击后经 ConnectMCPServer（交互式入口）连接。
func TestMCPOAuthCardAuthorizeAndConnect(t *testing.T) {
	app, fake := newTestApp("tools")
	app.toolPanel.tab = "mcp"
	app.snapshots.mcps = []backend.MCPServerStatus{
		{Name: "oauth-srv", Transport: "http", Endpoint: "https://mcp.example/mcp",
			AuthType: backend.MCPAuthOAuth, Enabled: true},
	}
	tt := ui.NewTester(app.view, 1000, 740)
	expectLabel(t, tt, "授权并连接", true)
	if err := tt.Click("授权并连接"); err != nil {
		t.Fatalf("点击授权并连接: %v", err)
	}
	if len(fake.mcpConnects) != 1 || fake.mcpConnects[0] != "oauth-srv" {
		t.Fatalf("应调用 ConnectMCPServer: %v", fake.mcpConnects)
	}

	app.toolPanel.runtime("oauth-srv").connecting = true
	tt = ui.NewTester(app.view, 1000, 740)
	expectLabel(t, tt, "正在连接（OAuth 授权需在浏览器完成，最长 5 分钟）…", true)
}
