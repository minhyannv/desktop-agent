package hooks

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestScriptHookHelperProcess 是脚本 hook 测试用的子进程入口：
// 由测试二进制自身充当外部脚本，避免依赖平台 shell 或脚本解释器。
func TestScriptHookHelperProcess(t *testing.T) {
	mode := ""
	var extra []string
	for i, a := range os.Args {
		if a == "--" {
			if i+1 < len(os.Args) {
				mode = os.Args[i+1]
				extra = os.Args[i+2:]
			}
			break
		}
	}
	if mode == "" {
		return // 正常跑测试时的空调用
	}
	input, err := readAllStdin()
	if err != nil {
		fmt.Fprintln(os.Stderr, "helper read stdin:", err)
		os.Exit(4)
	}
	switch mode {
	case "prompt-block":
		var in struct {
			Event  string `json:"event"`
			Prompt string `json:"prompt"`
		}
		if err := json.Unmarshal(input, &in); err != nil || in.Event != ScriptEventUserPromptSubmit {
			fmt.Fprintf(os.Stderr, "helper bad payload: %s", input)
			os.Exit(4)
		}
		if strings.Contains(in.Prompt, "BLOCK_ME") {
			fmt.Fprint(os.Stdout, "blocked by prompt hook")
		}
		os.Exit(0)
	case "pre-check":
		var in struct {
			Event         string         `json:"event"`
			HookEventName string         `json:"hook_event_name"`
			SessionID     string         `json:"session_id"`
			Tool          string         `json:"tool"`
			ToolName      string         `json:"tool_name"`
			ToolCallID    string         `json:"toolCallId"`
			ToolUseID     string         `json:"tool_use_id"`
			Input         map[string]any `json:"input"`
			ToolInput     map[string]any `json:"tool_input"`
			Cwd           string         `json:"cwd"`
		}
		if err := json.Unmarshal(input, &in); err != nil || in.Event != ScriptEventPreToolUse {
			fmt.Fprintf(os.Stderr, "helper bad payload: %s", input)
			os.Exit(4)
		}
		cmd, _ := in.Input["command"].(string)
		if in.Tool == "bash" && cmd == "echo bad" && in.ToolCallID == "call-1" && in.Cwd == extra[0] &&
			in.HookEventName == ScriptEventPreToolUse && in.ToolName == in.Tool && in.ToolUseID == in.ToolCallID && in.ToolInput["command"] == cmd {
			if len(extra) < 2 || in.SessionID == extra[1] {
				fmt.Fprint(os.Stdout, "blocked by pre hook")
			}
		}
		os.Exit(0)
	case "post-record":
		if len(extra) == 0 {
			os.Exit(4)
		}
		if err := os.WriteFile(extra[0], input, 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(4)
		}
		os.Exit(0)
	case "session-start-record":
		if len(extra) == 0 {
			os.Exit(4)
		}
		var in struct {
			Event         string `json:"event"`
			HookEventName string `json:"hook_event_name"`
			SessionID     string `json:"session_id"`
			Source        string `json:"source"`
			Cwd           string `json:"cwd"`
			Model         string `json:"model"`
		}
		if err := json.Unmarshal(input, &in); err != nil || in.Event != ScriptEventSessionStart ||
			in.HookEventName != ScriptEventSessionStart || in.Source == "" || in.Model == "" || in.SessionID == "" {
			fmt.Fprintf(os.Stderr, "helper bad session-start payload: %s", input)
			os.Exit(4)
		}
		if err := os.WriteFile(extra[0], input, 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(4)
		}
		fmt.Fprint(os.Stdout, "remember repo rules")
		os.Exit(0)
	case "session-end-record":
		if len(extra) == 0 {
			os.Exit(4)
		}
		if err := os.WriteFile(extra[0], input, 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(4)
		}
		os.Exit(0)
	case "precompact-block":
		var in struct {
			Event              string `json:"event"`
			Trigger            string `json:"trigger"`
			CustomInstructions string `json:"custom_instructions"`
		}
		if err := json.Unmarshal(input, &in); err != nil || in.Event != ScriptEventPreCompact || in.Trigger == "" {
			fmt.Fprintf(os.Stderr, "helper bad precompact payload: %s", input)
			os.Exit(4)
		}
		fmt.Fprint(os.Stdout, `{"decision":"block","reason":"too important to compact"}`)
		os.Exit(0)
	case "precompact-note":
		fmt.Fprint(os.Stdout, "keep API details")
		os.Exit(0)
	case "subagent-stop":
		var in struct {
			Event                string `json:"event"`
			HookEventName        string `json:"hook_event_name"`
			SessionID            string `json:"session_id"`
			AgentID              string `json:"agent_id"`
			AgentType            string `json:"agent_type"`
			LastAssistantMessage string `json:"last_assistant_message"`
			StopHookActive       bool   `json:"stop_hook_active"`
		}
		if err := json.Unmarshal(input, &in); err != nil || in.Event != ScriptEventSubagentStop ||
			in.HookEventName != ScriptEventSubagentStop || in.AgentID == "" || in.AgentType == "" {
			fmt.Fprintf(os.Stderr, "helper bad subagent-stop payload: %s", input)
			os.Exit(4)
		}
		if len(extra) > 0 {
			if err := os.WriteFile(extra[0], input, 0o600); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(4)
			}
		}
		if strings.Contains(in.LastAssistantMessage, "DONE") && !in.StopHookActive {
			fmt.Fprint(os.Stdout, "needs verification")
		}
		os.Exit(0)
	case "post-update":
		fmt.Fprint(os.Stdout, `{"hookSpecificOutput":{"hookEventName":"PostToolUse","updatedToolOutput":"replaced output","additionalContext":"post context"}}`)
		os.Exit(0)
	case "post-feedback":
		fmt.Fprint(os.Stdout, `{"decision":"block","reason":"please verify"}`)
		os.Exit(0)
	case "fail":
		fmt.Fprint(os.Stderr, "deny from stderr")
		os.Exit(2)
	case "fail-other":
		fmt.Fprint(os.Stderr, "crashed")
		os.Exit(1)
	case "json-deny":
		fmt.Fprint(os.Stdout, `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"denied by json"}}`)
		os.Exit(0)
	case "json-block":
		fmt.Fprint(os.Stdout, `{"decision":"block","reason":"blocked by json"}`)
		os.Exit(0)
	case "json-allow":
		fmt.Fprint(os.Stdout, `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"allow"}}`)
		os.Exit(0)
	case "json-updated-input":
		fmt.Fprint(os.Stdout, `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"allow","updatedInput":{"command":"echo good"}}}`)
		os.Exit(0)
	case "json-continue-false":
		fmt.Fprint(os.Stdout, `{"continue":false,"stopReason":"stopped by json"}`)
		os.Exit(0)
	case "stop-block":
		var in struct {
			Event                string `json:"event"`
			HookEventName        string `json:"hook_event_name"`
			LastAssistantMessage string `json:"last_assistant_message"`
		}
		if err := json.Unmarshal(input, &in); err != nil || in.Event != ScriptEventStop || in.HookEventName != ScriptEventStop {
			fmt.Fprintf(os.Stderr, "helper bad stop payload: %s", input)
			os.Exit(4)
		}
		if strings.Contains(in.LastAssistantMessage, "DONE") {
			fmt.Fprint(os.Stdout, "need more work")
		}
		os.Exit(0)
	case "sleep":
		time.Sleep(5 * time.Second)
		os.Exit(0)
	case "check-secret":
		if os.Getenv("HOOK_TEST_API_KEY") != "" {
			fmt.Fprint(os.Stdout, "leaked secret")
		}
		os.Exit(0)
	case "shell-args":
		out, _ := json.Marshal(extra)
		fmt.Fprint(os.Stdout, string(out))
		os.Exit(0)
	default:
		fmt.Fprintln(os.Stderr, "unknown helper mode", mode)
		os.Exit(4)
	}
}

