package hooks

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"strings"
)

// scriptRunResult 是一次脚本执行的捕获结果。
type scriptRunResult struct {
	stdout    string
	stderr    string
	err       error
	timedOut  bool
	cancelled bool
	truncated bool // stdout 超过捕获上限被截断（头部丢失）
}

// evaluateScriptResult 把脚本执行结果映射为拦截原因（"" = 放行）与可选的 JSON 决策：
//   - 退出码 0 且 stdout 为空：放行；
//   - 退出码 0 且 stdout 为 JSON 决策：按 decision=block/approve、hookSpecificOutput.permissionDecision、continue 判定；
//   - 退出码 0 且 stdout 为普通文本：作为拦截原因（兼容简单脚本）；
//   - 退出码 2：始终拦截，优先使用 JSON 原因或 stderr；
//   - 其它非零退出、启动失败、超时/取消：默认 fail-closed；onFailure=allow 时放行并告警。
func evaluateScriptResult(log *slog.Logger, cfg ScriptHookConfig, res scriptRunResult) (string, *ScriptHookOutput) {
	if res.err != nil {
		var exitErr *exec.ExitError
		isExit := errors.As(res.err, &exitErr)
		if isExit && exitErr.ExitCode() == 2 {
			if reason, ok := scriptJSONBlockReason(res.stdout); ok {
				return reason, nil
			}
			if msg := strings.TrimSpace(res.stderr); msg != "" {
				return msg, nil
			}
			if trimmed := strings.TrimSpace(res.stdout); trimmed != "" && !strings.HasPrefix(trimmed, "{") {
				return trimmed, nil
			}
			return fmt.Sprintf("blocked by hook script (exit 2, %s)", cfg.Event), nil
		}
		// 取消优先于 onFailure=allow：用户 Stop/退出中断脚本时绝不能放行被拦下的工具调用。
		if res.cancelled {
			return fmt.Sprintf("hook script cancelled (%s)", cfg.Event), nil
		}
		if cfg.OnFailure == ScriptFailureAllow {
			log.Warn("hook: script failed (allowed by onFailure=allow)",
				"event", cfg.Event,
				"command", cfg.Command,
				"error", res.err)
			return "", nil
		}
		if res.timedOut {
			return fmt.Sprintf("hook script timed out after %ds (%s)", cfg.TimeoutSeconds, cfg.Event), nil
		}
		if isExit {
			if reason, ok := scriptJSONBlockReason(res.stdout); ok {
				return reason, nil
			}
			if msg := firstNonEmpty(res.stderr, res.stdout); msg != "" {
				return msg, nil
			}
			return fmt.Sprintf("hook script exited with code %d (%s)", exitErr.ExitCode(), cfg.Event), nil
		}
		return fmt.Sprintf("hook script failed to start: %v", res.err), nil
	}
	trimmed := strings.TrimSpace(res.stdout)
	if res.truncated {
		// 输出超过捕获上限，头部已丢失，JSON 决策不再可信：
		// 明确按失败策略处理，而不是把残尾文本当成拦截原因或决策。
		if cfg.OnFailure == ScriptFailureAllow {
			log.Warn("hook: script output truncated (allowed by onFailure=allow)",
				"event", cfg.Event, "command", cfg.Command)
			return "", nil
		}
		return fmt.Sprintf("hook script output exceeded %d bytes and was truncated (%s)", maxScriptCaptureBytes, cfg.Event), nil
	}
	if trimmed == "" {
		return "", nil
	}
	out, ok := parseScriptOutput(trimmed)
	if !ok {
		// 普通文本，或看起来像 JSON 但解析失败：按拦截原因透传，保持 fail-closed。
		return trimmed, nil
	}
	return scriptOutputBlockReason(*out), out
}

// parseScriptOutput 把脚本 stdout 解析为 JSON 决策对象。
// ok=false 表示不是合法 JSON 决策（普通文本、非对象或解析失败）。
func parseScriptOutput(stdout string) (*ScriptHookOutput, bool) {
	trimmed := strings.TrimSpace(stdout)
	if !strings.HasPrefix(trimmed, "{") {
		return nil, false
	}
	var out ScriptHookOutput
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return nil, false
	}
	return &out, true
}

