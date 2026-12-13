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

// ContextUsage 返回当前对话历史的上下文占用快照。
func (a *Agent) ContextUsage() ContextUsage {
	// 与压缩触发条件同口径（EstimateSize > compact.ContextLimit）：
	// 口径偏差会让 Percent 在压缩触发前后出现不可解释的跳变
	used := compact.EstimateSize(a.msgsSnapshot())
	usage := ContextUsage{
		Tokens:     (used + 3) / 4,
		Percent:    used * 100 / compact.ContextLimit,
		Compacting: a.compacting.Load(),
	}
	usage.NearLimit = usage.Percent >= 80
	return usage
}

// LastAssistantText 返回最近一条助手纯文本（无则返回空串）。
func (a *Agent) LastAssistantText() string {
	msgs := a.msgsSnapshot()
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if m.OfAssistant != nil {
			if s := m.OfAssistant.Content.OfString; s.Valid() && s.Value != "" {
				return s.Value
			}
		}
	}
	return ""
}

// emitCompactEvents 包装一次上下文压缩执行：
// 发射 CompactStart/CompactEnd 事件对、维护 compacting 标志、
// 并把压缩结果写回对话历史。
func (a *Agent) emitCompactEvents(fn func() []openai.ChatCompletionMessageParamUnion) {
	a.Emit(AgentEvent{Kind: EventCompactStart, Text: "正在压缩上下文…"})
	// 复位用 defer 保护：fn 内部 panic 或早期返回时标志同样正确复位，
	// 否则 UI 的压缩态永久卡死
	a.compacting.Store(true)
	defer a.compacting.Store(false)
	result := fn()
	a.msgsReplace(result)
	a.Emit(AgentEvent{Kind: EventCompactEnd, Text: "上下文已压缩"})
	// 写入回合摘要，重启后仍能还原这条系统提示行（实时展示由事件驱动）
	a.turnNotices = append(a.turnNotices, "上下文已压缩")
}
