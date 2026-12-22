package mcp

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"desktop-agent/backend/config"
)

// 工具池：跳过禁用服务器与禁用工具；normalize 后撞名分配确定性后缀；
// 内置工具占用的名字（reserved）也参与去重。
func TestToolPoolNamingAndFiltering(t *testing.T) {
	cfg := config.LoadConfigFrom(filepath.Join(t.TempDir(), "config.json"))
	for _, name := range []string{"srv.a", "srv-b", "off"} {
		if err := cfg.SetMCPServer(name, config.MCPServerConfig{
			Transport: config.TransportStdio, Command: "x",
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := cfg.SetMCPToolEnabled("srv.a", "skip", false); err != nil {
		t.Fatal(err)
	}
	if err := cfg.SetMCPServerEnabled("off", false); err != nil {
		t.Fatal(err)
	}
	m := NewMCPManager(cfg, context.Background())
	defer m.CloseAll()
	m.clients["srv.a"] = &mcpClient{Name: "srv.a", Tools: []mcpToolDef{
		{Name: "read.data", Description: "读取"},
		{Name: "skip"},
		{Name: "read_data"},
	}}
	m.clients["off"] = &mcpClient{Name: "off", Tools: []mcpToolDef{{Name: "x"}}}

	want := []string{"mcp__srv_a__read_data", "mcp__srv_a__read_data-2"}
	if got := m.ToolPoolNames(); !reflect.DeepEqual(got, want) {
		t.Fatalf("工具池名称 = %v, want %v", got, want)
	}

	// reserved 占用首选名后整体后移：-2、-3。
	m.mu.Lock()
	pool := m.poolTools(map[string]bool{want[0]: true})
	m.mu.Unlock()
	var reserved []string
	for _, p := range pool {
		reserved = append(reserved, p.name)
	}
	if w := []string{"mcp__srv_a__read_data-2", "mcp__srv_a__read_data-3"}; !reflect.DeepEqual(reserved, w) {
		t.Errorf("reserved 冲突分配 = %v, want %v", reserved, w)
	}

	tools, handlers := m.AssembleToolPool(nil, nil)
	if len(tools) != 2 || len(handlers) != 2 {
		t.Fatalf("AssembleToolPool 数量 = %d/%d, want 2/2", len(tools), len(handlers))
	}
	for _, name := range want {
		if handlers[name] == nil {
			t.Errorf("缺少 handler %q", name)
		}
	}
	// 未知工具名不应存在 handler。
	if handlers["mcp__off__x"] != nil {
		t.Error("禁用服务器工具不应进入工具池")
	}
}

func TestNormalizeMCPName(t *testing.T) {
	if got := normalizeMCPName("a.b/c d"); got != "a_b_c_d" {
		t.Errorf("normalizeMCPName = %q", got)
	}
	if got := normalizeMCPName("ok-_9"); got != "ok-_9" {
		t.Errorf("合法字符应保留: %q", got)
	}
}

// 子代理受限工具池：仅纳入允许的服务器，allowAll 放开全部；
// 命名/禁用规则与主池一致。
func TestAssembleSubagentToolPool(t *testing.T) {
	cfg := config.LoadConfigFrom(filepath.Join(t.TempDir(), "config.json"))
	for _, name := range []string{"alpha", "beta"} {
		if err := cfg.SetMCPServer(name, config.MCPServerConfig{
			Transport: config.TransportStdio, Command: "x",
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := cfg.SetMCPToolEnabled("alpha", "skip", false); err != nil {
		t.Fatal(err)
	}
	m := NewMCPManager(cfg, context.Background())
	defer m.CloseAll()
	m.clients["alpha"] = &mcpClient{Name: "alpha", Tools: []mcpToolDef{
		{Name: "read"},
		{Name: "skip"},
	}}
	m.clients["beta"] = &mcpClient{Name: "beta", Tools: []mcpToolDef{{Name: "write"}}}

	defs, handlers := m.AssembleSubagentToolPool(nil, map[string]bool{"alpha": true}, false)
	if len(defs) != 1 || len(handlers) != 1 || handlers["mcp__alpha__read"] == nil {
		t.Fatalf("仅允许 alpha 时 = defs:%d handlers:%v", len(defs), handlers)
	}
	if handlers["mcp__alpha__skip"] != nil {
		t.Error("被禁用的工具不应进入子代理池")
	}
	if handlers["mcp__beta__write"] != nil {
		t.Error("未允许的服务器不应进入子代理池")
	}

	// 未允许任何服务器（allowAll=false）返回空池。
	defs, handlers = m.AssembleSubagentToolPool(nil, nil, false)
	if len(defs) != 0 || len(handlers) != 0 {
		t.Errorf("无允许服务器应为空池: defs=%d handlers=%v", len(defs), handlers)
	}

	// allowAll 放开全部服务器。
	defs, handlers = m.AssembleSubagentToolPool(nil, nil, true)
	if len(defs) != 2 || handlers["mcp__alpha__read"] == nil || handlers["mcp__beta__write"] == nil {
		t.Errorf("allowAll 应包含两个服务器工具: defs=%d handlers=%v", len(defs), handlers)
	}

	// reserved 占用首选名时追加确定性后缀。
	defs, handlers = m.AssembleSubagentToolPool(map[string]bool{"mcp__alpha__read": true},
		map[string]bool{"alpha": true}, false)
	if len(defs) != 1 || handlers["mcp__alpha__read-2"] == nil {
		t.Errorf("reserved 冲突应追加后缀: handlers=%v", handlers)
	}
}

// 工具名超长时截断到 64 字节且冲突后缀总长度不超限；空名不进入工具池。
func TestToolPoolTruncatesLongNames(t *testing.T) {
	cfg := config.LoadConfigFrom(filepath.Join(t.TempDir(), "config.json"))
	if err := cfg.SetMCPServer("srv", config.MCPServerConfig{
		Transport: config.TransportStdio, Command: "x",
	}); err != nil {
		t.Fatal(err)
	}
	longA := strings.Repeat("a", 90)
	longB := strings.Repeat("a", 91)
	m := NewMCPManager(cfg, context.Background())
	defer m.CloseAll()
	m.clients["srv"] = &mcpClient{Name: "srv", Tools: []mcpToolDef{
		{Name: ""}, {Name: "  "}, {Name: longA}, {Name: longB},
	}}
	names := m.ToolPoolNames()
	if len(names) != 2 {
		t.Fatalf("空名应跳过且保留两个长名工具: %v", names)
	}
	if names[0] == names[1] {
		t.Fatalf("长名截断后必须仍保持唯一: %v", names)
	}
	for _, n := range names {
		if len(n) > mcpMaxToolNameLen {
			t.Errorf("工具名超过 %d: len=%d %q", mcpMaxToolNameLen, len(n), n)
		}
	}
}