// scriptUpdatedInput 提取 JSON 决策里的 updatedInput（hookSpecificOutput 优先）。
func scriptUpdatedInput(out *ScriptHookOutput) map[string]any {
	if out == nil {
		return nil
	}
	if h := out.HookSpecificOutput; h != nil && h.UpdatedInput != nil {
		return h.UpdatedInput
	}
	return out.UpdatedInput
}

// scriptUpdatedToolOutput 提取 PostToolUse JSON 决策里的替换输出，兼容主流字段别名。
// 顺序：hookSpecificOutput 内 updatedToolOutput → updatedOutput → updatedMCPToolOutput，
// 然后是顶层同名字段。
func scriptUpdatedToolOutput(out *ScriptHookOutput) (string, bool) {
	if out == nil {
		return "", false
	}
	var candidates []any
	if h := out.HookSpecificOutput; h != nil {
		candidates = append(candidates, h.UpdatedToolOutput, h.UpdatedOutput, h.UpdatedMCPToolOutput)
	}
	candidates = append(candidates, out.UpdatedToolOutput, out.UpdatedOutput, out.UpdatedMCPToolOutput)
	for _, c := range candidates {
		if s, ok := scriptValueString(c); ok {
			return s, true
		}
	}
	return "", false
}

// scriptValueString 把 JSON 任意值转成工具输出文本：字符串原样，其余序列化为 JSON。
func scriptValueString(v any) (string, bool) {
	if v == nil {
		return "", false
	}
	if s, ok := v.(string); ok {
		return s, true
	}
	data, err := json.Marshal(v)
	if err != nil {
		return "", false
	}
	return string(data), true
}

// scriptAdditionalContexts 提取 JSON 决策里的附加上下文：
// 同时收集 hookSpecificOutput 与顶层的 additionalContext / additional_context（下划线别名），
// 去空白后按出现顺序去重；注入模型时的 10000 字符总上限仍由 SystemReminderBlocks 统一控制。
func scriptAdditionalContexts(out *ScriptHookOutput) []string {
	if out == nil {
		return nil
	}
	var candidates []string
	if h := out.HookSpecificOutput; h != nil {
		candidates = append(candidates, h.AdditionalContext, h.AdditionalContextSnake)
	}
	candidates = append(candidates, out.AdditionalContext, out.AdditionalContextSnake)

	var contexts []string
	seen := make(map[string]bool, len(candidates))
	for _, c := range candidates {
		c = strings.TrimSpace(c)
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		contexts = append(contexts, c)
	}
	return contexts
}

// scriptJSONBlockReason 从 stdout 的 JSON 决策中提取拦截原因；ok=false 表示不是结构化 JSON 拦截。
func scriptJSONBlockReason(stdout string) (string, bool) {
	out, ok := parseScriptOutput(stdout)
	if !ok {
		return "", false
	}
	if reason := scriptOutputBlockReason(*out); reason != "" {
		return reason, true
	}
	return "", false
}

// permissionBlockReason 从 permissionDecision 与 decision 字段提取阻塞原因（"" = 未阻塞）。
// PreCompact 与通用决策共用这一段；PreCompact 不处理 continue 字段。
func permissionBlockReason(out ScriptHookOutput) string {
	if h := out.HookSpecificOutput; h != nil {
		switch strings.ToLower(strings.TrimSpace(h.PermissionDecision)) {
		case "deny":
			return firstNonEmpty(h.PermissionDecisionReason, out.Reason, "hook denied by script")
		case "ask":
			// 当前 HookSystem 没有脚本级「询问用户」通道，按安全默认拒绝并说明。
			return firstNonEmpty(h.PermissionDecisionReason, out.Reason, "hook requested user approval (not supported; treated as deny)")
		}
	}
	switch strings.ToLower(strings.TrimSpace(out.Decision)) {
	case "block", "deny":
		return firstNonEmpty(out.Reason, "hook blocked by script")
	}
	return ""
}

// scriptOutputBlockReason 解析结构化 JSON 决策为拦截原因（"" = 放行）。
func scriptOutputBlockReason(out ScriptHookOutput) string {
	if reason := permissionBlockReason(out); reason != "" {
		return reason
	}
	switch strings.ToLower(strings.TrimSpace(out.Decision)) {
	case "approve", "allow":
		return ""
	}
	if out.Continue != nil && !*out.Continue {
		return firstNonEmpty(out.StopReason, out.Reason, "hook stopped the action")
	}
	return ""
}