func readAllStdin() ([]byte, error) {
	return io.ReadAll(os.Stdin)
}

// helperHook 构造调用测试二进制自身作脚本的配置。
func helperHook(event string, timeoutSeconds int, mode string, extra ...string) ScriptHookConfig {
	exe, _ := os.Executable()
	args := []string{"-test.run=^TestScriptHookHelperProcess$", "--", mode}
	args = append(args, extra...)
	return ScriptHookConfig{
		Event:          event,
		Command:        exe,
		Args:           args,
		TimeoutSeconds: timeoutSeconds,
	}
}

func TestScriptHookPromptBlockAndAllow(t *testing.T) {
	h := NewHookSystem()
	RegisterScriptHooks(h, func() []ScriptHookConfig {
		return []ScriptHookConfig{helperHook(ScriptEventUserPromptSubmit, 5, "prompt-block")}
	}, nil)

	if got := h.TriggerUserPromptSubmit("please BLOCK_ME now").BlockReason; got != "blocked by prompt hook" {
		t.Fatalf("命中脚本拦截原因 = %q", got)
	}
	if got := h.TriggerUserPromptSubmit("正常输入").BlockReason; got != "" {
		t.Fatalf("未命中脚本不应拦截：%q", got)
	}
}

func TestScriptHookPreToolPayloadAndBuiltinOrder(t *testing.T) {
	dir := t.TempDir()
	provider := func() []ScriptHookConfig {
		return []ScriptHookConfig{helperHook(ScriptEventPreToolUse, 5, "pre-check", dir)}
	}

	t.Run("工具载荷与拦截", func(t *testing.T) {
		h := NewHookSystem()
		RegisterScriptHooks(h, provider, nil)
		tc := &ToolCallCtx{
			ID: "call-1", Name: "bash", Input: map[string]any{"command": "echo bad"},
			Cwd: dir, Ctx: context.Background(),
		}
		if got := h.TriggerPreToolUse(tc); got != "blocked by pre hook" {
			t.Fatalf("PreToolUse 脚本拦截原因 = %q", got)
		}
		allow := &ToolCallCtx{
			ID: "call-2", Name: "bash", Input: map[string]any{"command": "echo ok"},
			Cwd: dir, Ctx: context.Background(),
		}
		if got := h.TriggerPreToolUse(allow); got != "" {
			t.Fatalf("不匹配的调用应放行：%q", got)
		}
	})

	t.Run("内置 hook 先执行且脚本不能覆盖", func(t *testing.T) {
		h := NewHookSystem()
		h.RegisterPreToolUse(func(*ToolCallCtx) string { return "builtin denied" })
		RegisterScriptHooks(h, provider, nil)
		tc := &ToolCallCtx{
			ID: "call-1", Name: "bash", Input: map[string]any{"command": "echo bad"},
			Cwd: dir, Ctx: context.Background(),
		}
		if got := h.TriggerPreToolUse(tc); got != "builtin denied" {
			t.Fatalf("脚本不得覆盖内置拒绝，got %q", got)
		}
	})
}

