// 配置热切换、系统提示上下文、回合 ctx 与记忆提取门控。
// cfgMu / turnCtxMu 保护的读写都集中在这里。
package agent

import (
	"context"
	"log/slog"

	"github.com/openai/openai-go/v3"
)

// persistTurnInput 在回合开始把输入消息先行落盘（纯消息快照，不含回合
// 摘要）：入史并持久化后才算完成 ack——此后无论回合失败、取消还是进程
// 崩溃，用户输入都可恢复；崩溃窗口从「整个回合」收敛到 append 与本次
// 落盘之间的毫秒级。
func (a *Agent) persistTurnInput() {
	if err := a.sessions.Save(a.currentSessionID(), a.msgsSnapshot(), a.turnsSnapshot()); err != nil {
		slog.Warn("session: persist failed", "err", err)
	}
}

// setTurnCtx 暴露回合 ctx 给子代理/压缩/记忆等辅助 LLM 调用，
// Stop 即全线中止；resetTurnCtx 在回合结束复位 nil：回合外调用
// auxCtx 回退 Background，否则残留读者会继承已取消的 ctx
// （调用瞬间失败且难排查）。
func (a *Agent) setTurnCtx(ctx context.Context) {
	a.turnCtxMu.Lock()
	a.turnCtx = ctx
	a.turnCtxMu.Unlock()
}

func (a *Agent) resetTurnCtx() {
	a.turnCtxMu.Lock()
	a.turnCtx = nil
	a.turnCtxMu.Unlock()
}

// maybeExtractMemories 按回合间隔门控执行记忆提取与合并。
// 每次提取消耗一次 LLM 调用，逐回合执行成本过高。
// ctx 已取消（用户 Stop / 超时）时跳过：取消的回合内容不完整，不值得提取。
// 静默的回合末 LLM 调用是感知盲区：发事件让前端落「正在提取记忆」系统行。
//
// 本回合 memory_write 已成功落盘时跳过提取：主模型当场做过判断，后台再
// 基于压缩前旧快照重抽同一件事，只会同名覆盖权威内容、异名产生重复记忆，
// 或把刚删除的记忆复活。门控倒计时仍照常消耗（不留给下一回合立刻重试），
// 否则下一回合就会拿仍含旧文本的对话历史重新抽一遍。
func (a *Agent) maybeExtractMemories(ctx context.Context, st *turnState, extractionSnapshot []openai.ChatCompletionMessageParamUnion) {
	if a.memExtractionDisabled || ctx.Err() != nil {
		return
	}
	a.memExtractTurns--
	if a.memExtractTurns > 0 {
		return
	}
	a.memExtractTurns = memExtractIntervalTurns
	if st.memoryWritten {
		slog.Debug("memory: skip background extraction after explicit memory_write")
		return
	}
	a.Emit(AgentEvent{Kind: EventMemoryStart})
	a.memory.ExtractMemories(ctx, extractionSnapshot)
	a.memory.ConsolidateMemories(ctx)
	a.Emit(AgentEvent{Kind: EventMemoryEnd})
}

// systemPrompt 返回当前系统提示（cfgMu 读侧快照）。
// 现场组装（无缓存）：每个 Agent 独立组装，杜绝跨 Agent 串号与并发竞争。
func (a *Agent) systemPrompt() string {
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	return assembleSystemPrompt(a.sysCtx)
}

// setSysCtx 重算系统提示上下文（cfgMu 写侧）。
func (a *Agent) setSysCtx() {
	a.cfgMu.Lock()
	a.sysCtx = a.updateContext()
	a.cfgMu.Unlock()
}

// llmSnapshot 返回当前客户端与模型名的安全快照（cfgMu 读侧）。
// 子代理/压缩等辅助 LLM 调用前取快照，
// 避免与配置热切换并发读写客户端字段。
func (a *Agent) llmSnapshot() (openai.Client, string) {
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	return a.client, a.model
}

// ApplyConfig 从配置中心刷新当前选中模型与 API 客户端（热切换）。
// 进行中的回合使用 Run 开头绑定的 turnModel/turnClient，不受影响；
// 新模型从下一回合开始生效（与设置页提示一致）。子代理/压缩等辅助调用
// 经 llmSnapshot 立即使用新快照。
func (a *Agent) ApplyConfig() {
	info := a.cfg.LLMInfo()
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	a.client = NewLLMClient(info.BaseURL, info.APIKey)
	a.model = info.Model
	a.sysCtx = a.updateContext()
	if !a.turnActive.Load() {
		a.recoveryState.Reset()
	}
}

// RefreshContext 重新派生系统提示上下文（工具/技能/MCP 开关变化后调用）。
func (a *Agent) RefreshContext() {
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	a.sysCtx = a.updateContext()
}
