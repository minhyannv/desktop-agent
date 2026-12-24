package hooks

import (
	"context"
	"log/slog"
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
		return runPreToolScripts(log, contextOrBackground(tc.Ctx), provider, payload, tc, validate)
	})
	h.RegisterPostToolUseResult(func(tc *ToolCallCtx, output string) PostToolUseResult {
		if tc == nil {
			return PostToolUseResult{}
		}
		ctx := contextOrBackground(tc.Ctx)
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
	h.RegisterStop(func(ctx context.Context, lastAssistantMessage string, stopHookActive bool) string {
		payload := scriptHookPayload(h, ScriptEventStop)
		payload.Cwd = scriptWorkspaceDir(ws)
		payload.LastAssistantMessage = lastAssistantMessage
		payload.StopHookActive = stopHookActive
		return runFeedbackScripts(log, contextOrBackground(ctx), provider, payload)
	})
	h.RegisterSessionStart(func(ev SessionStartEvent) string {
		payload := scriptHookPayload(h, ScriptEventSessionStart)
		payload.SessionID = firstNonEmpty(ev.SessionID, payload.SessionID)
		payload.Cwd = firstNonEmpty(ev.Cwd, scriptWorkspaceDir(ws))
		payload.Source = ev.Source
		payload.Model = ev.Model
		return strings.Join(runSessionStartScripts(log, contextOrBackground(ev.Ctx), provider, payload), "\n\n")
	})
	h.RegisterSessionEnd(func(ev SessionEndEvent) {
		payload := scriptHookPayload(h, ScriptEventSessionEnd)
		payload.SessionID = firstNonEmpty(ev.SessionID, payload.SessionID)
		payload.Cwd = scriptWorkspaceDir(ws)
		payload.Reason = ev.Reason
		runObserverScripts(log, contextOrBackground(ev.Ctx), provider, payload)
	})
	h.RegisterPreCompact(func(ev PreCompactEvent) PreCompactResult {
		payload := scriptHookPayload(h, ScriptEventPreCompact)
		payload.SessionID = firstNonEmpty(ev.SessionID, payload.SessionID)
		payload.Cwd = scriptWorkspaceDir(ws)
		payload.Trigger = ev.Trigger
		payload.CustomInstructions = ev.CustomInstructions
		return runPreCompactScripts(log, contextOrBackground(ev.Ctx), provider, payload)
	})
	h.RegisterSubagentStop(func(ev SubagentStopEvent) string {
		payload := scriptHookPayload(h, ScriptEventSubagentStop)
		payload.SessionID = firstNonEmpty(ev.SessionID, payload.SessionID)
		payload.Cwd = scriptWorkspaceDir(ws)
		payload.AgentID = ev.AgentID
		payload.AgentType = ev.AgentType
		payload.LastAssistantMessage = ev.LastAssistantMessage
		payload.StopHookActive = ev.StopHookActive
		return runFeedbackScripts(log, contextOrBackground(ev.Ctx), provider, payload)
	})
}

// contextOrBackground 把可为 nil 的事件 ctx 归一化为 Background。
func contextOrBackground(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// eachScript 按配置顺序执行匹配当前载荷的脚本；回调返回 true 时提前停止。
// 所有阻塞事件共用这一个迭代骨架，避免每个事件重复「匹配→执行→校验」样板。
func eachScript(log *slog.Logger, ctx context.Context, provider ScriptHookProvider, payload scriptHookInput,
	fn func(cfg ScriptHookConfig, res scriptRunResult) bool) {
	for _, cfg := range matchingScripts(log, provider(), payload) {
		if fn(cfg, executeScriptHook(ctx, cfg, payload)) {
			return
		}
	}
}

// warnScript 统一脚本告警日志：原因先截断再脱敏，各事件字段口径一致。
func warnScript(log *slog.Logger, msg, event string, cfg ScriptHookConfig, reason string) {
	log.Warn(msg, "event", event, "command", cfg.Command,
		"reason", textutil.TruncateStr(textutil.RedactSecrets(reason), 200))
}

// runUserPromptScripts 执行用户输入事件脚本，返回拦截原因或附加的上下文。
func runUserPromptScripts(log *slog.Logger, ctx context.Context, provider ScriptHookProvider, payload scriptHookInput) (res UserPromptSubmitResult) {
	eachScript(log, ctx, provider, payload, func(cfg ScriptHookConfig, runRes scriptRunResult) bool {
		reason, out := evaluateScriptResult(log, cfg, runRes)
		if reason != "" {
			warnScript(log, "hook: script blocked", payload.Event, cfg, reason)
			res.BlockReason = reason
			return true
		}
		if out != nil {
			res.AdditionalContext = appendNonEmptyStrings(res.AdditionalContext, scriptAdditionalContexts(out)...)
		}
		return false
	})
	return res
}

// runPreToolScripts 执行 PreToolUse 阻塞脚本：拦截即短路，放行时应用 updatedInput 改写工具参数。
// 改写后的输入必须先经 validate（生产路径为内置权限 hook）复检，通过后才生效。
func runPreToolScripts(log *slog.Logger, ctx context.Context, provider ScriptHookProvider, payload scriptHookInput, tc *ToolCallCtx, validate PreToolUseHook) string {
	var blocked string
	eachScript(log, ctx, provider, payload, func(cfg ScriptHookConfig, runRes scriptRunResult) bool {
		reason, out := evaluateScriptResult(log, cfg, runRes)
		if reason != "" {
			warnScript(log, "hook: script blocked", payload.Event, cfg, reason)
			blocked = reason
			return true
		}
		if out != nil && tc != nil {
			if updated := scriptUpdatedInput(out); updated != nil {
				if validate == nil {
					reason := "hook updatedInput rejected: no input validator configured"
					log.Warn("hook: script updatedInput rejected",
						"event", payload.Event, "command", cfg.Command, "reason", reason)
					blocked = reason
					return true
				}
				candidate := *tc
				candidate.Input = updated
				candidate.InputUpdated = false
				candidate.OutsideApproved = false
				if reason := validate(&candidate); reason != "" {
					log.Warn("hook: script updatedInput rejected by builtin check",
						"event", payload.Event,
						"command", cfg.Command,
						"reason", textutil.TruncateStr(textutil.RedactSecrets(reason), 200))
					blocked = reason
					return true
				}
				tc.Input = updated
				tc.OutsideApproved = candidate.OutsideApproved
				tc.InputUpdated = true
				payload.Input = updated
				payload.ToolInput = updated
			}
			tc.AdditionalContext = appendNonEmptyStrings(tc.AdditionalContext, scriptAdditionalContexts(out)...)
		}
		return false
	})
	return blocked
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
		wg.Add(1)
		safego.Go("hooks.post-script", func() {
			defer wg.Done()
			if ctx.Err() != nil {
				return
			}
			results[i] = evaluatePostToolResult(log, cfg, executeScriptHook(ctx, cfg, payload))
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
		warnScript(log, "hook: post script failed", ScriptEventPostToolUse, cfg, reason)
		return PostToolUseResult{Feedback: []string{"hook script failed: " + reason}}
	}
	if res.truncated {
		return PostToolUseResult{Feedback: []string{"hook script output truncated"}}
	}
	trimmed := strings.TrimSpace(res.stdout)
	if trimmed == "" {
		return PostToolUseResult{}
	}
	out, ok := parseScriptOutput(trimmed)
	if !ok {
		return PostToolUseResult{Feedback: []string{trimmed}}
	}
	var r PostToolUseResult
	if updated, ok := scriptUpdatedToolOutput(out); ok {
		r.Output = updated
		r.OutputUpdated = true
	}
	if reason := scriptOutputBlockReason(*out); reason != "" {
		r.Feedback = appendNonEmptyStrings(r.Feedback, reason)
	}
	r.AdditionalContext = appendNonEmptyStrings(r.AdditionalContext, scriptAdditionalContexts(out)...)
	return r
}

// runSessionStartScripts 执行 SessionStart 脚本并收集注入上下文：
// 退出码 0 的普通文本 stdout 与 JSON additionalContext 都作为上下文，失败只告警不阻塞会话。
func runSessionStartScripts(log *slog.Logger, ctx context.Context, provider ScriptHookProvider, payload scriptHookInput) []string {
	var contexts []string
	eachScript(log, ctx, provider, payload, func(cfg ScriptHookConfig, res scriptRunResult) bool {
		if ctx.Err() != nil || res.cancelled {
			return true
		}
		if res.err != nil {
			warnScript(log, "hook: session start script failed", payload.Event, cfg,
				firstNonEmpty(strings.TrimSpace(res.stderr), strings.TrimSpace(res.stdout), res.err.Error()))
			return false
		}
		trimmed := strings.TrimSpace(res.stdout)
		if trimmed == "" {
			return false
		}
		if out, ok := parseScriptOutput(trimmed); ok {
			contexts = appendNonEmptyStrings(contexts, scriptAdditionalContexts(out)...)
			return false
		}
		contexts = appendNonEmptyStrings(contexts, trimmed)
		return false
	})
	return contexts
}

// runPreCompactScripts 在压缩前执行脚本：退出码 2/decision=block 阻止压缩；
// 退出码 0 的普通文本 stdout 或 JSON additionalContext 作为摘要附加指示。
func runPreCompactScripts(log *slog.Logger, ctx context.Context, provider ScriptHookProvider, payload scriptHookInput) PreCompactResult {
	var instructions []string
	var blocked string
	eachScript(log, ctx, provider, payload, func(cfg ScriptHookConfig, res scriptRunResult) bool {
		if ctx.Err() != nil || res.cancelled {
			return true // 回合取消/退出：不把脚本中止误报为压缩被 hook 阻止
		}
		if res.err != nil {
			reason, _ := evaluateScriptResult(log, cfg, res)
			if reason == "" {
				return false
			}
			warnScript(log, "hook: pre compact script blocked", payload.Event, cfg, reason)
			blocked = reason
			return true
		}
		trimmed := strings.TrimSpace(res.stdout)
		if trimmed == "" {
			return false
		}
		if out, ok := parseScriptOutput(trimmed); ok {
			// PreCompact 忽略 continue 字段（对齐主流：丢弃 continue/systemMessage）。
			if reason := permissionBlockReason(*out); reason != "" {
				warnScript(log, "hook: pre compact script blocked", payload.Event, cfg, reason)
				blocked = reason
				return true
			}
			instructions = appendNonEmptyStrings(instructions, scriptAdditionalContexts(out)...)
			return false
		}
		instructions = appendNonEmptyStrings(instructions, trimmed)
		return false
	})
	if blocked != "" {
		return PreCompactResult{BlockReason: blocked}
	}
	return PreCompactResult{Instructions: strings.Join(instructions, "\n\n")}
}

// runFeedbackScripts 执行 Stop / SubagentStop 脚本并汇总要求继续的反馈：
// 非零/block 的 reason 与 hookSpecificOutput.additionalContext 都送往模型。
func runFeedbackScripts(log *slog.Logger, ctx context.Context, provider ScriptHookProvider, payload scriptHookInput) string {
	if ctx.Err() != nil {
		return ""
	}
	var feedback []string
	eachScript(log, ctx, provider, payload, func(cfg ScriptHookConfig, res scriptRunResult) bool {
		if ctx.Err() != nil || res.cancelled {
			return true // 取消：停止等待后续脚本，且不把取消转为继续反馈
		}
		reason, out := evaluateScriptResult(log, cfg, res)
		if reason != "" {
			warnScript(log, "hook: script requested continuation", payload.Event, cfg, reason)
			feedback = appendNonEmptyStrings(feedback, reason)
		}
		if out != nil {
			feedback = appendNonEmptyStrings(feedback, scriptAdditionalContexts(out)...)
		}
		return false
	})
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
		wg.Add(1)
		safego.Go("hooks.observer-script", func() {
			defer wg.Done()
			if ctx.Err() != nil {
				return
			}
			if res := executeScriptHook(ctx, cfg, payload); res.err != nil {
				warnScript(log, "hook: observer script failed", payload.Event, cfg,
					firstNonEmpty(strings.TrimSpace(res.stderr), strings.TrimSpace(res.stdout), res.err.Error()))
			}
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

// scriptMatcherAllows 按事件对应的目标字段匹配 matcher：
// 工具事件匹配工具名，SessionStart 匹配 source，SessionEnd 匹配 reason，
// PreCompact 匹配 trigger，SubagentStop 匹配 agent_type；空或 "*" 匹配全部。
// 纯工具名组成的逗号/竖线列表（如 "Edit, Write"）先把 Claude 别名映射为原生工具名再精确匹配；
// 含正则元字符的复杂 pattern 按 RE2 正则匹配（编译结果带容量上限缓存）。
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
		// UserPromptSubmit / Stop 没有可匹配字段：忽略 matcher。
		return true
	}
	if names, ok := simpleMatcherToolNames(pattern); ok {
		for _, name := range names {
			if name == target {
				return true
			}
		}
		return false
	}
	re, err := compileScriptMatcher(pattern)
	if err != nil {
		log.Warn("hook: invalid matcher treated as match-all", "matcher", pattern, "error", err)
		return true
	}
	return re.MatchString(target)
}
