package agent

import (
	"encoding/json"

	"desktop-agent/backend/compact"
	"desktop-agent/backend/config"

	"github.com/openai/openai-go/v3"
)

// ContextUsage 是一次上下文占用的只读快照。
type ContextUsage struct {
	Tokens        int  // 估算 token 数（历史消息 + 固定开销的 JSON 序列化字节数 / 4）
	ContextWindow int  // 当前生效的上下文窗口 token 数（未配置时为默认窗口）
	Percent       int  // 相对上下文窗口的百分比（0-100+）
	NearLimit     bool // 是否接近窗口上限（窗口 80% 以上）
	Compacting    bool // 是否正在执行上下文压缩
}

// contextOverheadBytes 估算每次请求固定携带、不属于对话历史的开销：
// system prompt 与工具定义的 JSON 序列化字节数（与 compact.EstimateSize 同口径）。
// 主流 Agent（Claude Code、Codex、OpenCode 等）都把 system + tools 计入上下文占用
// 与压缩阈值；只算对话历史会出现「占用很低、实际请求已超窗」的假象。
func contextOverheadBytes(system string, toolDefs []openai.ChatCompletionToolUnionParam) int {
	n := 0
	if data, err := json.Marshal(openai.SystemMessage(system)); err == nil {
		n += len(data)
	}
	if len(toolDefs) > 0 {
		if data, err := json.Marshal(toolDefs); err == nil {
			n += len(data)
		}
	}
	return n
}

// setFixedContextOverhead 记录本回合组装出的系统提示与工具定义开销。
func (a *Agent) setFixedContextOverhead(system string, toolDefs []openai.ChatCompletionToolUnionParam) {
	a.fixedContextBytes.Store(int64(contextOverheadBytes(system, toolDefs)))
}

// refreshFixedContextOverhead 按当前系统提示与工具池重算固定开销
// （启动、模型/工具/技能/MCP/工作区等配置变化后调用）。
func (a *Agent) refreshFixedContextOverhead() {
	defs, _ := a.assembleToolPool()
	a.setFixedContextOverhead(a.systemPrompt(), defs)
}

// contextWindowCompactPercent 是模型上下文窗口的自动压缩触发比例：
// 达到窗口的 90% 时触发，与主流 Agent 的 80%~90% 策略接近。
const contextWindowCompactPercent = 90

// effectiveContextWindow 返回当前生效的上下文窗口：模型已声明则用声明值，
// 未声明（<=0）时使用默认窗口 65536。
func effectiveContextWindow(w int) int {
	if w > 0 {
		return w
	}
	return config.DefaultModelContextWindow
}

// contextWindowTokens 返回当前生效的上下文窗口 token 数：模型已声明则用声明值，
// 未声明（<=0）时使用默认窗口 65536。
func (a *Agent) contextWindowTokens() int {
	if a.cfg == nil {
		return config.DefaultModelContextWindow
	}
	return effectiveContextWindow(a.currentLLMInfo().Active.ContextWindow)
}

// contextLimitBytes 返回当前模型的自动压缩字节阈值（含固定开销的总预算）：
// 按生效上下文窗口的 90% 折算为 JSON 字节（4 字节/token）。
func (a *Agent) contextLimitBytes() int {
	w := a.contextWindowTokens()
	return int(int64(w) * 4 * contextWindowCompactPercent / 100)
}

// messagesOverContextLimit 判断对话历史是否超出「阈值 − 固定开销」后的可用预算。
// 固定开销本身已达到/超过阈值时返回 false：压缩只能缩减历史、动不了 system prompt
// 与工具定义，触发 L4 只会白白丢弃对话，因此不做自动压缩。
func (a *Agent) messagesOverContextLimit(msgs []openai.ChatCompletionMessageParamUnion) bool {
	fixed := int(a.fixedContextBytes.Load())
	limit := a.contextLimitBytes()
	if fixed >= limit {
		return false
	}
	return compact.EstimateSize(msgs) > limit-fixed
}

// ContextUsage 返回当前上下文占用快照：对话历史 + 固定开销（system prompt + 工具定义）。
// Percent 统一按上下文窗口计算，保证「已用 / 窗口（百分比）」分子分母与百分比一致；
// 自动压缩仍独立按窗口 90% 触发。
func (a *Agent) ContextUsage() ContextUsage {
	return ContextUsageFromTokens(a.contextTokens(), a.contextWindowTokens(), a.compacting.Load())
}

// contextTokens 返回当前占用估算 token 数（消息 + 固定开销，向上取整）。
func (a *Agent) contextTokens() int {
	used := compact.EstimateSize(a.msgsSnapshot()) + int(a.fixedContextBytes.Load())
	return (used + 3) / 4
}

// ContextUsageFromTokens 由已估算的 token 数与上下文窗口构造只读快照。
// 供冷会话从会话索引恢复占用展示，口径与 Agent.ContextUsage 一致。
func ContextUsageFromTokens(tokens, window int, compacting bool) ContextUsage {
	if tokens < 0 {
		tokens = 0
	}
	if window <= 0 {
		window = config.DefaultModelContextWindow
	}
	usage := ContextUsage{
		Tokens:        tokens,
		ContextWindow: window,
		Percent:       tokens * 100 / window,
		Compacting:    compacting,
	}
	usage.NearLimit = usage.Percent >= 80
	return usage
}

// messagesReplaced 判断一次压缩是否真的替换了历史：compact 在摘要失败或
// 没有可压缩前缀时原样返回入参（内容完全一致），此时不能谎报「已压缩」。
// 按消息指针逐项比较：message 不可变，指针不同即为新生成或改写过的消息。
func messagesReplaced(in, out []openai.ChatCompletionMessageParamUnion) bool {
	if len(in) != len(out) {
		return true
	}
	for i := range in {
		if in[i] != out[i] {
			return true
		}
	}
	return false
}

// emitCompactEvents 包装一次上下文压缩执行：发射 CompactStart/CompactEnd 事件对、
// 维护 compacting 标志、仅在压缩真正生效时写回历史并记录回合提示行。
// 返回 true 表示历史已被压缩替换；false 表示失败或无可压缩内容，历史保持原样。
// 复位用 defer 保护：fn 内部 panic 或早期返回时标志同样正确复位，
// 否则 UI 的压缩态永久卡死。
func (a *Agent) emitCompactEvents(st *turnState, in []openai.ChatCompletionMessageParamUnion,
	fn func() []openai.ChatCompletionMessageParamUnion) bool {
	a.Emit(AgentEvent{Kind: EventCompactStart, Text: "正在压缩上下文…"})
	a.compacting.Store(true)
	defer a.compacting.Store(false)
	out := fn()
	if !messagesReplaced(in, out) {
		a.Emit(AgentEvent{Kind: EventCompactEnd, Text: "上下文压缩未生效"})
		return false
	}
	a.msgsReplace(out)
	a.Emit(AgentEvent{Kind: EventCompactEnd, Text: "上下文已压缩"})
	// 写入回合摘要，重启后仍能还原这条系统提示行（实时展示由事件驱动）
	st.appendNotice("上下文已压缩")
	// 压缩后触发 SessionStart(source=compact)，其附加上下文注入后续请求。
	a.triggerSessionStart("compact")
	return true
}