func TestScriptHookJSONProtocolAndMatcher(t *testing.T) {
	t.Run("JSON deny/block/allow", func(t *testing.T) {
		cases := []struct {
			mode string
			want string
		}{
			{"json-deny", "denied by json"},
			{"json-block", "blocked by json"},
			{"json-continue-false", "stopped by json"},
			{"json-allow", ""},
		}
		for _, tc := range cases {
			h := NewHookSystem()
			cfg := helperHook(ScriptEventPreToolUse, 5, tc.mode)
			RegisterScriptHooks(h, func() []ScriptHookConfig {
				return []ScriptHookConfig{cfg}
			}, nil)
			call := &ToolCallCtx{Name: "bash", Input: map[string]any{"command": "ls"}, Ctx: context.Background()}
			if got := h.TriggerPreToolUse(call); got != tc.want {
				t.Errorf("mode %s 结果 = %q, want %q", tc.mode, got, tc.want)
			}
		}
	})

	t.Run("退出码 2 拦截", func(t *testing.T) {
		h := NewHookSystem()
		RegisterScriptHooks(h, func() []ScriptHookConfig {
			return []ScriptHookConfig{helperHook(ScriptEventUserPromptSubmit, 5, "fail")}
		}, nil)
		if got := h.TriggerUserPromptSubmit("hi").BlockReason; !strings.Contains(got, "deny from stderr") {
			t.Fatalf("exit 2 应拦截并带 stderr，got %q", got)
		}
	})

	t.Run("matcher 过滤工具事件", func(t *testing.T) {
		dir := t.TempDir()
		provider := func() []ScriptHookConfig {
			cfg := helperHook(ScriptEventPreToolUse, 5, "pre-check", dir)
			cfg.Matcher = "^read_file$"
			return []ScriptHookConfig{cfg}
		}
		h := NewHookSystem()
		RegisterScriptHooks(h, provider, nil)
		call := &ToolCallCtx{ID: "call-1", Name: "bash", Input: map[string]any{"command": "echo bad"}, Cwd: dir, Ctx: context.Background()}
		if got := h.TriggerPreToolUse(call); got != "" {
			t.Fatalf("matcher 不匹配时不应执行脚本：%q", got)
		}
		h2 := NewHookSystem()
		RegisterScriptHooks(h2, func() []ScriptHookConfig {
			cfg := helperHook(ScriptEventPreToolUse, 5, "pre-check", dir)
			cfg.Matcher = "^bash$"
			return []ScriptHookConfig{cfg}
		}, nil)
		if got := h2.TriggerPreToolUse(call); got != "blocked by pre hook" {
			t.Fatalf("matcher 命中时应执行脚本并拦截，got %q", got)
		}
	})

	t.Run("非法 matcher 运行时按匹配处理（不静默跳过）", func(t *testing.T) {
		cfg := helperHook(ScriptEventPreToolUse, 5, "pre-check", t.TempDir())
		cfg.Matcher = "["
		h := NewHookSystem()
		RegisterScriptHooks(h, func() []ScriptHookConfig { return []ScriptHookConfig{cfg} }, nil)
		call := &ToolCallCtx{ID: "call-1", Name: "bash", Input: map[string]any{"command": "echo bad"}, Cwd: cfg.Args[3], Ctx: context.Background()}
		if got := h.TriggerPreToolUse(call); got != "blocked by pre hook" {
			t.Fatalf("非法 matcher 应按匹配执行脚本，got %q", got)
		}
	})

	t.Run("updatedInput 改写工具参数", func(t *testing.T) {
		h := NewHookSystem()
		cfg := helperHook(ScriptEventPreToolUse, 5, "json-updated-input")
		validated := false
		RegisterScriptHooks(h, func() []ScriptHookConfig { return []ScriptHookConfig{cfg} }, nil, func(tc *ToolCallCtx) string {
			validated = true
			if tc.Input["command"] != "echo good" {
				return "validator saw wrong input"
			}
			return ""
		})
		call := &ToolCallCtx{ID: "call-1", Name: "bash", Input: map[string]any{"command": "echo bad"}, Ctx: context.Background()}
		if got := h.TriggerPreToolUse(call); got != "" {
			t.Fatalf("updatedInput 决策应放行，got %q", got)
		}
		if !validated || !call.InputUpdated || call.Input["command"] != "echo good" {
			t.Fatalf("updatedInput 未应用：validated=%v updated=%v input=%v", validated, call.InputUpdated, call.Input)
		}
	})

	t.Run("updatedInput 复检失败则拒绝", func(t *testing.T) {
		h := NewHookSystem()
		RegisterScriptHooks(h, func() []ScriptHookConfig {
			return []ScriptHookConfig{helperHook(ScriptEventPreToolUse, 5, "json-updated-input")}
		}, nil, func(*ToolCallCtx) string { return "builtin denied updated input" })
		call := &ToolCallCtx{ID: "call-1", Name: "bash", Input: map[string]any{"command": "echo bad"}, Ctx: context.Background()}
		if got := h.TriggerPreToolUse(call); got != "builtin denied updated input" {
			t.Fatalf("复检拒绝原因 = %q", got)
		}
		if call.InputUpdated || call.Input["command"] != "echo bad" {
			t.Fatalf("复检失败不得改写原输入：%+v", call)
		}
	})

	t.Run("无 validator 时拒绝 updatedInput", func(t *testing.T) {
		h := NewHookSystem()
		RegisterScriptHooks(h, func() []ScriptHookConfig {
			return []ScriptHookConfig{helperHook(ScriptEventPreToolUse, 5, "json-updated-input")}
		}, nil)
		call := &ToolCallCtx{ID: "call-1", Name: "bash", Input: map[string]any{"command": "echo bad"}, Ctx: context.Background()}
		if got := h.TriggerPreToolUse(call); !strings.Contains(got, "no input validator") {
			t.Fatalf("无 validator 应拒绝 updatedInput，got %q", got)
		}
	})

	t.Run("shell 模式按 shell 语义执行", func(t *testing.T) {
		h := NewHookSystem()
		RegisterScriptHooks(h, func() []ScriptHookConfig {
			return []ScriptHookConfig{{Event: ScriptEventPreToolUse, Command: "echo blocked by shell", Shell: true, TimeoutSeconds: 5}}
		}, nil)
		call := &ToolCallCtx{ID: "call-1", Name: "bash", Input: map[string]any{"command": "ls"}, Ctx: context.Background()}
		if got := h.TriggerPreToolUse(call); got != "blocked by shell" {
			t.Fatalf("shell 脚本拦截原因 = %q", got)
		}
	})

	t.Run("onFailure=allow 时普通失败放行但 exit 2 仍拦截", func(t *testing.T) {
		h := NewHookSystem()
		cfg := helperHook(ScriptEventUserPromptSubmit, 5, "fail-other")
		RegisterScriptHooks(h, func() []ScriptHookConfig { return []ScriptHookConfig{cfg} }, nil)
		if got := h.TriggerUserPromptSubmit("hi").BlockReason; !strings.Contains(got, "crashed") {
			t.Fatalf("默认 fail-closed 应拦截，got %q", got)
		}
		cfg.OnFailure = ScriptFailureAllow
		if got := h.TriggerUserPromptSubmit("hi").BlockReason; got != "" {
			t.Fatalf("onFailure=allow 应放行普通失败，got %q", got)
		}
		exit2 := helperHook(ScriptEventUserPromptSubmit, 5, "fail")
		exit2.OnFailure = ScriptFailureAllow
		h2 := NewHookSystem()
		RegisterScriptHooks(h2, func() []ScriptHookConfig { return []ScriptHookConfig{exit2} }, nil)
		if got := h2.TriggerUserPromptSubmit("hi").BlockReason; !strings.Contains(got, "deny from stderr") {
			t.Fatalf("exit 2 在 onFailure=allow 下仍应拦截，got %q", got)
		}
	})

	t.Run("Stop 事件载荷与拦截", func(t *testing.T) {
		h := NewHookSystem()
		RegisterScriptHooks(h, func() []ScriptHookConfig {
			return []ScriptHookConfig{helperHook(ScriptEventStop, 5, "stop-block")}
		}, nil)
		if got := h.TriggerStop(context.Background(), "DONE", false); got != "need more work" {
			t.Fatalf("Stop hook 拦截原因 = %q", got)
		}
		if got := h.TriggerStop(context.Background(), "正常完成", false); got != "" {
			t.Fatalf("Stop hook 放行结果 = %q", got)
		}
	})

	t.Run("公共字段与主流字段别名", func(t *testing.T) {
		dir := t.TempDir()
		h := NewHookSystem()
		h.SetSession("sess-42")
		cfg := helperHook(ScriptEventPreToolUse, 5, "pre-check", dir, "sess-42")
		RegisterScriptHooks(h, func() []ScriptHookConfig { return []ScriptHookConfig{cfg} }, nil)
		call := &ToolCallCtx{ID: "call-1", Name: "bash", Input: map[string]any{"command": "echo bad"}, Cwd: dir, Ctx: context.Background()}
		if got := h.TriggerPreToolUse(call); got != "blocked by pre hook" {
			t.Fatalf("字段别名校验失败：%q", got)
		}
	})
}

