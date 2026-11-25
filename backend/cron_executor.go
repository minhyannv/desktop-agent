package backend

// cron 执行端口的组装根适配：把 agent 实现、事件协议与 SMTP 发信
// 适配成 cron.JobExecutor / cron.EventSink / cron.Notifier 三个端口，
// cron 包自身不依赖 agent/mailer（依赖倒置，方向全部指向组装根）。

import (
	"context"
	"fmt"
	"sync"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/config"
	"desktop-agent/backend/cron"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/mailer"
	"desktop-agent/backend/sensitiveword"
	"desktop-agent/backend/textutil"
	"desktop-agent/backend/tools"
)

// agentCronExecutor 实现 cron.JobExecutor：per-job 专属 Agent 在专属会话
// 中执行任务提示，跨触发复用同一会话（模型记得上次进度），历史过长由
// Agent 自带的压缩流水线自愈。
type agentCronExecutor struct {
	params agent.Params // 组装模板（SessionID/SessionTitle/Hooks/Todos 按任务覆盖后构造子 Agent）

	sw     *sensitiveword.Service // 敏感词检测服务（nil = 初始化失败，不注册）
	mu     sync.Mutex
	agents map[string]*agent.Agent // per-job Agent（惰性构造，跨触发复用以延续会话）
}

// newAgentCronExecutor 创建执行器适配器。
func newAgentCronExecutor(p agent.Params, sw *sensitiveword.Service) *agentCronExecutor {
	return &agentCronExecutor{
		params: p,
		sw:     sw,
		agents: make(map[string]*agent.Agent),
	}
}

// RunJob 执行一次任务提示并返回自然结果（状态/错误/最终回复）。
func (e *agentCronExecutor) RunJob(ctx context.Context, job cron.CronJob) cron.RunResult {
	ag := e.agentFor(job)
	ag.Run(ctx, job.Prompt)
	res := cron.RunResult{}
	// Run 无返回值：结束状态从本回合摘要读取（saveSession 在回合结束时落档）
	if turns := ag.HistoryTurns(); len(turns) > 0 {
		res.TurnStatus, res.TurnErr = turns[len(turns)-1].Result, turns[len(turns)-1].Error
	}
	res.FinalText = ag.LastAssistantText()
	return res
}

// ApplyConfig 把模型/连接配置变更同步给所有已创建的任务 Agent。
// 这些 Agent 惰性构造后长期复用，不刷新会让它们的辅助 LLM 调用
// （压缩/子代理）继续用切换前的模型与客户端。主循环本身在每次 Run
// 开头重新绑定模型与客户端，已经天然跟随最新配置。
func (e *agentCronExecutor) ApplyConfig() {
	e.mu.Lock()
	agents := make([]*agent.Agent, 0, len(e.agents))
	for _, ag := range e.agents {
		agents = append(agents, ag)
	}
	e.mu.Unlock() // 不持 e.mu 调 Agent.ApplyConfig，避免锁嵌套
	for _, ag := range agents {
		ag.ApplyConfig()
	}
}

// agentFor 返回任务专属 Agent（惰性构造后长期复用，会话跨触发延续）。
func (e *agentCronExecutor) agentFor(job cron.CronJob) *agent.Agent {
	e.mu.Lock()
	defer e.mu.Unlock()
	if ag, ok := e.agents[job.ID]; ok {
		return ag
	}

	p := e.params
	p.SessionID = "cron-" + textutil.SanitizeFilename(job.ID)
	p.SessionTitle = "cron: " + textutil.TruncateStr(job.Prompt, 40)
	// 每个定时任务独立计划存储：与主对话、其它任务的 todo_write 互不串写
	p.Todos = tools.NewTodoStore()

	// 独立 Hook 系统：保留权限/日志/大输出防护，但不注册 UI asker ——
	// 无人值守场景下需要确认的操作一律安全拒绝（绝不弹窗阻塞）。
	cronHooks := hooks.NewHookSystem()
	cronHooks.RegisterPreToolUse(hooks.NewPermissionHook(cronHooks))
	cronHooks.RegisterPreToolUse(hooks.NewLogHook())
	cronHooks.RegisterPostToolUse(hooks.NewLargeOutputHook())
	if e.sw != nil {
		cronHooks.RegisterUserPromptSubmit(hooks.NewSensitiveWordPromptHook(e.sw))
	}
	p.Hooks = cronHooks

	ag := agent.NewAgent(p)
	// 关闭回合末记忆提取：重复任务每次跑相同 prompt，提取只会灌爆记忆库
	ag.DisableMemoryExtraction()
	e.agents[job.ID] = ag
	return ag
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
// 设置页热更新）；SMTP 未配置完整时返回错误由调用方静默降级。
type smtpNotifier struct{ cfg *config.Config }

// NotifyResult 发送一封运行结果邮件。
func (n smtpNotifier) NotifyResult(to, subject, body string) error {
	smtpCfg := n.cfg.SMTPInfo()
	if !smtpCfg.EnabledConfigured() {
		return fmt.Errorf("SMTP 未配置")
	}
	return mailer.New(smtpCfg).Send(to, subject, body)
}
