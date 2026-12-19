package hooks

// 用户可配置脚本 hook：从配置读取外部命令，在固定事件点同步执行。
// 内置安全 hook（权限审批、硬拒绝、敏感词拦截）始终先于脚本运行且不可被脚本绕过；
// 脚本只作为追加层：阻塞事件返回非空原因时短路，观察事件只记录结果。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"desktop-agent/backend/safeenv"
	"desktop-agent/backend/safego"
	"desktop-agent/backend/textutil"
	"desktop-agent/backend/workspace"
)

// 脚本 hook 支持的事件名（与 HookSystem 的 Trigger 事件一一对应）。
const (
	ScriptEventUserPromptSubmit = "UserPromptSubmit"
	ScriptEventPreToolUse       = "PreToolUse"
	ScriptEventPostToolUse      = "PostToolUse"
	ScriptEventStop             = "Stop"
	ScriptEventSessionStart     = "SessionStart"
	ScriptEventSessionEnd       = "SessionEnd"
	ScriptEventPreCompact       = "PreCompact"
	ScriptEventSubagentStop     = "SubagentStop"
)

// 脚本失败处理策略：默认 fail-closed，可配置 allow 对齐主流默认 fail-open。
const (
	ScriptFailureBlock = "block"
	ScriptFailureAllow = "allow"
)

// 脚本超时边界：未配置/非法时取默认值，过大值收敛到上限，避免卡死回合。
const (
	DefaultScriptTimeoutSeconds = 10
	MaxScriptTimeoutSeconds     = 300
)

// 脚本输入输出缓冲上限：外部脚本不可信任，避免无限输出占满内存。
const (
	maxScriptCaptureBytes = 64 << 10 // 单路输出最多保留尾部 64KB
	maxScriptOutputBytes  = 1 << 20  // 传给 PostToolUse 脚本的 output 上限 1MB
)

// ScriptHookConfig 是一条用户脚本 hook 配置（持久化于 config.json 的 hooks 段）。
// 默认直接经 exec 启动（不经过 shell）；Shell=true 时按主流产品习惯交给系统 shell 执行。
type ScriptHookConfig struct {
	Event          string   `json:"event"`                    // UserPromptSubmit / PreToolUse / PostToolUse / Stop / SessionStart / SessionEnd / PreCompact / SubagentStop
	Command        string   `json:"command"`                  // 可执行文件路径或命令；Shell=true 时为 shell 命令字符串
	Args           []string `json:"args,omitempty"`           // 传给可执行文件的参数（Shell=true 时追加到命令后）
	Matcher        string   `json:"matcher,omitempty"`        // 工具事件的正则过滤（匹配 tool 名称；空或 * 匹配全部）
	Shell          bool     `json:"shell,omitempty"`          // 是否经系统 shell 执行 command
	OnFailure      string   `json:"onFailure,omitempty"`      // 失败策略：block（默认，fail-closed）/ allow（fail-open；退出码 2 仍拦截）
	TimeoutSeconds int      `json:"timeoutSeconds,omitempty"` // 超时秒数（留空/<=0 默认 10，最大 300）
}

// NormalizeScriptFailurePolicy 规范化失败策略；空值取默认 block，未知值返回空串。
func NormalizeScriptFailurePolicy(policy string) string {
	switch strings.ToLower(strings.TrimSpace(policy)) {
	case "", ScriptFailureBlock:
		return ScriptFailureBlock
	case ScriptFailureAllow:
		return ScriptFailureAllow
	default:
		return ""
	}
}

// ScriptHookOutput 是脚本 stdout 可选返回的 JSON 决策结构，
// 兼容常见 agent hooks 约定（decision=block/approve、hookSpecificOutput.permissionDecision 等）。
type ScriptHookOutput struct {
	Decision             string                 `json:"decision,omitempty"`
	Reason               string                 `json:"reason,omitempty"`
	Continue             *bool                  `json:"continue,omitempty"`
	StopReason           string                 `json:"stopReason,omitempty"`
	UpdatedInput         map[string]any         `json:"updatedInput,omitempty"`
	AdditionalContext    string                 `json:"additionalContext,omitempty"`
	UpdatedToolOutput    any                    `json:"updatedToolOutput,omitempty"`
	UpdatedOutput        any                    `json:"updatedOutput,omitempty"`
	UpdatedMCPToolOutput any                    `json:"updatedMCPToolOutput,omitempty"`
	HookSpecificOutput   *ScriptHookSpecificOut `json:"hookSpecificOutput,omitempty"`
}