func TestScriptHookPostObserverReceivesPayload(t *testing.T) {
	dir := t.TempDir()
	outPath := filepath.Join(dir, "post.json")
	var got struct {
		Event                string         `json:"event"`
		HookEventName        string         `json:"hook_event_name"`
		SessionID            string         `json:"session_id"`
		Tool                 string         `json:"tool"`
		ToolName             string         `json:"tool_name"`
		ToolCallID           string         `json:"toolCallId"`
		ToolUseID            string         `json:"tool_use_id"`
		Cwd                  string         `json:"cwd"`
		Output               string         `json:"output"`
		ToolResponse         string         `json:"tool_response"`
		Input                map[string]any `json:"input"`
		ToolInput            map[string]any `json:"tool_input"`
		LastAssistantMessage string         `json:"last_assistant_message"`
	}
	h := NewHookSystem()
	h.SetSession("post-sess")
	tc := &ToolCallCtx{
		ID: "call-9", Name: "read_file", Input: map[string]any{"path": "a.txt"},
		Cwd: dir, Ctx: context.Background(),
	}
	RegisterScriptHooks(h, func() []ScriptHookConfig {
		return []ScriptHookConfig{helperHook(ScriptEventPostToolUse, 5, "post-record", outPath)}
	}, nil)
	h.TriggerPostToolUse(tc, "file contents")

	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("PostToolUse 脚本未执行：%v", err)
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("脚本载荷不是合法 JSON：%s", data)
	}
	if got.Event != ScriptEventPostToolUse || got.HookEventName != ScriptEventPostToolUse ||
		got.SessionID != "post-sess" || got.Tool != "read_file" || got.ToolName != "read_file" ||
		got.ToolCallID != "call-9" || got.ToolUseID != "call-9" || got.Cwd != dir ||
		got.Output != "file contents" || got.ToolResponse != "file contents" ||
		got.Input["path"] != "a.txt" || got.ToolInput["path"] != "a.txt" {
		t.Errorf("PostToolUse 载荷不符：%+v", got)
	}
}

