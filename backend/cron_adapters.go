package backend

import (
	"context"
	"strings"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/cron"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/plan"
	"desktop-agent/backend/sensitiveword"
	"desktop-agent/backend/textutil"
	"desktop-agent/backend/tools"
)

// agentCronExecutor 实现 cron.JobExecutor：每个任务在专属会话中执行，
// 每次触发按 SessionID 从会话存储恢复历史（模型记得上次进度），
// 不常驻 Agent —— 配置变更与任务删除都无需额外的同步/回收。
type agentCronExecutor struct {
	params      agent.Params                    // 组装模板（SessionID/SessionTitle/Hooks/Todos 按任务覆盖后构造子 Agent）
	sw          *sensitiveword.Service          // 敏感词检测服务（主代理与 cron 子代理共用同一实例）
	pluginHooks func() []hooks.ScriptHookConfig // 已启用插件 hooks（与主代理同源，实时读取）
}

// newAgentCronExecutor 创建执行器适配器。
// pluginHooks 可选：传入后 cron 子代理的 hook 链也追加插件 hooks。
func newAgentCronExecutor(p agent.Params, sw *sensitiveword.Service, pluginHooks ...func() []hooks.ScriptHookConfig) *agentCronExecutor {
	var ph func() []hooks.ScriptHookConfig
	if len(pluginHooks) > 0 {
		ph = pluginHooks[0]
	}
	return &agentCronExecutor{params: p, sw: sw, pluginHooks: ph}
}

// RunJob 执行一次任务提示并返回自然结果（状态/错误/最终回复）。
func (e *agentCronExecutor) RunJob(ctx context.Context, job cron.CronJob) cron.RunResult {
	ag := e.newAgent(job)
	defer ag.EndSession("other")
	ag.Run(ctx, job.Prompt)
	res := cron.RunResult{}
	// Run 无返回值：收尾时写入本回合结局快照，这里一次读同源快照。
	// 不能回读会话摘要或 LastAssistantText —— 提交被拦截的回合不落档，
	// 回读会拿到上一次触发的状态与回复，把「被拦截」误记成完成。
	// ok=false 表示 Run 未走到收尾（异常路径）：保留空 TurnStatus，
	// 由 cron.classifyCronRun 按「未记录结局」判失败。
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
	// 每个定时任务独立计划存储：与主对话、其它任务的 todo_write 互不串写。
	p.Todos = plan.NewStore()
	// 无人值守：本 Agent 及其派生的子代理一律不弹审批框。
	// 需要与下面「独立 Hook 系统」双保险 —— 子代理的工具调用走同一套 hooks，
	// 但 UI 的 asker 是全局单例，只靠「不注册 asker」无法覆盖所有路径。
	p.Unattended = true
	p.ModelOverride = strings.TrimSpace(job.Model)

	// 独立 Hook 系统：保留审批/日志/大输出防护，但不注册 UI asker ——
	// 无人值守场景下需要确认的操作一律安全拒绝（绝不弹窗阻塞）：
	// 只有审批模式配置为「无需审批」的工具能在这里执行。
	p.Hooks = newBaseHooksWithPlugins(e.params.Cfg, e.sw, e.params.Workspace, e.pluginHooks, e.params.Log)
	ag := agent.NewAgent(p)
	// 定时任务只读记忆：可补读索引/注入里截断或未列出的记忆，但不写记忆
	// （memory_write 仍仅主 Agent 可用）。
	if e.params.Memory != nil {
		ag.RegisterTool(tools.NewMemoryReadTool(e.params.Memory))
		ag.RegisterTool(tools.NewMemorySearchTool(e.params.Memory))
	}
	ag.Start()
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
