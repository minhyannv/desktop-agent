package agent

import (
	"context"
	"strings"

	"desktop-agent/backend/config"
)

// persistTurnInput 在回合开始把输入消息先行落盘（纯消息快照，不含摘要）。
// 入史并持久化后即完成 ack，此后无论失败、取消还是崩溃，用户输入都可恢复。
func (a *Agent) persistTurnInput() {
	if err := a.sessions.Save(a.currentSessionID(), a.msgsSnapshot(), a.turnsSnapshot()); err != nil {
		a.logger().Warn("session: persist failed", "err", err)
	}
}

// setTurnCtx 暴露回合 ctx 给子代理/压缩等辅助 LLM 调用，Stop 即全线中止。
// resetTurnCtx 在回合结束复位 nil，使回合外的 auxCtx 回退 Background，
// 避免残留读者继承已取消的 ctx。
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

// systemPrompt 返回当前系统提示（ModelSelector 读侧快照）。
// 现场组装（无缓存）：每个 Agent 独立组装，杜绝跨 Agent 串号与并发竞争。
func (a *Agent) systemPrompt() string {
	return a.llm.SystemPrompt()
}

// setSysCtx 重算系统提示上下文。
func (a *Agent) setSysCtx() {
	a.llm.RefreshContext(a.updateContext)
}

// currentLLMInfo 返回当前生效模型：定时任务固定覆盖 > 会话级覆盖 > 全局当前模型。
func (a *Agent) currentLLMInfo() config.LLMInfo {
	info := a.cfg.LLMInfo()
	target := strings.TrimSpace(a.modelOverride)
	if target == "" {
		target = a.cfg.SessionModel(a.currentSessionID())
	}
	if target == "" || target == info.Model {
		return info
	}
	for _, m := range info.Models {
		if m.Name == target && !m.Disabled {
			info.Model = m.Name
			info.BaseURL = m.BaseURL
			info.APIKey = m.APIKey
			info.Active = m
			break
		}
	}
	return info
}

// refreshLLMForSession 在会话切换/新建后同步 ModelSelector 的模型快照。
func (a *Agent) refreshLLMForSession() {
	if a.cfg == nil {
		return
	}
	a.llm.Switch(a.currentLLMInfo(), a.updateContext)
}

// ApplyConfig 从配置中心刷新当前选中模型与 API 客户端（热切换）。
// 进行中的回合使用 Run 开头绑定的回合模型快照，不受影响；
// 新模型从下一回合开始生效（与设置页提示一致）。子代理/压缩等辅助调用
// 经 llm.Snapshot 立即使用新快照。
func (a *Agent) ApplyConfig() {
	info := a.currentLLMInfo()
	a.llm.Switch(info, a.updateContext)
	a.refreshFixedContextOverhead()
	if !a.turnActive.Load() {
		a.recoveryState.Reset()
	}
}

// RefreshContext 重新派生系统提示与工具池上下文（工具/技能/MCP/工作区变更后调用），
// 固定开销随之重算，ContextUsage 与压缩阈值保持同口径。
func (a *Agent) RefreshContext() {
	a.llm.RefreshContext(a.updateContext)
	a.refreshFixedContextOverhead()
}