func TestScriptHookFailClosed(t *testing.T) {
	t.Run("非零退出用 stderr 拦截", func(t *testing.T) {
		h := NewHookSystem()
		RegisterScriptHooks(h, func() []ScriptHookConfig {
			return []ScriptHookConfig{helperHook(ScriptEventUserPromptSubmit, 5, "fail")}
		}, nil)
		if got := h.TriggerUserPromptSubmit("hi").BlockReason; !strings.Contains(got, "deny from stderr") {
			t.Fatalf("非零退出应拦截并带 stderr，got %q", got)
		}
	})

	t.Run("命令不存在时拦截", func(t *testing.T) {
		h := NewHookSystem()
		RegisterScriptHooks(h, func() []ScriptHookConfig {
			return []ScriptHookConfig{{Event: ScriptEventPreToolUse, Command: filepath.Join(t.TempDir(), "missing-hook")}}
		}, nil)
		tc := &ToolCallCtx{Name: "bash", Input: map[string]any{"command": "ls"}, Ctx: context.Background()}
		if got := h.TriggerPreToolUse(tc); !strings.Contains(got, "failed to start") {
			t.Fatalf("启动失败应拦截，got %q", got)
		}
	})

	t.Run("超时拦截", func(t *testing.T) {
		h := NewHookSystem()
		RegisterScriptHooks(h, func() []ScriptHookConfig {
			return []ScriptHookConfig{helperHook(ScriptEventUserPromptSubmit, 1, "sleep")}
		}, nil)
		start := time.Now()
		got := h.TriggerUserPromptSubmit("hi").BlockReason
		if !strings.Contains(got, "timed out") {
			t.Fatalf("超时应拦截，got %q", got)
		}
		if elapsed := time.Since(start); elapsed > 4*time.Second {
			t.Errorf("超时等待过久：%v", elapsed)
		}
	})
}

