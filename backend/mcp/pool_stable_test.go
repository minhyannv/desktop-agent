package mcp

import (
	"context"
	"path/filepath"
	"testing"

	"desktop-agent/backend/config"
)

// 两个服务器名 normalize 后撞名（srv.a 与 srv-a 均为 srv_a）时，跨服务器前缀在任一服务器上下线后保持不变，
// 不会让同一个前缀从服务器 X 漂移到服务器 Y。
func TestCrossServerNormalizedCollisionPrefixStableAcrossConnect(t *testing.T) {
	cfg := config.LoadConfigFrom(filepath.Join(t.TempDir(), "config.json"))
	for _, name := range []string{"srv.a", "srv-a"} {
		if err := cfg.SetMCPServer(name, config.MCPServerConfig{Transport: config.TransportStdio, Command: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	m := NewMCPManager(cfg, context.Background())
	defer m.CloseAll()

	// 仅 srv.a 在线
	m.clients["srv.a"] = &mcpClient{Name: "srv.a", Tools: []mcpToolDef{{Name: "read"}}}
	alone := m.ToolPoolNames()
	if len(alone) != 1 {
		t.Fatalf("单个在线应有一个工具，got %v", alone)
	}

	// 两个都在线：工具名均不能与 alone[0] 冲突（alone[0] 仍指向 srv.a 或两边用稳定哈希互不覆盖）。
	m.clients["srv-a"] = &mcpClient{Name: "srv-a", Tools: []mcpToolDef{{Name: "read"}}}
	both := m.ToolPoolNames()
	if len(both) != 2 || both[0] == both[1] {
		t.Fatalf("两个在线应有两个互不相同的工具名，got %v", both)
	}

	// 换成只有 srv-a 在线：其名字不变（仍是 both 里属于 srv-a 的那个），且归属服务器仍是 srv-a。
	m.mu.Lock()
	delete(m.clients, "srv.a")
	m.mu.Unlock()
	onlySecond := m.ToolPoolNames()
	if len(onlySecond) != 1 {
		t.Fatalf("切到单服务器在线应有 1 个工具，got %v", onlySecond)
	}
	contains := func(list []string, target string) bool {
		for _, x := range list {
			if x == target {
				return true
			}
		}
		return false
	}
	if onlySecond[0] == alone[0] {
		t.Fatalf("不同服务器分配到了相同前缀名: alone=%v both=%v onlySecond=%v", alone, both, onlySecond)
	}
	if !contains(both, alone[0]) || !contains(both, onlySecond[0]) {
		t.Fatalf("单在线名字在双在线时必须保持不变（不漂移）：alone=%v onlySecond=%v both=%v", alone, onlySecond, both)
	}
	m.mu.Lock()
	poolNow := m.poolTools(nil)
	m.mu.Unlock()
	if len(poolNow) != 1 || poolNow[0].name != onlySecond[0] || poolNow[0].client.Name != "srv-a" {
		t.Fatalf("onlySecond 名字必须仍映射到 srv-a 而非其他服务器: %+v", poolNow)
	}
}