// ScriptHookSpecificOut 是 hookSpecificOutput 字段的结构化决策。
type ScriptHookSpecificOut struct {
	HookEventName            string         `json:"hookEventName,omitempty"`
	PermissionDecision       string         `json:"permissionDecision,omitempty"`
	PermissionDecisionReason string         `json:"permissionDecisionReason,omitempty"`
	AdditionalContext        string         `json:"additionalContext,omitempty"`
	UpdatedInput             map[string]any `json:"updatedInput,omitempty"`
	UpdatedToolOutput        any            `json:"updatedToolOutput,omitempty"`
	UpdatedOutput            any            `json:"updatedOutput,omitempty"`
	UpdatedMCPToolOutput     any            `json:"updatedMCPToolOutput,omitempty"`
}

// NormalizeScriptEvent 把事件名规范为约定大小写；未知事件返回空串。
// 容忍大小写、连字符和下划线差异（例如 pre_tool_use / PreToolUse）。
func NormalizeScriptEvent(event string) string {
	key := strings.ToLower(strings.TrimSpace(event))
	key = strings.NewReplacer("_", "", "-", "").Replace(key)
	switch key {
	case "userpromptsubmit":
		return ScriptEventUserPromptSubmit
	case "pretooluse":
		return ScriptEventPreToolUse
	case "posttooluse":
		return ScriptEventPostToolUse
	case "stop":
		return ScriptEventStop
	case "sessionstart":
		return ScriptEventSessionStart
	case "sessionend":
		return ScriptEventSessionEnd
	case "precompact":
		return ScriptEventPreCompact
	case "subagentstop":
		return ScriptEventSubagentStop
	default:
		return ""
	}
}

// ScriptHookProvider 返回当前生效的脚本 hook 配置快照（调用方可在保存配置后热更新）。
type ScriptHookProvider func() []ScriptHookConfig

// scriptHookInput 是传给脚本 stdin 的 JSON 载荷。
// 同时输出本项目字段与主流产品的常用字段别名（hook_event_name / tool_name / tool_input / tool_use_id / tool_response）。
type scriptHookInput struct {
	Event                string         `json:"event"`
	HookEventName        string         `json:"hook_event_name,omitempty"`
	SessionID            string         `json:"session_id,omitempty"`
	Prompt               string         `json:"prompt,omitempty"`
	Tool                 string         `json:"tool,omitempty"`
	ToolName             string         `json:"tool_name,omitempty"`
	ToolCallID           string         `json:"toolCallId,omitempty"`
	ToolUseID            string         `json:"tool_use_id,omitempty"`
	Input                map[string]any `json:"input,omitempty"`
	ToolInput            map[string]any `json:"tool_input,omitempty"`
	Cwd                  string         `json:"cwd,omitempty"`
	Output               string         `json:"output,omitempty"`
	ToolResponse         string         `json:"tool_response,omitempty"`
	OutputTruncated      bool           `json:"outputTruncated,omitempty"`
	LastAssistantMessage string         `json:"last_assistant_message,omitempty"`
	Source               string         `json:"source,omitempty"`
	Reason               string         `json:"reason,omitempty"`
	Model                string         `json:"model,omitempty"`
	Trigger              string         `json:"trigger,omitempty"`
	CustomInstructions   string         `json:"custom_instructions,omitempty"`
	AgentID              string         `json:"agent_id,omitempty"`
	AgentType            string         `json:"agent_type,omitempty"`
	StopHookActive       bool           `json:"stop_hook_active,omitempty"`
}

// scriptHookPayload 补齐公共字段与主流别名。
func scriptHookPayload(h *HookSystem, event string) scriptHookInput {
	return scriptHookInput{
		Event:         event,
		HookEventName: event,
		SessionID:     h.CurrentSessionID(),
	}
}

// scriptToolPayload 填充一次工具调用的公共字段（同时保留新旧字段名）。
func scriptToolPayload(base scriptHookInput, tc *ToolCallCtx, cwd string) scriptHookInput {
	base.Tool = tc.Name
	base.ToolName = tc.Name
	base.ToolCallID = tc.ID
	base.ToolUseID = tc.ID
	base.Input = tc.Input
	base.ToolInput = tc.Input
	base.Cwd = cwd
	return base
}

