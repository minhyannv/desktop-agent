package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"desktop-agent/backend/hooks"
)

// 用户脚本 hook 配置落盘/重载保留，并统一规范化事件名、命令空白与超时。
func TestScriptHooksPersistAndNormalize(t *testing.T) {
	c := testConfig(t)
	in := []hooks.ScriptHookConfig{
		{
			Event:   " user_prompt_submit ",
			Command: "  hook-cmd  ",
			Args:    []string{"--flag", "a b"},
			Matcher: "  ^bash$  ",
		},
		{
			Event:          "POST_TOOL_USE",
			Command:        "record",
			OnFailure:      " ALLOW ",
			TimeoutSeconds: 999,
		},
	}
	if err := c.SetScriptHooks(in); err != nil {
		t.Fatalf("SetScriptHooks 失败: %v", err)
	}
	want := []hooks.ScriptHookConfig{
		{Event: hooks.ScriptEventUserPromptSubmit, Command: "hook-cmd", Args: []string{"--flag", "a b"}, Matcher: "^bash$", OnFailure: hooks.ScriptFailureBlock, TimeoutSeconds: hooks.DefaultScriptTimeoutSeconds},
		{Event: hooks.ScriptEventPostToolUse, Command: "record", OnFailure: hooks.ScriptFailureAllow, TimeoutSeconds: hooks.MaxScriptTimeoutSeconds},
	}
	got := c.ScriptHooksInfo()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("内存快照 = %+v, want %+v", got, want)
	}
	// 返回的是深拷贝：外部改 Args 不影响内部配置。
	got[0].Args[0] = "mutated"
	if c.ScriptHooksInfo()[0].Args[0] != "--flag" {
		t.Error("ScriptHooksInfo 未隔离 Args 切片")
	}

	data, err := os.ReadFile(c.path)
	if err != nil {
		t.Fatalf("配置应落盘: %v", err)
	}
	var raw struct {
		Hooks []hooks.ScriptHookConfig `json:"hooks"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("落盘 JSON 不合法: %v", err)
	}
	if !reflect.DeepEqual(raw.Hooks, want) {
		t.Errorf("落盘 hooks = %+v, want %+v", raw.Hooks, want)
	}

	reloaded := LoadConfigFrom(c.path)
	if got := reloaded.ScriptHooksInfo(); !reflect.DeepEqual(got, want) {
		t.Errorf("重载后 hooks = %+v, want %+v", got, want)
	}

	// 保存其他设置时不得丢失 hooks 段。
	if err := c.SetTimezone("UTC"); err != nil {
		t.Fatalf("SetTimezone 失败: %v", err)
	}
	if got := LoadConfigFrom(c.path).ScriptHooksInfo(); !reflect.DeepEqual(got, want) {
		t.Errorf("保存其他设置后 hooks 丢失: %+v", got)
	}
}

// 加载时非法 hook 条目跳过并告警，合法条目仍生效。
func TestLoadConfigSkipsInvalidScriptHooks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	body := `{
  "hooks": [
    {"event": "bogus", "command": "x"},
    {"event": "PreToolUse", "command": "   "},
    {"event": "pre-tool-use", "command": "bad", "timeoutSeconds": -1},
    {"event": "PreToolUse", "command": "bad-regex", "matcher": "["},
    {"event": "PreToolUse", "command": "bad-policy", "onFailure": "maybe"},
    {"event": "PreToolUse", "command": " good ", "timeoutSeconds": 0},
    {"event": "Stop", "command": "finish", "onFailure": "allow"},
    {"event": "PostToolUse", "command": "tail", "timeoutSeconds": 500}
  ]
}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := LoadConfigFrom(path)
	want := []hooks.ScriptHookConfig{
		{Event: hooks.ScriptEventPreToolUse, Command: "good", OnFailure: hooks.ScriptFailureBlock, TimeoutSeconds: hooks.DefaultScriptTimeoutSeconds},
		{Event: hooks.ScriptEventStop, Command: "finish", OnFailure: hooks.ScriptFailureAllow, TimeoutSeconds: hooks.DefaultScriptTimeoutSeconds},
		{Event: hooks.ScriptEventPostToolUse, Command: "tail", OnFailure: hooks.ScriptFailureBlock, TimeoutSeconds: hooks.MaxScriptTimeoutSeconds},
	}
	if got := cfg.ScriptHooksInfo(); !reflect.DeepEqual(got, want) {
		t.Fatalf("加载规范化结果 = %+v, want %+v", got, want)
	}
}

