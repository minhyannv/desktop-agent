package backend

// cron 执行端口的组装根适配：把 agent 实现、事件协议与 SMTP 发信
// 适配成 cron.JobExecutor / cron.EventSink / cron.Notifier 三个端口，
// cron 包自身不依赖 agent/mailer（依赖倒置，方向全部指向组装根）。

import (
	"context"
	"fmt"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/config"
	"desktop-agent/backend/cron"
	"desktop-agent/backend/mailer"
	"desktop-agent/backend/plan"
	"desktop-agent/backend/sensitiveword"
	"desktop-agent/backend/textutil"
)

// agentCronExecutor 实现 cron.JobExecutor：每个任务在专属会话中执行，
// 每次触发按 SessionID 从会话存储恢复历史（模型记得上次进度），
// 不常驻 Agent —— 配置变更与任务删除都无需额外的同步/回收。
type agentCronExecutor struct {
	params agent.Params           // 组装模板（SessionID/SessionTitle/Hooks/Todos 按任务覆盖后构造子 Agent）
	sw     *sensitiveword.Service // 敏感词检测服务（nil = 初始化失败，不注册）
}

// newAgentCronExecutor 创建执行器适配器。
func newAgentCronExecutor(p agent.Params, sw *sensitiveword.Service) *agentCronExecutor {
	return &agentCronExecutor{params: p, sw: sw}
}

// RunJob 执行一次任务提示并返回自然结果（状态/错误/最终回复）。
func (e *agentCronExecutor) RunJob(ctx context.Context, job cron.CronJob) cron.RunResult {
	ag := e.newAgent(job)
	ag.Run(ctx, job.Prompt)
	res := cron.RunResult{}
	// Run 无返回值：收尾时写入本回合结局快照，这里一次读同源快照。
	// 不能回读会话摘要或 LastAssistantText —— 提交被拦截的回合不落档，
	// 回读会拿到上一次触发的状态与回复，把「被拦截」误记成完成。
	// ok=false 表示 Run 未走到收尾（异常路径）：保留空 TurnStatus，
	// 由 cron.classifyCronRun 按「未记录结局」判失败，不再伪装成 done。
	if result, errText, final, ok := ag.LastTurnSnapshot(); ok {
		res.TurnStatus, res.TurnErr, res.FinalText = result, errText, final
	}
	return res
}

// newAgent 构造任务专属 Agent：固定 SessionID 让 NewAgent 从独立会话
// 存储恢复历史，从而实现跨触发的上下文延续。
func (e *agentCronExecutor) newAgent(job cron.CronJob) *agent.Agent {
	p := e.params
	p.SessionID = "cron-" + textutil.SanitizeFilename(job.ID)
	p.SessionTitle = "cron: " + textutil.TruncateStr(job.Prompt, 40)
	// 每个定时任务独立计划存储：与主对话、其它任务的 todo_write 互不串写
	p.Todos = plan.NewStore()
	// 无人值守：本 Agent 及其派生的子代理一律不弹审批框。
	// 需要与下面「独立 Hook 系统」双保险 —— 子代理的工具调用走同一套 hooks，
	// 但 UI 的 asker 是全局单例，只靠「不注册 asker」无法覆盖所有路径。
	p.Unattended = true

	// 独立 Hook 系统：保留审批/日志/大输出防护，但不注册 UI asker ——
	// 无人值守场景下需要确认的操作一律安全拒绝（绝不弹窗阻塞）：
	// 只有审批模式配置为「无需审批」的工具能在这里执行。
	p.Hooks = newBaseHooks(e.params.Cfg, e.sw)
	return agent.NewAgent(p)
}

// cronEventSink 实现 cron.EventSink：把执行域生命周期事件翻译成
// agent 事件协议，经主代理的事件通道播报（前端时间线/运行态可见）。
type cronEventSink struct {
	reporter *agent.Agent // 主代理：仅借用其事件通道播报生命周期
}

// CronFired 任务开始执行。
func (s cronEventSink) CronFired(jobID, prompt string) {
	s.reporter.Emit(agent.AgentEvent{
		Kind: agent.EventCronFire, Tool: jobID,
		Text: prompt,
	})
}

// CronEnded 任务结束。
func (s cronEventSink) CronEnded(jobID, status, result, detail string) {
	s.reporter.Emit(agent.AgentEvent{
		Kind:   agent.EventCronEnd,
		Tool:   jobID,
		Status: status,
		Text:   result,
		Detail: detail,
	})
}

// smtpNotifier 实现 cron.Notifier：每次发信现取最新 SMTP 配置（支持
// 设置页热更新），收件人取全局通知地址（留空回退发件人）；未配置完整时
// 返回错误由调用方静默降级。
type smtpNotifier struct{ cfg *config.Config }

// NotifyResult 发送一封运行结果邮件。
func (n smtpNotifier) NotifyResult(subject, body string) error {
	smtpCfg := n.cfg.SMTPInfo()
	if !smtpCfg.EnabledConfigured() {
		return fmt.Errorf("SMTP 未配置")
	}
	to := smtpCfg.NotifyAddress()
	if to == "" {
		return fmt.Errorf("未配置通知收件人")
	}
	return mailer.New(smtpCfg).Send(to, subject, body)
}