// RegisterScriptHooks 为 HookSystem 注册八类用户脚本 hook 适配器。
// 适配器已追加在列表末尾，因此内置 hook 先执行；provider 每次触发实时读取，
// 配置保存后无需重建 HookSystem 即可生效。
// validators 用于 PreToolUse updatedInput 改写后的内置权限/硬拒绝复检；
// 未提供 validator 时 updatedInput 会被拒绝，避免绕过已执行的内置检查。
func RegisterScriptHooks(h *HookSystem, provider ScriptHookProvider, ws workspace.Provider, validators ...PreToolUseHook) {
	if h == nil || provider == nil {
		return
	}
	var validate PreToolUseHook
	if len(validators) > 0 {
		validate = validators[0]
	}
	h.RegisterUserPromptSubmitResult(func(prompt string) UserPromptSubmitResult {
		payload := scriptHookPayload(h, ScriptEventUserPromptSubmit)
		payload.Prompt = prompt
		payload.Cwd = scriptWorkspaceDir(ws)
		return runUserPromptScripts(context.Background(), provider, payload)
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
		return runPreToolScripts(ctx, provider, payload, tc, validate)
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
		return runPostToolScripts(ctx, provider, payload, output)
	})
	h.RegisterStopWithState(func(lastAssistantMessage string, stopHookActive bool) string {
		payload := scriptHookPayload(h, ScriptEventStop)
		payload.Cwd = scriptWorkspaceDir(ws)
		payload.LastAssistantMessage = lastAssistantMessage
		payload.StopHookActive = stopHookActive
		return runFeedbackScripts(context.Background(), provider, payload)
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
		return strings.Join(runSessionStartScripts(context.Background(), provider, payload), "\n\n")
	})
	h.RegisterSessionEnd(func(ev SessionEndEvent) {
		payload := scriptHookPayload(h, ScriptEventSessionEnd)
		payload.SessionID = firstNonEmpty(ev.SessionID, payload.SessionID)
		payload.Cwd = scriptWorkspaceDir(ws)
		payload.Reason = ev.Reason
		runObserverScripts(context.Background(), provider, payload)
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
		return runPreCompactScripts(ctx, provider, payload)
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
		return runFeedbackScripts(ctx, provider, payload)
	})
}

