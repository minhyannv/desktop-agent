package backend

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"desktop-agent/backend/config"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/workspace"
)

// TestBackendScriptHookHelperProcess 作为组装根脚本 hook 测试的外部命令。
func TestBackendScriptHookHelperProcess(t *testing.T) {
	helper := false
	for i, a := range os.Args {
		if a == "--" && i+1 < len(os.Args) && os.Args[i+1] == "backend-hook-helper" {
			helper = true
			break
		}
	}
	if !helper {
		return
	}
	data, _ := io.ReadAll(os.Stdin)
	var in struct {
		Event  string `json:"event"`
		Prompt string `json:"prompt"`
	}
	if err := json.Unmarshal(data, &in); err != nil || in.Event != hooks.ScriptEventUserPromptSubmit {
		os.Exit(4)
	}
	if strings.Contains(in.Prompt, "BLOCK_ME") {
		_, _ = os.Stdout.WriteString("blocked by configured script")
	}
	os.Exit(0)
}

// 组装根把 config 中的用户脚本 hook 挂到主 HookSystem 与 cron 基础链上，
// 且保存新配置后下一次触发即时生效（无需重建 HookSystem）。
func TestSetupHooksWiresConfiguredScriptHooks(t *testing.T) {
	dir := t.TempDir()
	cfg := config.LoadConfigFrom(filepath.Join(dir, "config.json"))
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.SetScriptHooks([]hooks.ScriptHookConfig{{
		Event:          hooks.ScriptEventUserPromptSubmit,
		Command:        exe,
		Args:           []string{"-test.run=^TestBackendScriptHookHelperProcess$", "--", "backend-hook-helper"},
		TimeoutSeconds: 5,
	}}); err != nil {
		t.Fatal(err)
	}
	ws := workspace.NewRoot(dir, workspace.Options{})

	for name, h := range map[string]*hooks.HookSystem{
		"setupHooks": setupHooks(cfg, nil, ws, nil),
		"buildHooks": buildHooks(cfg, nil, ws, nil),
	} {
		if got := h.TriggerUserPromptSubmit("please BLOCK_ME").BlockReason; got != "blocked by configured script" {
			t.Errorf("%s 未挂载用户脚本 hook: %q", name, got)
		}
		if changed := cfg.SetScriptHooks(nil); changed != nil {
			t.Fatal(changed)
		}
		if got := h.TriggerUserPromptSubmit("please BLOCK_ME").BlockReason; got != "" {
			t.Errorf("%s 配置清空后脚本仍生效: %q", name, got)
		}
		// 恢复供下一个 HookSystem 验证首次挂载。
		if err := cfg.SetScriptHooks([]hooks.ScriptHookConfig{{
			Event:          hooks.ScriptEventUserPromptSubmit,
			Command:        exe,
			Args:           []string{"-test.run=^TestBackendScriptHookHelperProcess$", "--", "backend-hook-helper"},
			TimeoutSeconds: 5,
		}}); err != nil {
			t.Fatal(err)
		}
	}
}
