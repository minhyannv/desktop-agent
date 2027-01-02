package backend

import (
	"desktop-agent/backend/agent"
	"desktop-agent/backend/config"
	"desktop-agent/backend/cron"
	"desktop-agent/backend/hooks"
)

// 视图与领域类型形状一致者已直接别名复用（见 view.go）；
// 本文件只保留确有形状差异的转换与门面适配器。

func toAgentEvent(e agent.AgentEvent) AgentEvent {
	return AgentEvent{
		Kind:      string(e.Kind),
		Tool:      e.Tool,
		Text:      e.Text,
		Detail:    e.Detail,
		Status:    e.Status,
		StreamID:  e.StreamID,
		RunID:     e.RunID,
		CallID:    e.CallID,
		SessionID: e.SessionID,
	}
}

// permissionPolicy 把配置中心适配为 hooks 的审批策略端口。
// 配置里的非法模式值在加载时已被规范化；适配层再做一次兜底，未知值按每次审批。
type permissionPolicy struct{ cfg *config.Config }

// toPermissionMode 把配置中的审批模式字符串转为 hooks 的枚举。
// 取值由 config 复用 hooks 常量保证一致，未知值在 pendingGates 中按「每次审批」处理。
func toPermissionMode(mode string) hooks.PermissionMode {
	return hooks.PermissionMode(mode)
}

func (p permissionPolicy) ToolMode(tool string) hooks.PermissionMode {
	// ask_user 的弹窗本身就是用户决策，再叠一层权限确认只会问两次。
	// 不想让模型提问请在设置页禁用该工具，而不是把它改成需审批。
	if tool == "ask_user" {
		return hooks.ModeAllow
	}
	return toPermissionMode(p.cfg.ToolPermission(tool))
}

func (p permissionPolicy) OutsideWorkspaceMode() hooks.PermissionMode {
	return toPermissionMode(p.cfg.Permissions().OutsideWorkspace)
}

func toCronJob(j cron.CronJob) CronJob {
	view := CronJob{
		ID:          j.ID,
		Kind:        string(j.Kind),
		Cron:        j.Cron,
		Prompt:      j.Prompt,
		Model:       j.Model,
		WorkspaceID: j.WorkspaceID,
		State:       string(j.State),
		LastRun:     j.LastRun,
		RunCount:    j.RunCount,
		NextRun:     j.NextRun,
	}
	if j.OnceAt != nil {
		view.OnceAt = *j.OnceAt
	}
	return view
}

func toCronJobs(js []cron.CronJob) []CronJob {
	out := make([]CronJob, len(js))
	for i, j := range js {
		out[i] = toCronJob(j)
	}
	return out
}

func fromJobSpec(spec JobSpec) cron.JobSpec {
	return cron.JobSpec{
		Kind:        cron.Kind(spec.Kind),
		Cron:        spec.Cron,
		OnceAt:      spec.OnceAt,
		Prompt:      spec.Prompt,
		Model:       spec.Model,
		WorkspaceID: spec.WorkspaceID,
	}
}
