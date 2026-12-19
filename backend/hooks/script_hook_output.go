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
		if res.cancelled {
			return fmt.Sprintf("hook script cancelled (%s)", cfg.Event), nil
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
	if trimmed == "" {
		return "", nil
	}
	if !strings.HasPrefix(trimmed, "{") {
		return trimmed, nil
	}
	var out ScriptHookOutput
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		// 看起来像 JSON 但解析失败：沿用普通文本语义拦截，保持 fail-closed。
		return trimmed, nil
	}
	return scriptOutputBlockReason(out), &out
}

// scriptUpdatedInput 提取 JSON 决策里的 updatedInput（hookSpecificOutput 优先）。
func scriptUpdatedInput(out *ScriptHookOutput) map[string]any {
	if out == nil {
		return nil
	}
	if out.HookSpecificOutput != nil && out.HookSpecificOutput.UpdatedInput != nil {
		return out.HookSpecificOutput.UpdatedInput
	}
	return out.UpdatedInput
}

// scriptUpdatedToolOutput 提取 PostToolUse JSON 决策里的替换输出，兼容主流字段别名。
func scriptUpdatedToolOutput(out *ScriptHookOutput) (string, bool) {
	if out == nil {
		return "", false
	}
	if out.HookSpecificOutput != nil {
		if s, ok := scriptValueString(out.HookSpecificOutput.UpdatedToolOutput); ok {
			return s, true
		}
		if s, ok := scriptValueString(out.HookSpecificOutput.UpdatedOutput); ok {
			return s, true
		}
		if s, ok := scriptValueString(out.HookSpecificOutput.UpdatedMCPToolOutput); ok {
			return s, true
		}
	}
	if s, ok := scriptValueString(out.UpdatedToolOutput); ok {
		return s, true
	}
	if s, ok := scriptValueString(out.UpdatedOutput); ok {
		return s, true
	}
	if s, ok := scriptValueString(out.UpdatedMCPToolOutput); ok {
		return s, true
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

// scriptAdditionalContexts 提取 JSON 决策里的附加上下文（兼容顶层字段别名）。
func scriptAdditionalContexts(out *ScriptHookOutput) []string {
	if out == nil {
		return nil
	}
	var contexts []string
	if out.HookSpecificOutput != nil {
		contexts = appendNonEmptyStrings(contexts, strings.TrimSpace(out.HookSpecificOutput.AdditionalContext))
	}
	if top := strings.TrimSpace(out.AdditionalContext); top != "" {
		if len(contexts) == 0 || contexts[0] != top {
			contexts = append(contexts, top)
		}
	}
	return contexts
}

// scriptPreCompactBlockReason 解析 PreCompact 的阻止决策（忽略 continue 字段，
// 对齐主流：PreCompact 会丢弃 continue/systemMessage）。
func scriptPreCompactBlockReason(out ScriptHookOutput) string {
	if out.HookSpecificOutput != nil {
		switch strings.ToLower(strings.TrimSpace(out.HookSpecificOutput.PermissionDecision)) {
		case "deny":
			return firstNonEmpty(out.HookSpecificOutput.PermissionDecisionReason, out.Reason, "hook denied by script")
		case "ask":
			return firstNonEmpty(out.HookSpecificOutput.PermissionDecisionReason, out.Reason, "hook requested user approval (not supported; treated as deny)")
		}
	}
	switch strings.ToLower(strings.TrimSpace(out.Decision)) {
	case "block", "deny":
		return firstNonEmpty(out.Reason, "hook blocked by script")
	}
	return ""
}

// scriptJSONBlockReason 从 stdout 的 JSON 决策中提取拦截原因；ok=false 表示不是结构化 JSON 拦截。
func scriptJSONBlockReason(stdout string) (string, bool) {
	trimmed := strings.TrimSpace(stdout)
	if !strings.HasPrefix(trimmed, "{") {
		return "", false
	}
	var out ScriptHookOutput
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return "", false
	}
	reason := scriptOutputBlockReason(out)
	if reason == "" {
		return "", false
	}
	return reason, true
}

// scriptOutputBlockReason 解析结构化 JSON 决策为拦截原因（"" = 放行）。
func scriptOutputBlockReason(out ScriptHookOutput) string {
	if out.HookSpecificOutput != nil {
		hso := out.HookSpecificOutput
		switch strings.ToLower(strings.TrimSpace(hso.PermissionDecision)) {
		case "deny":
			return firstNonEmpty(hso.PermissionDecisionReason, out.Reason, "hook denied by script")
		case "ask":
			// 当前 HookSystem 没有脚本级「询问用户」通道，按安全默认拒绝并说明。
			return firstNonEmpty(hso.PermissionDecisionReason, out.Reason, "hook requested user approval (not supported; treated as deny)")
		}
	}
	switch strings.ToLower(strings.TrimSpace(out.Decision)) {
	case "block", "deny":
		return firstNonEmpty(out.Reason, "hook blocked by script")
	case "approve", "allow":
		return ""
	}
	if out.Continue != nil && !*out.Continue {
		return firstNonEmpty(out.StopReason, out.Reason, "hook stopped the action")
	}
	return ""
}
