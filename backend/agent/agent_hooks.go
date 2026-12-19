package agent

import (
	"context"
	"log/slog"
	"strings"

	"desktop-agent/backend/hooks"
	"desktop-agent/backend/textutil"
)

// maxSubagentStopNags 是 SubagentStop hook 要求子代理继续的次数上限，避免脚本异常导致死循环。
const maxSubagentStopNags = 3

// triggerSessionStart 触发 SessionStart 并缓存附加上下文，下一请求起注入模型。
func (a *Agent) triggerSessionStart(source string) {
	if a.hooks == nil {
		return
	}
	a.cfgMu.Lock()
	model := a.model
	a.cfgMu.Unlock()
	contexts := a.hooks.TriggerSessionStart(hooks.SessionStartEvent{
		Source:    source,
		Cwd:       a.currentWorkDir(),
		Model:     model,
		SessionID: a.currentSessionID(),
	})
	if len(contexts) == 0 {
		return
	}
	a.mu.Lock()
	a.sessionContexts = appendUniqueStrings(a.sessionContexts, contexts...)
	a.mu.Unlock()
}

// triggerSessionEnd 触发 SessionEnd（仅副作用，不影响会话切换/退出）。
func (a *Agent) triggerSessionEnd(reason string) {
	if a.hooks == nil {
		return
	}
	a.hooks.TriggerSessionEnd(hooks.SessionEndEvent{
		Reason:    reason,
		SessionID: a.currentSessionID(),
	})
	a.mu.Lock()
	a.sessionContexts = nil
	a.mu.Unlock()
}

// EndSession 触发当前会话的 SessionEnd（System.Shutdown 等进程级收尾调用）。
func (a *Agent) EndSession(reason string) {
	a.triggerSessionEnd(reason)
}

// requestHookContexts 返回本轮请求需要注入模型的 hook 上下文字符串：
// 会话级 SessionStart 上下文 + 本回合 UserPromptSubmit/PreCompact 反馈。
func (a *Agent) requestHookContexts(st *turnState) []string {
	a.mu.RLock()
	contexts := append([]string(nil), a.sessionContexts...)
	a.mu.RUnlock()
	if st != nil {
		contexts = append(contexts, st.additionalContext...)
	}
	return contexts
}

// applyPostToolUseHooks 触发 PostToolUse 并合并输出替换、附加上下文与反馈。
// 工具已执行完：结果以 system-reminder 追加到输出末尾，成为模型可见的 tool result 内容。
func (a *Agent) applyPostToolUseHooks(tcc *hooks.ToolCallCtx, output string) string {
	if a.hooks == nil {
		return output
	}
	res := a.hooks.TriggerPostToolUseResult(tcc, output)
	if res.OutputUpdated {
		output = res.Output
	}
	var contexts []string
	if tcc != nil {
		contexts = append(contexts, tcc.AdditionalContext...)
	}
	contexts = append(contexts, res.Feedback...)
	contexts = append(contexts, res.AdditionalContext...)
	return hooks.AppendSystemReminders(output, contexts...)
}

// triggerPreCompact 触发 PreCompact；脚本可阻止压缩或提供摘要附加指示。
func (a *Agent) triggerPreCompact(trigger, customInstructions string) hooks.PreCompactResult {
	if a.hooks == nil {
		return hooks.PreCompactResult{}
	}
	return a.hooks.TriggerPreCompact(hooks.PreCompactEvent{
		Trigger:            trigger,
		CustomInstructions: customInstructions,
		SessionID:          a.currentSessionID(),
		Ctx:                a.auxCtx(),
	})
}

// onPreCompactBlocked 记录 PreCompact 阻止原因；自动压缩路径还会把原因反馈给模型。
func (a *Agent) onPreCompactBlocked(st *turnState, trigger, reason string) {
	slog.Warn("hook: PreCompact blocked compaction",
		"trigger", trigger,
		"reason", textutil.TruncateStr(textutil.RedactSecrets(reason), 200))
	if st == nil {
		return
	}
	sameBlock := st.preCompactBlock == reason
	st.preCompactBlock = reason
	if !sameBlock {
		a.turnNotices = append(a.turnNotices, "PreCompact hook 阻止了上下文压缩")
	}
	if trigger != "manual" {
		st.additionalContext = appendUniqueStrings(st.additionalContext,
			"Context compaction was blocked by PreCompact hook: "+reason)
	}
}

// triggerSubagentStop 触发 SubagentStop，非空返回值要求子代理带反馈继续。
func (a *Agent) triggerSubagentStop(ctx context.Context, agentID, agentType, lastMessage string, stopHookActive bool) string {
	if a.hooks == nil {
		return ""
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return a.hooks.TriggerSubagentStop(hooks.SubagentStopEvent{
		AgentID:              agentID,
		AgentType:            agentType,
		LastAssistantMessage: lastMessage,
		StopHookActive:       stopHookActive,
		SessionID:            a.currentSessionID(),
		Ctx:                  ctx,
	})
}

// appendUniqueStrings 追加去空白后非空的字符串并去重，保持顺序。
func appendUniqueStrings(dst []string, values ...string) []string {
	for _, v := range values {
		if strings.TrimSpace(v) == "" {
			continue
		}
		exists := false
		for _, existing := range dst {
			if existing == v {
				exists = true
				break
			}
		}
		if !exists {
			dst = append(dst, v)
		}
	}
	return dst
}