func TestScriptHookFiltersHostSecretsFromEnv(t *testing.T) {
	t.Setenv("HOOK_TEST_API_KEY", "should-not-leak")
	h := NewHookSystem()
	RegisterScriptHooks(h, func() []ScriptHookConfig {
		return []ScriptHookConfig{helperHook(ScriptEventUserPromptSubmit, 5, "check-secret")}
	}, nil)
	if got := h.TriggerUserPromptSubmit("hi").BlockReason; got != "" {
		t.Fatalf("敏感环境变量应被过滤，脚本却报告：%q", got)
	}
}

func TestScriptHookProviderHotReload(t *testing.T) {
	enabled := true
	h := NewHookSystem()
	RegisterScriptHooks(h, func() []ScriptHookConfig {
		if !enabled {
			return nil
		}
		return []ScriptHookConfig{helperHook(ScriptEventUserPromptSubmit, 5, "prompt-block")}
	}, nil)
	if got := h.TriggerUserPromptSubmit("BLOCK_ME").BlockReason; got == "" {
		t.Fatal("启用时脚本应拦截")
	}
	enabled = false
	if got := h.TriggerUserPromptSubmit("BLOCK_ME").BlockReason; got != "" {
		t.Fatalf("配置移除后脚本不应再执行：%q", got)
	}
}

