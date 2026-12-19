package hooks

import (
	"context"
	"encoding/json"
	"log/slog"
	"regexp"
	"strings"
	"sync"

	"desktop-agent/backend/safego"
	"desktop-agent/backend/textutil"
	"desktop-agent/backend/workspace"
)

// RegisterScriptHooks 为 HookSystem 注册八类用户脚本 hook 适配器。
// 适配器已追加在列表末尾，因此内置 hook 先执行；provider 每次触发实时读取，
// 配置保存后无需重建 HookSystem 即可生效。
// validators 用于 PreToolUse updatedInput 改写后的内置权限/硬拒绝复检；
// 未提供 validator 时 updatedInput 会被拒绝，避免绕过已执行的内置检查。
func RegisterScriptHooks(h *HookSystem, provider ScriptHookProvider, ws workspace.Provider, validators ...PreToolUseHook) {
	if h == nil || provider == nil {
		return
	}
	log := h.logger()
	var validate PreToolUseHook
	if len(validators) > 0 {
		validate = validators[0]
	}
	h.RegisterUserPromptSubmitResult(func(prompt string) UserPromptSubmitResult {
		payload := scriptHookPayload(h, ScriptEventUserPromptSubmit)
		payload.Prompt = prompt
		payload.Cwd = scriptWorkspaceDir(ws)
		return runUserPromptScripts(log, context.Background(), provider, payload)
	})
	h.RegisterPreToolUse(func(tc *ToolCallCtx) string {
		if tc == nil {
			return ""
		}
		payload := scriptToolPayload(scriptHookPayload(h, ScriptEventPreToolUse), tc, scriptCallDir(ws, tc))
		ctx := context.Background()
		if tc.Ctx != nil {
			ctx = tc.Ctx
		}
		return runPreToolScripts(log, ctx, provider, payload, tc, validate)
	})
	h.RegisterPostToolUseResult(func(tc *ToolCallCtx, output string) PostToolUseResult {
		if tc == nil {
			return PostToolUseResult{}
		}
		ctx := context.Background()
		if tc.Ctx != nil {
			ctx = tc.Ctx
		}
		// 工具已经执行完，回合取消时不再启动观察脚本。
		if ctx.Err() != nil {
			return PostToolUseResult{}
		}
		clipped, truncated := clipScriptOutput(output)
		payload := scriptToolPayload(scriptHookPayload(h, ScriptEventPostToolUse), tc, scriptCallDir(ws, tc))
		payload.Output = clipped
		payload.ToolResponse = clipped
		payload.OutputTruncated = truncated
		return runPostToolScripts(log, ctx, provider, payload, output)
	})
	h.RegisterStopWithState(func(lastAssistantMessage string, stopHookActive bool) string {
		payload := scriptHookPayload(h, ScriptEventStop)
		payload.Cwd = scriptWorkspaceDir(ws)
		payload.LastAssistantMessage = lastAssistantMessage
		payload.StopHookActive = stopHookActive
		return runFeedbackScripts(log, context.Background(), provider, payload)
	})
	h.RegisterSessionStart(func(ev SessionStartEvent) string {
		payload := scriptHookPayload(h, ScriptEventSessionStart)
		payload.SessionID = firstNonEmpty(ev.SessionID, payload.SessionID)
		payload.Cwd = ev.Cwd
		if payload.Cwd == "" {
			payload.Cwd = scriptWorkspaceDir(ws)
		}
		payload.Source = ev.Source
		payload.Model = ev.Model
		return strings.Join(runSessionStartScripts(log, context.Background(), provider, payload), "\n\n")
	})
	h.RegisterSessionEnd(func(ev SessionEndEvent) {
		payload := scriptHookPayload(h, ScriptEventSessionEnd)
		payload.SessionID = firstNonEmpty(ev.SessionID, payload.SessionID)
		payload.Cwd = scriptWorkspaceDir(ws)
		payload.Reason = ev.Reason
		runObserverScripts(log, context.Background(), provider, payload)
	})
	h.RegisterPreCompact(func(ev PreCompactEvent) PreCompactResult {
		payload := scriptHookPayload(h, ScriptEventPreCompact)
		payload.SessionID = firstNonEmpty(ev.SessionID, payload.SessionID)
		payload.Cwd = scriptWorkspaceDir(ws)
		payload.Trigger = ev.Trigger
		payload.CustomInstructions = ev.CustomInstructions
		ctx := ev.Ctx
		if ctx == nil {
			ctx = context.Background()
		}
		return runPreCompactScripts(log, ctx, provider, payload)
	})
	h.RegisterSubagentStop(func(ev SubagentStopEvent) string {
		ctx := ev.Ctx
		if ctx == nil {
			ctx = context.Background()
		}
		payload := scriptHookPayload(h, ScriptEventSubagentStop)
		payload.SessionID = firstNonEmpty(ev.SessionID, payload.SessionID)
		payload.Cwd = scriptWorkspaceDir(ws)
		payload.AgentID = ev.AgentID
		payload.AgentType = ev.AgentType
		payload.LastAssistantMessage = ev.LastAssistantMessage
		payload.StopHookActive = ev.StopHookActive
		return runFeedbackScripts(log, ctx, provider, payload)
	})
}