// runUserPromptScripts 执行用户输入事件脚本，返回拦截原因或附加的上下文。
func runUserPromptScripts(ctx context.Context, provider ScriptHookProvider, payload scriptHookInput) UserPromptSubmitResult {
	var res UserPromptSubmitResult
	for _, cfg := range matchingScripts(provider(), payload) {
		runRes := executeScriptHook(ctx, cfg, payload)
		reason, out := evaluateScriptResult(cfg, runRes)
		if reason != "" {
			slog.Warn("hook: script blocked",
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
func runBlockingScripts(ctx context.Context, provider ScriptHookProvider, payload scriptHookInput) string {
	for _, cfg := range matchingScripts(provider(), payload) {
		res := executeScriptHook(ctx, cfg, payload)
		reason, _ := evaluateScriptResult(cfg, res)
		if reason != "" {
			slog.Warn("hook: script blocked",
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
func runPreToolScripts(ctx context.Context, provider ScriptHookProvider, payload scriptHookInput, tc *ToolCallCtx, validate PreToolUseHook) string {
	for _, cfg := range matchingScripts(provider(), payload) {
		res := executeScriptHook(ctx, cfg, payload)
		reason, out := evaluateScriptResult(cfg, res)
		if reason != "" {
			slog.Warn("hook: script blocked",
				"event", payload.Event,
				"command", cfg.Command,
				"reason", textutil.TruncateStr(textutil.RedactSecrets(reason), 200))
			return reason
		}
		if out != nil && tc != nil {
			if updated := scriptUpdatedInput(out); updated != nil {
				if validate == nil {
					reason := "hook updatedInput rejected: no input validator configured"
					slog.Warn("hook: script updatedInput rejected",
						"event", payload.Event, "command", cfg.Command, "reason", reason)
					return reason
				}
				candidate := *tc
				candidate.Input = updated
				candidate.InputUpdated = false
				candidate.OutsideApproved = false
				if blocked := validate(&candidate); blocked != "" {
					slog.Warn("hook: script updatedInput rejected by builtin check",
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
func runPostToolScripts(ctx context.Context, provider ScriptHookProvider, payload scriptHookInput, original string) PostToolUseResult {
	configs := matchingScripts(provider(), payload)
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
			results[i] = evaluatePostToolResult(cfg, runRes)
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
func evaluatePostToolResult(cfg ScriptHookConfig, res scriptRunResult) PostToolUseResult {
	if res.err != nil {
		if res.cancelled {
			return PostToolUseResult{}
		}
		reason, _ := evaluateScriptResult(cfg, res)
		if reason == "" {
			return PostToolUseResult{}
		}
		slog.Warn("hook: post script failed",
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
func runSessionStartScripts(ctx context.Context, provider ScriptHookProvider, payload scriptHookInput) []string {
	var contexts []string
	for _, cfg := range matchingScripts(provider(), payload) {
		res := executeScriptHook(ctx, cfg, payload)
		if res.err != nil {
			detail := strings.TrimSpace(res.stderr)
			if detail == "" {
				detail = strings.TrimSpace(res.stdout)
			}
			slog.Warn("hook: session start script failed",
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
func runPreCompactScripts(ctx context.Context, provider ScriptHookProvider, payload scriptHookInput) PreCompactResult {
	var instructions []string
	for _, cfg := range matchingScripts(provider(), payload) {
		res := executeScriptHook(ctx, cfg, payload)
		if res.err != nil {
			reason, _ := evaluateScriptResult(cfg, res)
			if reason == "" {
				continue
			}
			slog.Warn("hook: pre compact script blocked",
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
					slog.Warn("hook: pre compact script blocked",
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
func runFeedbackScripts(ctx context.Context, provider ScriptHookProvider, payload scriptHookInput) string {
	var feedback []string
	for _, cfg := range matchingScripts(provider(), payload) {
		res := executeScriptHook(ctx, cfg, payload)
		reason, out := evaluateScriptResult(cfg, res)
		if reason != "" {
			slog.Warn("hook: script requested continuation",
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
func runObserverScripts(ctx context.Context, provider ScriptHookProvider, payload scriptHookInput) {
	configs := matchingScripts(provider(), payload)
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
			slog.Warn("hook: observer script failed",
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
func matchingScripts(all []ScriptHookConfig, payload scriptHookInput) []ScriptHookConfig {
	var out []ScriptHookConfig
	for _, cfg := range all {
		cfg = normalizeScriptHookRuntime(cfg)
		if cfg.Event != payload.Event {
			continue
		}
		if !scriptMatcherAllows(cfg.Matcher, payload) {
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
func scriptMatcherAllows(pattern string, payload scriptHookInput) bool {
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
		slog.Warn("hook: invalid matcher treated as match-all", "matcher", pattern, "error", err)
		return true
	}
	return re.MatchString(target)
}

// normalizeScriptHookRuntime 兜底规范化运行时拿到的手工构造配置。
func normalizeScriptHookRuntime(cfg ScriptHookConfig) ScriptHookConfig {
	cfg.Event = NormalizeScriptEvent(cfg.Event)
	cfg.Command = strings.TrimSpace(cfg.Command)
	cfg.Matcher = strings.TrimSpace(cfg.Matcher)
	cfg.OnFailure = NormalizeScriptFailurePolicy(cfg.OnFailure)
	cfg.Args = append([]string(nil), cfg.Args...)
	if cfg.TimeoutSeconds <= 0 {
		cfg.TimeoutSeconds = DefaultScriptTimeoutSeconds
	}
	if cfg.TimeoutSeconds > MaxScriptTimeoutSeconds {
		cfg.TimeoutSeconds = MaxScriptTimeoutSeconds
	}
	return cfg
}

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
func evaluateScriptResult(cfg ScriptHookConfig, res scriptRunResult) (string, *ScriptHookOutput) {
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
			slog.Warn("hook: script failed (allowed by onFailure=allow)",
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

// executeScriptHook 同步执行单个脚本：stdin 传 JSON 载荷，捕获受限的 stdout/stderr。
func executeScriptHook(parent context.Context, cfg ScriptHookConfig, payload scriptHookInput) scriptRunResult {
	if parent == nil {
		parent = context.Background()
	}
	payload.Event = cfg.Event
	payload.HookEventName = cfg.Event
	input, err := json.Marshal(payload)
	if err != nil {
		return scriptRunResult{err: fmt.Errorf("marshal hook input: %w", err)}
	}
	ctx, cancel := context.WithTimeout(parent, time.Duration(cfg.TimeoutSeconds)*time.Second)
	defer cancel()

	cmd := buildScriptCommand(ctx, cfg)
	if payload.Cwd != "" {
		cmd.Dir = payload.Cwd
	}
	env, _ := safeenv.Filter(os.Environ())
	cmd.Env = setEnv(env, "DESKTOP_AGENT_HOOK_EVENT", payload.Event)
	cmd.Stdin = bytes.NewReader(input)
	stdout := newScriptBuffer(maxScriptCaptureBytes)
	stderr := newScriptBuffer(maxScriptCaptureBytes)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	// 超时/取消后若孙进程仍持有管道，WaitDelay 兜底释放，避免 Wait 永久阻塞。
	cmd.WaitDelay = time.Second

	runErr := cmd.Run()
	res := scriptRunResult{
		stdout: strings.ToValidUTF8(stdout.String(), "\uFFFD"),
		stderr: strings.ToValidUTF8(stderr.String(), "\uFFFD"),
		err:    runErr,
	}
	if runErr != nil {
		switch {
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			res.timedOut = true
		case ctx.Err() != nil:
			res.cancelled = true
		}
	}
	return res
}

// buildScriptCommand 构造要执行的命令：默认直接 exec；Shell=true 时经系统 shell 执行。
func buildScriptCommand(ctx context.Context, cfg ScriptHookConfig) *exec.Cmd {
	if !cfg.Shell {
		return exec.CommandContext(ctx, cfg.Command, cfg.Args...)
	}
	line := cfg.Command
	for _, arg := range cfg.Args {
		line += " " + shellQuoteArg(arg)
	}
	if runtime.GOOS == "windows" {
		return exec.CommandContext(ctx, "cmd.exe", "/C", line)
	}
	return exec.CommandContext(ctx, "sh", "-c", line)
}

// shellQuoteArg 为 shell 模式下的 args 加引号，避免参数中的空格/元字符被二次解析。
func shellQuoteArg(arg string) string {
	if runtime.GOOS == "windows" {
		return `"` + strings.ReplaceAll(arg, `"`, `\"`) + `"`
	}
	return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
}

// firstNonEmpty 返回第一个去空白后非空的字符串（保留原文）。
func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// clipScriptOutput 限制传给脚本的工具输出大小，保留完整 UTF-8 边界。
func clipScriptOutput(output string) (string, bool) {
	if len(output) <= maxScriptOutputBytes {
		return output, false
	}
	clipped := textutil.TruncateBytesUTF8([]byte(output), maxScriptOutputBytes)
	return string(clipped) + "\n[output truncated]", true
}

// scriptWorkspaceDir 返回当前工作区目录（未注入 Provider 时回退进程 cwd）。
func scriptWorkspaceDir(ws workspace.Provider) string {
	if ws != nil {
		if dir := ws.Current(); dir != "" {
			return dir
		}
	}
	dir, _ := os.Getwd()
	return dir
}

// scriptCallDir 返回本次工具调用的工作目录：优先 ToolCallCtx.Cwd，否则当前工作区。
func scriptCallDir(ws workspace.Provider, tc *ToolCallCtx) string {
	if tc != nil && tc.Cwd != "" {
		return tc.Cwd
	}
	return scriptWorkspaceDir(ws)
}

// setEnv 覆盖单个环境变量，避免重复键在不同平台上的取值差异。
func setEnv(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			continue
		}
		out = append(out, entry)
	}
	return append(out, prefix+value)
}

// scriptBuffer 是保留末尾 max 字节的有界输出缓冲。
type scriptBuffer struct {
	buf []byte
	max int
}

func newScriptBuffer(max int) *scriptBuffer {
	return &scriptBuffer{max: max}
}

func (b *scriptBuffer) Write(p []byte) (int, error) {
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.max {
		tail := b.buf[len(b.buf)-b.max:]
		for len(tail) > 0 && !utf8.RuneStart(tail[0]) {
			tail = tail[1:]
		}
		b.buf = append(b.buf[:0], tail...)
	}
	return len(p), nil
}

func (b *scriptBuffer) String() string { return string(b.buf) }