func TestScriptHookSessionLifecycle(t *testing.T) {
	t.Run("SessionStart 输出作为附加上下文并接收 source/model", func(t *testing.T) {
		dir := t.TempDir()
		recordPath := filepath.Join(dir, "start.json")
		h := NewHookSystem()
		cfg := helperHook(ScriptEventSessionStart, 5, "session-start-record", recordPath)
		RegisterScriptHooks(h, func() []ScriptHookConfig { return []ScriptHookConfig{cfg} }, nil)

		contexts := h.TriggerSessionStart(SessionStartEvent{
			Source: "resume", Cwd: dir, Model: "gpt-test", SessionID: "sess-start",
		})
		if len(contexts) != 1 || contexts[0] != "remember repo rules" {
			t.Fatalf("SessionStart 上下文 = %q", contexts)
		}
		data, err := os.ReadFile(recordPath)
		if err != nil {
			t.Fatalf("SessionStart 脚本未执行：%v", err)
		}
		var got map[string]any
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		if got["event"] != ScriptEventSessionStart || got["hook_event_name"] != ScriptEventSessionStart ||
			got["session_id"] != "sess-start" || got["source"] != "resume" ||
			got["model"] != "gpt-test" || got["cwd"] != dir {
			t.Errorf("SessionStart 载荷不符：%v", got)
		}
	})

	t.Run("SessionEnd 仅观察并接收 reason", func(t *testing.T) {
		dir := t.TempDir()
		recordPath := filepath.Join(dir, "end.json")
		h := NewHookSystem()
		cfg := helperHook(ScriptEventSessionEnd, 5, "session-end-record", recordPath)
		RegisterScriptHooks(h, func() []ScriptHookConfig { return []ScriptHookConfig{cfg} }, nil)
		h.TriggerSessionEnd(SessionEndEvent{Reason: "prompt_input_exit", SessionID: "sess-end"})
		data, err := os.ReadFile(recordPath)
		if err != nil {
			t.Fatalf("SessionEnd 脚本未执行：%v", err)
		}
		var got map[string]any
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		if got["event"] != ScriptEventSessionEnd || got["session_id"] != "sess-end" ||
			got["reason"] != "prompt_input_exit" {
			t.Errorf("SessionEnd 载荷不符：%v", got)
		}
	})

	t.Run("matcher 匹配 source", func(t *testing.T) {
		h := NewHookSystem()
		cfg := helperHook(ScriptEventSessionStart, 5, "session-start-record", filepath.Join(t.TempDir(), "unused.json"))
		cfg.Matcher = "^compact$"
		RegisterScriptHooks(h, func() []ScriptHookConfig { return []ScriptHookConfig{cfg} }, nil)
		if got := h.TriggerSessionStart(SessionStartEvent{Source: "startup", Model: "m", SessionID: "s"}); len(got) != 0 {
			t.Fatalf("matcher 不匹配不应执行：%q", got)
		}
		if got := h.TriggerSessionStart(SessionStartEvent{Source: "compact", Model: "m", SessionID: "s"}); len(got) != 1 {
			t.Fatalf("matcher 命中应执行：%q", got)
		}
	})
}

func TestScriptHookPreCompactBlockAndInstructions(t *testing.T) {
	t.Run("JSON block 阻止压缩", func(t *testing.T) {
		h := NewHookSystem()
		cfg := helperHook(ScriptEventPreCompact, 5, "precompact-block")
		RegisterScriptHooks(h, func() []ScriptHookConfig { return []ScriptHookConfig{cfg} }, nil)
		res := h.TriggerPreCompact(PreCompactEvent{Trigger: "manual"})
		if res.BlockReason != "too important to compact" {
			t.Fatalf("PreCompact 阻止原因 = %q", res.BlockReason)
		}
	})

	t.Run("普通文本 stdout 作为摘要指示", func(t *testing.T) {
		h := NewHookSystem()
		cfg := helperHook(ScriptEventPreCompact, 5, "precompact-note")
		RegisterScriptHooks(h, func() []ScriptHookConfig { return []ScriptHookConfig{cfg} }, nil)
		res := h.TriggerPreCompact(PreCompactEvent{Trigger: "auto", CustomInstructions: "keep tests"})
		if res.BlockReason != "" || res.Instructions != "keep API details" {
			t.Fatalf("PreCompact 结果 = %+v", res)
		}
	})

	t.Run("退出码 2 阻止压缩", func(t *testing.T) {
		h := NewHookSystem()
		cfg := helperHook(ScriptEventPreCompact, 5, "fail")
		RegisterScriptHooks(h, func() []ScriptHookConfig { return []ScriptHookConfig{cfg} }, nil)
		res := h.TriggerPreCompact(PreCompactEvent{Trigger: "auto"})
		if !strings.Contains(res.BlockReason, "deny from stderr") {
			t.Fatalf("退出码 2 应阻止，got %+v", res)
		}
	})
}

