package backend

import (
	"context"
	"strings"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/cron"
	"desktop-agent/backend/errcode"
	"desktop-agent/backend/plan"
	"desktop-agent/backend/textutil"
	"desktop-agent/backend/tools"
	"desktop-agent/backend/workspace"
)

// agentCronExecutor 实现 cron.JobExecutor：每个任务绑定一个工作区，
// 在专属会话中执行；每次触发按 SessionID 从 cron 会话存储恢复历史
// （模型记得上次进度），不常驻 Agent。
type agentCronExecutor struct {
	sys *System
}

// newAgentCronExecutor 创建执行器适配器。
func newAgentCronExecutor(sys *System) *agentCronExecutor {
	return &agentCronExecutor{sys: sys}
}

// RunJob 执行一次任务提示并返回自然结果（状态/错误/最终回复）。
func (e *agentCronExecutor) RunJob(ctx context.Context, job cron.CronJob) cron.RunResult {
	ag, err := e.newAgent(job)
	if err != nil {
		return cron.RunResult{TurnStatus: "error", TurnErr: err.Error()}
	}
	defer ag.EndSession("other")
	ag.Run(ctx, job.Prompt)
	res := cron.RunResult{}
	// Run 无返回值：收尾时写入本回合结局快照，这里一次读同源快照。
	// 不能回读会话摘要或 LastAssistantText —— 提交被拦截的回合不落档，
	// 回读会拿到上一次触发的状态与回复，把「被拦截」误记成完成。
	if result, errText, final, ok := ag.LastTurnSnapshot(); ok {
		res.TurnStatus, res.TurnErr, res.FinalText = result, errText, final
	}
	return res
}

// newAgent 构造任务专属 Agent：固定 SessionID 让 NewAgent 从独立会话
// 存储恢复历史，从而实现跨触发的上下文延续；工作区绑定任务创建时的选择。
func (e *agentCronExecutor) newAgent(job cron.CronJob) (*agent.Agent, error) {
	s := e.sys
	if strings.TrimSpace(job.WorkspaceID) == "" {
		return nil, errcode.New(errcode.ErrNoWorkspaceFound)
	}
	wsItem, ok := s.registry.Get(job.WorkspaceID)
	if !ok {
		s.logger().Warn("cron: workspace not found", "job", job.ID, "workspace", job.WorkspaceID)
		return nil, errcode.New(errcode.ErrWorkspaceNotFound)
	}
	// 任务未指定模型时跟随当前全局默认模型；显式模型被删除/停用时直接失败。
	resolvedModel, err := s.resolveCronModel(job.Model)
	if err != nil {
		s.logger().Warn("cron: model unavailable", "job", job.ID, "model", job.Model, "error", err)
		return nil, err
	}
	ws := workspace.Static(wsItem.Path)
	p := agent.Params{
		Cfg:           s.cfg,
		Tools:         s.tools,
		Catalog:       s.skills,
		Memory:        s.memory,
		Soul:          s.soul,
		Workspace:     ws,
		DataDir:       s.dataDir,
		Artifacts:     s.artifacts,
		MCP:           s.mcp,
		Sessions:      s.cronSessions,
		Subagents:     s.userSubagents,
		Health:        s.modelHealth,
		Log:           s.log,
		SessionID:     "cron-" + textutil.SanitizeFilename(job.ID),
		SessionTitle:  "cron: " + textutil.TruncateStr(job.Prompt, 40),
		Todos:         plan.NewStore(),
		Unattended:    true,
		ModelOverride: resolvedModel,
		// 独立 Hook 系统：保留审批/日志/大输出防护，但不注册 UI asker ——
		// 无人值守场景下需要确认的操作一律安全拒绝（绝不弹窗阻塞）：
		// 只有审批模式配置为「无需审批」的工具能在这里执行。
		Hooks: buildHooks(s.cfg, s.sw, ws, s.log),
	}
	ag := agent.NewAgent(p)
	// 定时任务只读记忆：可读取未截断的完整记忆文本，但不写记忆
	// （memory_write 仍仅主 Agent 可用）。
	if s.memory != nil {
		ag.RegisterTool(tools.NewMemoryReadTool(s.memory))
	}
	if s.cron != nil {
		// 定时任务创建工具绑定任务所属工作区；未指定模型时跟随默认模型。
		ag.RegisterTool(tools.NewCreateScheduleTaskTool(s.cron).WithWorkspace(wsItem.ID))
	}
	ag.Start()
	return ag, nil
}

// cronEventSink 实现 cron.EventSink：把执行域生命周期事件翻译成
// agent 事件协议，经 System 统一事件出口播报（前端全局时间线/运行态可见）。
type cronEventSink struct {
	emit func(agent.AgentEvent)
}

// CronFired 任务开始执行。
func (s cronEventSink) CronFired(jobID, prompt string) {
	if s.emit != nil {
		s.emit(agent.AgentEvent{Kind: agent.EventCronFire, Tool: jobID, Text: prompt})
	}
}

// CronEnded 任务结束。
func (s cronEventSink) CronEnded(jobID, status, result, detail string) {
	if s.emit != nil {
		s.emit(agent.AgentEvent{
			Kind:   agent.EventCronEnd,
			Tool:   jobID,
			Status: status,
			Text:   result,
			Detail: detail,
		})
	}
}
