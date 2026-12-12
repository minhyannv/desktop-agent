// 配置热切换、系统提示上下文、回合 ctx。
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

// setTurnCtx 暴露回合 ctx 给子代理/压缩等辅助 LLM 调用，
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
	// 换了端点/密钥后重新尝试流式：旧端点的「不支持流式」判定不能带到新配置。
	a.streamDisabled.Store(false)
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