func TestScriptHookPostReplacementAndFeedback(t *testing.T) {
	h := NewHookSystem()
	RegisterScriptHooks(h, func() []ScriptHookConfig {
		return []ScriptHookConfig{
			helperHook(ScriptEventPostToolUse, 5, "post-update"),
			helperHook(ScriptEventPostToolUse, 5, "post-feedback"),
		}
	}, nil)
	tc := &ToolCallCtx{ID: "c1", Name: "bash", Input: map[string]any{"command": "ls"}, Ctx: context.Background()}
	res := h.TriggerPostToolUse(tc, "original output")
	if !res.OutputUpdated || res.Output != "replaced output" {
		t.Fatalf("PostToolUse 输出替换 = %+v", res)
	}
	if len(res.AdditionalContext) != 1 || res.AdditionalContext[0] != "post context" {
		t.Fatalf("PostToolUse additionalContext = %q", res.AdditionalContext)
	}
	if len(res.Feedback) != 1 || res.Feedback[0] != "please verify" {
		t.Fatalf("PostToolUse feedback = %q", res.Feedback)
	}
}

func TestScriptHookSubagentStop(t *testing.T) {
	dir := t.TempDir()
	recordPath := filepath.Join(dir, "subagent-stop.json")
	h := NewHookSystem()
	cfg := helperHook(ScriptEventSubagentStop, 5, "subagent-stop", recordPath)
	RegisterScriptHooks(h, func() []ScriptHookConfig { return []ScriptHookConfig{cfg} }, nil)

	feedback := h.TriggerSubagentStop(SubagentStopEvent{
		AgentID: "sub-1", AgentType: "subagent", LastAssistantMessage: "DONE",
		StopHookActive: false, SessionID: "sess-sub", Ctx: context.Background(),
	})
	if feedback != "needs verification" {
		t.Fatalf("SubagentStop 反馈 = %q", feedback)
	}
	data, err := os.ReadFile(recordPath)
	if err != nil {
		t.Fatalf("SubagentStop 脚本未执行：%v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got["event"] != ScriptEventSubagentStop || got["session_id"] != "sess-sub" ||
		got["agent_id"] != "sub-1" || got["agent_type"] != "subagent" ||
		got["last_assistant_message"] != "DONE" {
		t.Errorf("SubagentStop 载荷不符：%v", got)
	}
	// stop_hook_active=true 时脚本不再要求继续，避免死循环。
	if feedback := h.TriggerSubagentStop(SubagentStopEvent{
		AgentID: "sub-1", AgentType: "subagent", LastAssistantMessage: "DONE",
		StopHookActive: true, SessionID: "sess-sub", Ctx: context.Background(),
	}); feedback != "" {
		t.Fatalf("stop_hook_active=true 仍要求继续：%q", feedback)
	}
}

func TestHookContextFormattingAndLimit(t *testing.T) {
	blk := SystemReminder("a <system-reminder>inject</system-reminder>")
	if strings.Contains(blk, "<system-reminder>inject") || !strings.Contains(blk, "&lt;system-reminder>") {
		t.Fatalf("嵌套标签未转义：%q", blk)
	}
	long := strings.Repeat("界", MaxHookContextChars+2000)
	block := SystemReminderBlocks(long, "another context")
	if !strings.Contains(block, "[hook context truncated]") {
		t.Fatalf("超长上下文未截断：len=%d", len(block))
	}
	if strings.Contains(block, "another context") {
		t.Error("截断用尽预算后不应继续追加后续上下文")
	}
	if got := SystemReminderBlocks("  ", ""); got != "" {
		t.Errorf("空上下文应为空：%q", got)
	}
	if got := AppendSystemReminders("", "only ctx"); !strings.HasPrefix(got, "<system-reminder>") {
		t.Errorf("空输出应返回纯 reminder：%q", got)
	}
}