// runUserPromptScripts 执行用户输入事件脚本，返回拦截原因或附加的上下文。
func runUserPromptScripts(log *slog.Logger, ctx context.Context, provider ScriptHookProvider, payload scriptHookInput) UserPromptSubmitResult {
	var res UserPromptSubmitResult
	for _, cfg := range matchingScripts(log, provider(), payload) {
		runRes := executeScriptHook(ctx, cfg, payload)
		reason, out := evaluateScriptResult(log, cfg, runRes)
		if reason != "" {
			log.Warn("hook: script blocked",
				"event", payload.Event,
				"command", cfg.Command,
				"reason", textutil.TruncateStr(textutil.RedactSecrets(reason), 200))
			return UserPromptSubmitResult{BlockReason: reason}
		}
		if out != nil {
			res.AdditionalContext = appendNonEmptyStrings(res.AdditionalContext, scriptAdditionalContexts(out)...)
		}
	}
	return res
}

// runBlockingScripts 按配置顺序执行当前事件的阻塞脚本，返回首个非空拦截原因。
// 脚本失败默认按拦截处理（fail-closed）；配置 onFailure=allow 时除退出码 2 外放行并告警。
func runBlockingScripts(log *slog.Logger, ctx context.Context, provider ScriptHookProvider, payload scriptHookInput) string {
	for _, cfg := range matchingScripts(log, provider(), payload) {
		res := executeScriptHook(ctx, cfg, payload)
		reason, _ := evaluateScriptResult(log, cfg, res)
		if reason != "" {
			log.Warn("hook: script blocked",
				"event", payload.Event,
				"command", cfg.Command,
				"reason", textutil.TruncateStr(textutil.RedactSecrets(reason), 200))
			return reason
		}
	}
	return ""
}

// runPreToolScripts 执行 PreToolUse 阻塞脚本：拦截即短路，放行时应用 updatedInput 改写工具参数。
// 改写后的输入必须先经 validate（生产路径为内置权限 hook）复检，通过后才生效。
func runPreToolScripts(log *slog.Logger, ctx context.Context, provider ScriptHookProvider, payload scriptHookInput, tc *ToolCallCtx, validate PreToolUseHook) string {
	for _, cfg := range matchingScripts(log, provider(), payload) {
		res := executeScriptHook(ctx, cfg, payload)
		reason, out := evaluateScriptResult(log, cfg, res)
		if reason != "" {
			log.Warn("hook: script blocked",
				"event", payload.Event,
				"command", cfg.Command,
				"reason", textutil.TruncateStr(textutil.RedactSecrets(reason), 200))
			return reason
		}
		if out != nil && tc != nil {
			if updated := scriptUpdatedInput(out); updated != nil {
				if validate == nil {
					reason := "hook updatedInput rejected: no input validator configured"
					log.Warn("hook: script updatedInput rejected",
						"event", payload.Event, "command", cfg.Command, "reason", reason)
					return reason
				}
				candidate := *tc
				candidate.Input = updated
				candidate.InputUpdated = false
				candidate.OutsideApproved = false
				if blocked := validate(&candidate); blocked != "" {
					log.Warn("hook: script updatedInput rejected by builtin check",
						"event", payload.Event,
						"command", cfg.Command,
						"reason", textutil.TruncateStr(textutil.RedactSecrets(blocked), 200))
					return blocked
				}
				tc.Input = updated
				tc.OutsideApproved = candidate.OutsideApproved
				tc.InputUpdated = true
				payload.Input = updated
				payload.ToolInput = updated
			}
			tc.AdditionalContext = appendNonEmptyStrings(tc.AdditionalContext, scriptAdditionalContexts(out)...)
		}
	}
	return ""
}