// SetScriptHooks 校验失败返回错误且不改动现有配置/磁盘。
func TestSetScriptHooksRejectsInvalidWithoutMutating(t *testing.T) {
	c := testConfig(t)
	valid := []hooks.ScriptHookConfig{{Event: hooks.ScriptEventUserPromptSubmit, Command: "ok", OnFailure: hooks.ScriptFailureBlock, TimeoutSeconds: hooks.DefaultScriptTimeoutSeconds}}
	if err := c.SetScriptHooks(valid); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(c.path)
	if err != nil {
		t.Fatal(err)
	}
	badCases := [][]hooks.ScriptHookConfig{
		{{Event: "Unknown", Command: "ok"}},
		{{Event: hooks.ScriptEventPreToolUse, Command: "  "}},
		{{Event: hooks.ScriptEventPreToolUse, Command: "ok", TimeoutSeconds: -1}},
		{{Event: hooks.ScriptEventPreToolUse, Command: "ok", Matcher: "["}},
		{{Event: hooks.ScriptEventPreToolUse, Command: "ok", OnFailure: "maybe"}},
	}
	for _, bad := range badCases {
		if err := c.SetScriptHooks(bad); err == nil {
			t.Errorf("非法 hooks 应报错: %+v", bad)
		}
		if got := c.ScriptHooksInfo(); !reflect.DeepEqual(got, valid) {
			t.Errorf("校验失败不应改动配置: %+v", got)
		}
	}
	after, err := os.ReadFile(c.path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Errorf("校验失败不应写盘:\nbefore=%s\nafter=%s", before, after)
	}
	// 空列表表示清空脚本 hook。
	if err := c.SetScriptHooks(nil); err != nil {
		t.Fatal(err)
	}
	if got := c.ScriptHooksInfo(); len(got) != 0 {
		t.Errorf("清空后仍有 hooks: %+v", got)
	}
	if data, _ := os.ReadFile(c.path); strings.Contains(string(data), `"hooks"`) {
		t.Errorf("清空后不应再落盘 hooks 字段: %s", data)
	}
}

// 生命周期事件名（SessionStart/SessionEnd/PreCompact/SubagentStop）可保存并规范化。
func TestScriptHooksSupportLifecycleEvents(t *testing.T) {
	c := testConfig(t)
	in := []hooks.ScriptHookConfig{
		{Event: "session_start", Command: "start"},
		{Event: "SESSION-END", Command: "end"},
		{Event: "pre_compact", Command: "compact", Matcher: "^auto$"},
		{Event: "subagent-stop", Command: "substop", Matcher: "^subagent$"},
	}
	if err := c.SetScriptHooks(in); err != nil {
		t.Fatalf("生命周期事件应被接受: %v", err)
	}
	got := c.ScriptHooksInfo()
	if len(got) != 4 ||
		got[0].Event != hooks.ScriptEventSessionStart ||
		got[1].Event != hooks.ScriptEventSessionEnd ||
		got[2].Event != hooks.ScriptEventPreCompact ||
		got[3].Event != hooks.ScriptEventSubagentStop {
		t.Fatalf("事件规范化结果不符: %+v", got)
	}
}

// Windows 下 shell:true 的 args 含 % 时在保存配置阶段即被拒绝；其他平台 % 是普通字符。
func TestScriptHookShellArgValidation(t *testing.T) {
	c := testConfig(t)
	err := c.SetScriptHooks([]hooks.ScriptHookConfig{{
		Event:   hooks.ScriptEventPreToolUse,
		Command: "echo",
		Args:    []string{"%PATH%"},
		Shell:   true,
	}})
	if runtime.GOOS == "windows" {
		if err == nil || !strings.Contains(err.Error(), "%") {
			t.Fatalf("Windows 下含 %% 的 shell 参数应被拒绝，err=%v", err)
		}
		return
	}
	if err != nil {
		t.Fatalf("非 Windows 平台不应拒绝 %% 参数: %v", err)
	}
}
