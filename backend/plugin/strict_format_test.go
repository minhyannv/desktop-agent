package plugin

import (
	"encoding/json"
	"strings"
	"testing"
)

// 版本号只接受字符串；非字符串版本号不转为字符串。
func TestParseVersionStrictString(t *testing.T) {
	if got := parseVersion(json.RawMessage(`" 1.2.3 "`)); got != "1.2.3" {
		t.Errorf("字符串版本号解析 = %q, want 1.2.3", got)
	}
	for _, raw := range []string{`1`, `1.2`, `true`, `{}`} {
		if got := parseVersion(json.RawMessage(raw)); got != "" {
			t.Errorf("非字符串版本号 %s 应返回空串, got %q", raw, got)
		}
	}
}

// env 只接受字符串值的对象映射（外部插件规范），不再接受 KEY=VALUE 数组或数字值。
func TestParseMCPEnvStrictObject(t *testing.T) {
	env, err := parseMCPEnv(json.RawMessage(`{"B":"2","A":"1"}`))
	if err != nil || strings.Join(env, ",") != "A=1,B=2" {
		t.Fatalf("对象映射 env 解析失败: env=%v err=%v", env, err)
	}
	for _, raw := range []string{`["A=1"]`, `{"A":123}`, `{"A":null}`} {
		if _, err := parseMCPEnv(json.RawMessage(raw)); err == nil {
			t.Errorf("非规范 env %s 应被拒绝", raw)
		}
	}
}

// MCP 传输类型只读外部规范 type 字段，忽略本应用 config 的 transport 键。
func TestPluginMCPTransportUsesTypeOnly(t *testing.T) {
	srv, err := parseMCPServer("demo", json.RawMessage(`{"type":"sse","transport":"http","url":"https://example.com/sse"}`), varCtx{})
	if err != nil || srv.Transport != "sse" {
		t.Fatalf("type 应优先决定传输类型: srv=%+v err=%v", srv, err)
	}
	// 无 type 时按 command/url 推断（忽略 transport 键）。
	srv, err = parseMCPServer("demo", json.RawMessage(`{"transport":"sse","url":"https://example.com/mcp"}`), varCtx{})
	if err != nil || srv.Transport != "http" {
		t.Fatalf("无 type 时应按 url 推断 http: srv=%+v err=%v", srv, err)
	}
}

// hooks JSON 文件必须有顶层 hooks 包裹；内联 manifest hooks 经 decodeHookRef 兼容带或不带顶层 hooks 包裹。
func TestDecodeHookFileRequiresWrapper(t *testing.T) {
	v := varCtx{}
	var hooks []Hook
	add := func(h Hook) { hooks = append(hooks, h) }
	warn := func(string, ...any) {}
	valid := []byte(`{"hooks":{"PreToolUse":[{"matcher":"bash","hooks":[{"type":"command","command":"echo ok"}]}]}}`)
	if err := decodeHookFile(valid, v, add, warn); err != nil || len(hooks) != 1 {
		t.Fatalf("带 hooks 包裹的文件应解析成功: hooks=%v err=%v", hooks, err)
	}
	bare := []byte(`{"PreToolUse":[{"matcher":"bash","hooks":[{"type":"command","command":"echo ok"}]}]}`)
	if err := decodeHookFile(bare, v, add, warn); err == nil {
		t.Fatal("缺少顶层 hooks 字段的文件应被拒绝")
	}
}