// runPostToolScripts 并发执行 PostToolUse 脚本并按配置顺序合并结果：
// 输出替换以后配置的脚本为准；附加上下文、反馈按配置顺序累积。
func runPostToolScripts(log *slog.Logger, ctx context.Context, provider ScriptHookProvider, payload scriptHookInput, original string) PostToolUseResult {
	configs := matchingScripts(log, provider(), payload)
	if len(configs) == 0 {
		return PostToolUseResult{}
	}
	results := make([]PostToolUseResult, len(configs))
	var wg sync.WaitGroup
	for i, cfg := range configs {
		i, cfg := i, cfg
		wg.Add(1)
		safego.Go("hooks.post-script", func() {
			defer wg.Done()
			if ctx.Err() != nil {
				return
			}
			runRes := executeScriptHook(ctx, cfg, payload)
			results[i] = evaluatePostToolResult(log, cfg, runRes)
		})
	}
	wg.Wait()
	var merged PostToolUseResult
	current := original
	for _, r := range results {
		if r.OutputUpdated {
			current = r.Output
			merged.Output = current
			merged.OutputUpdated = true
		}
		merged.AdditionalContext = appendNonEmptyStrings(merged.AdditionalContext, r.AdditionalContext...)
		merged.Feedback = appendNonEmptyStrings(merged.Feedback, r.Feedback...)
	}
	return merged
}

// evaluatePostToolResult 解析一次 PostToolUse 脚本结果。
// 工具已经执行完，因此失败不会阻止工具：退出码 2 与反馈文本作为模型反馈附加在结果旁；
// 默认 fail-closed 时脚本失败也转成反馈告警，onFailure=allow 时仅告警。
func evaluatePostToolResult(log *slog.Logger, cfg ScriptHookConfig, res scriptRunResult) PostToolUseResult {
	if res.err != nil {
		if res.cancelled {
			return PostToolUseResult{}
		}
		reason, _ := evaluateScriptResult(log, cfg, res)
		if reason == "" {
			return PostToolUseResult{}
		}
		log.Warn("hook: post script failed",
			"command", cfg.Command,
			"reason", textutil.TruncateStr(textutil.RedactSecrets(reason), 200))
		return PostToolUseResult{Feedback: []string{"hook script failed: " + reason}}
	}
	trimmed := strings.TrimSpace(res.stdout)
	if trimmed == "" {
		return PostToolUseResult{}
	}
	if !strings.HasPrefix(trimmed, "{") {
		return PostToolUseResult{Feedback: []string{trimmed}}
	}
	var out ScriptHookOutput
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return PostToolUseResult{Feedback: []string{trimmed}}
	}
	var r PostToolUseResult
	if updated, ok := scriptUpdatedToolOutput(&out); ok {
		r.Output = updated
		r.OutputUpdated = true
	}
	if reason := scriptOutputBlockReason(out); reason != "" {
		r.Feedback = appendNonEmptyStrings(r.Feedback, reason)
	}
	r.AdditionalContext = appendNonEmptyStrings(r.AdditionalContext, scriptAdditionalContexts(&out)...)
	return r
}

// runSessionStartScripts 执行 SessionStart 脚本并收集注入上下文：
// 退出码 0 的普通文本 stdout 与 JSON additionalContext 都作为上下文，失败只告警不阻塞会话。
func runSessionStartScripts(log *slog.Logger, ctx context.Context, provider ScriptHookProvider, payload scriptHookInput) []string {
	var contexts []string
	for _, cfg := range matchingScripts(log, provider(), payload) {
		res := executeScriptHook(ctx, cfg, payload)
		if res.err != nil {
			detail := strings.TrimSpace(res.stderr)
			if detail == "" {
				detail = strings.TrimSpace(res.stdout)
			}
			log.Warn("hook: session start script failed",
				"command", cfg.Command,
				"error", res.err,
				"detail", textutil.TruncateStr(textutil.RedactSecrets(detail), 200))
			continue
		}
		trimmed := strings.TrimSpace(res.stdout)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "{") {
			var out ScriptHookOutput
			if err := json.Unmarshal([]byte(trimmed), &out); err == nil {
				contexts = appendNonEmptyStrings(contexts, scriptAdditionalContexts(&out)...)
				continue
			}
		}
		contexts = appendNonEmptyStrings(contexts, trimmed)
	}
	return contexts
}

// runPreCompactScripts 在压缩前执行脚本：退出码 2/decision=block 阻止压缩；
// 退出码 0 的普通文本 stdout 或 JSON additionalContext 作为摘要附加指示。
func runPreCompactScripts(log *slog.Logger, ctx context.Context, provider ScriptHookProvider, payload scriptHookInput) PreCompactResult {
	var instructions []string
	for _, cfg := range matchingScripts(log, provider(), payload) {
		res := executeScriptHook(ctx, cfg, payload)
		if res.err != nil {
			reason, _ := evaluateScriptResult(log, cfg, res)
			if reason == "" {
				continue
			}
			log.Warn("hook: pre compact script blocked",
				"command", cfg.Command,
				"reason", textutil.TruncateStr(textutil.RedactSecrets(reason), 200))
			return PreCompactResult{BlockReason: reason}
		}
		trimmed := strings.TrimSpace(res.stdout)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "{") {
			var out ScriptHookOutput
			if err := json.Unmarshal([]byte(trimmed), &out); err == nil {
				if reason := scriptPreCompactBlockReason(out); reason != "" {
					log.Warn("hook: pre compact script blocked",
						"command", cfg.Command,
						"reason", textutil.TruncateStr(textutil.RedactSecrets(reason), 200))
					return PreCompactResult{BlockReason: reason}
				}
				instructions = appendNonEmptyStrings(instructions, scriptAdditionalContexts(&out)...)
				continue
			}
		}
		instructions = appendNonEmptyStrings(instructions, trimmed)
	}
	return PreCompactResult{Instructions: strings.Join(instructions, "\n\n")}
}

