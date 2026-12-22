package agent

import (
	"context"
	"strings"
	"time"

	"desktop-agent/backend/hooks"
	"desktop-agent/backend/textutil"
)

// sessionEndHookTimeout 是 SessionEnd 脚本的收尾预算：退出/切换会话收尾最多等这么久，
// 不让长超时脚本拖住关闭或会话切换。
const sessionEndHookTimeout = 5 * time.Second

// maxSubagentStopNags 是 SubagentStop hook 要求子代理继续的次数上限，避免脚本异常导致死循环。
const maxSubagentStopNags = 3

// triggerSessionStart 触发 SessionStart 并缓存附加上下文，下一请求起注入模型。
// 上下文按 source 分槽：同一来源每次覆盖旧值（compact 只保留最近一次压缩结果）；
// 本次无输出则清空该槽，避免过期提示残留。
func (a *Agent) triggerSessionStart(source string) {
	if a.hooks == nil {
		return
	}
	_, model := a.llm.Snapshot()
	contexts := a.hooks.TriggerSessionStart(hooks.SessionStartEvent{
		Source:    source,
		Cwd:       a.currentWorkDir(),
		Model:     model,
		SessionID: a.currentSessionID(),
		Ctx:       a.auxCtx(),
	})
	a.session.SetContext(source, appendUniqueStrings(nil, contexts...))
}

// triggerSessionEnd 触发 SessionEnd（仅副作用，不影响会话切换/退出）。
// 脚本在独立超时上下文内执行，避免长脚本拖住关闭/切会话。
func (a *Agent) triggerSessionEnd(reason string) {
	if a.hooks == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), sessionEndHookTimeout)
	defer cancel()
	a.hooks.TriggerSessionEnd(hooks.SessionEndEvent{
		Reason:    reason,
		SessionID: a.currentSessionID(),
		Ctx:       ctx,
	})
	a.session.ClearContexts()
}

// EndSession 触发当前会话的 SessionEnd（System.Shutdown 等进程级收尾调用）。
func (a *Agent) EndSession(reason string) {
	a.triggerSessionEnd(reason)
}

// sessionContextOrder 是 SessionStart 各来源槽的注入顺序：
// 最新 compact 优先（预算不足时保证最新压缩提示完整），其余按会话生命周期排列。
// 新增 SessionStart source 时需同步补充。
var sessionContextOrder = []string{"compact", "startup", "resume", "clear"}

// requestHookContexts 返回本轮请求需要注入模型的 hook 上下文字符串：
// 会话级 SessionStart 上下文（按来源分槽，compact 优先）+ 本回合 UserPromptSubmit/PreCompact 反馈。
func (a *Agent) requestHookContexts(st *turnState) []string {
	contexts := a.session.Contexts(sessionContextOrder)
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
	// tcc 必非 nil：调用方在执行工具前构造并传入 TriggerPostToolUseResult。
	contexts := append([]string(nil), tcc.AdditionalContext...)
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
	a.logger().Warn("hook: PreCompact blocked compaction",
		"trigger", trigger,
		"reason", textutil.TruncateStr(textutil.RedactSecrets(reason), 200))
	if st == nil {
		return
	}
	sameBlock := st.preCompactBlock == reason
	st.preCompactBlock = reason
	if !sameBlock {
		st.notices = append(st.notices, "PreCompact hook 阻止了上下文压缩")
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
