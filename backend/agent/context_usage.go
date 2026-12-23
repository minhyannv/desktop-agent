package agent

import (
	"desktop-agent/backend/compact"

	"github.com/openai/openai-go/v3"
)

// ContextUsage 是一次上下文占用的只读快照。
type ContextUsage struct {
	Tokens     int  // 估算 token 数（JSON 序列化字节数 / 4）
	Percent    int  // 相对自动压缩阈值的百分比（0-100+）
	NearLimit  bool // 是否接近压缩阈值（阈值 80% 以上）
	Compacting bool // 是否正在执行上下文压缩
}

// contextLimitBytes 返回当前模型的自动压缩字节阈值：
// 模型声明了 contextWindow（tokens）时按 60% 窗口折算为 JSON 字节（4 字节/token），
// 未声明时沿用 compact.ContextLimit。
func (a *Agent) contextLimitBytes() int {
	if a.cfg != nil {
		if w := a.currentLLMInfo().Active.ContextWindow; w > 0 {
			limit := int(int64(w) * 4 * 60 / 100)
			if limit > 0 {
				return limit
			}
		}
	}
	return compact.ContextLimit
}

// ContextUsage 返回当前对话历史的上下文占用快照。
func (a *Agent) ContextUsage() ContextUsage {
	// 与压缩触发条件同口径（EstimateSize > contextLimitBytes）：
	// 口径偏差会让 Percent 在压缩触发前后出现不可解释的跳变
	used := compact.EstimateSize(a.msgsSnapshot())
	limit := a.contextLimitBytes()
	usage := ContextUsage{
		Tokens:     (used + 3) / 4,
		Percent:    used * 100 / limit,
		Compacting: a.compacting.Load(),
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
	st.notices = append(st.notices, "上下文已压缩")
	// 压缩后触发 SessionStart(source=compact)，其附加上下文注入后续请求。
	a.triggerSessionStart("compact")
	return true
}