// runFeedbackScripts 执行 Stop / SubagentStop 脚本并汇总要求继续的反馈：
// 非零/block 的 reason 与 hookSpecificOutput.additionalContext 都送往模型。
func runFeedbackScripts(log *slog.Logger, ctx context.Context, provider ScriptHookProvider, payload scriptHookInput) string {
	var feedback []string
	for _, cfg := range matchingScripts(log, provider(), payload) {
		res := executeScriptHook(ctx, cfg, payload)
		reason, out := evaluateScriptResult(log, cfg, res)
		if reason != "" {
			log.Warn("hook: script requested continuation",
				"event", payload.Event,
				"command", cfg.Command,
				"reason", textutil.TruncateStr(textutil.RedactSecrets(reason), 200))
			feedback = appendNonEmptyStrings(feedback, reason)
		}
		if out != nil {
			feedback = appendNonEmptyStrings(feedback, scriptAdditionalContexts(out)...)
		}
	}
	return strings.Join(feedback, "\n\n")
}

// runObserverScripts 并发执行通知型脚本并等待全部完成（失败只记录告警）。
func runObserverScripts(log *slog.Logger, ctx context.Context, provider ScriptHookProvider, payload scriptHookInput) {
	configs := matchingScripts(log, provider(), payload)
	if len(configs) == 0 {
		return
	}
	var wg sync.WaitGroup
	for _, cfg := range configs {
		cfg := cfg
		wg.Add(1)
		safego.Go("hooks.observer-script", func() {
			defer wg.Done()
			if ctx.Err() != nil {
				return
			}
			res := executeScriptHook(ctx, cfg, payload)
			if res.err == nil {
				return
			}
			detail := strings.TrimSpace(res.stderr)
			if detail == "" {
				detail = strings.TrimSpace(res.stdout)
			}
			log.Warn("hook: observer script failed",
				"event", payload.Event,
				"command", cfg.Command,
				"error", res.err,
				"detail", textutil.TruncateStr(textutil.RedactSecrets(detail), 200))
		})
	}
	wg.Wait()
}

// matchingScripts 过滤出适用于当前载荷的脚本配置（保持配置顺序）：
// 事件一致且 matcher 命中工具名；matcher 仅用于工具事件，用户输入事件忽略。
func matchingScripts(log *slog.Logger, all []ScriptHookConfig, payload scriptHookInput) []ScriptHookConfig {
	var out []ScriptHookConfig
	for _, cfg := range all {
		cfg = normalizeScriptHookRuntime(cfg)
		if cfg.Event != payload.Event {
			continue
		}
		if !scriptMatcherAllows(log, cfg.Matcher, payload) {
			continue
		}
		out = append(out, cfg)
	}
	return out
}

// scriptMatcherAllows 按事件对应的目标字段匹配 matcher 正则：
// 工具事件匹配工具名，SessionStart 匹配 source，SessionEnd 匹配 reason，
// PreCompact 匹配 trigger，SubagentStop 匹配 agent_type；空或 "*" 匹配全部。
// 运行时遇到非法正则时按匹配处理（宁可多执行校验脚本，也不静默跳过）。
func scriptMatcherAllows(log *slog.Logger, pattern string, payload scriptHookInput) bool {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" || pattern == "*" {
		return true
	}
	var target string
	switch payload.Event {
	case ScriptEventPreToolUse, ScriptEventPostToolUse:
		target = payload.Tool
	case ScriptEventSessionStart:
		target = payload.Source
	case ScriptEventSessionEnd:
		target = payload.Reason
	case ScriptEventPreCompact:
		target = payload.Trigger
	case ScriptEventSubagentStop:
		target = payload.AgentType
	default:
		// UserPromptSubmit / Stop 没有可匹配字段：沿用旧语义忽略 matcher。
		return true
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		log.Warn("hook: invalid matcher treated as match-all", "matcher", pattern, "error", err)
		return true
	}
	return re.MatchString(target)
}
