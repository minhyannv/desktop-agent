package backend

import (
	"context"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/config"
	"desktop-agent/backend/cron"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/mcp"
	"desktop-agent/backend/memory"
	"desktop-agent/backend/plan"
	"desktop-agent/backend/session"
	"desktop-agent/backend/skill"
	"desktop-agent/backend/tools"
)

// ── 对话与会话 ──────────────────────────────────────────────

func toTodos(ts []plan.Todo) []Todo {
	out := make([]Todo, len(ts))
	for i, t := range ts {
		out[i] = Todo{Content: t.Content, Status: t.Status}
	}
	return out
}

func toTurnSummary(s session.TurnSummary) TurnSummary {
	steps := make([]TurnStep, len(s.Steps))
	for i, st := range s.Steps {
		steps[i] = TurnStep{Action: st.Action, Detail: st.Detail, Output: st.Output, Status: st.Status}
	}
	return TurnSummary{
		Prompt:  s.Prompt,
		Final:   s.Final,
		Result:  s.Result,
		Error:   s.Error,
		Steps:   steps,
		Notices: s.Notices,
		Todos:   toTodos(s.Todos),
	}
}

func toTurnSummaries(ss []session.TurnSummary) []TurnSummary {
	out := make([]TurnSummary, len(ss))
	for i, s := range ss {
		out[i] = toTurnSummary(s)
	}
	return out
}

func toSessionMetas(ms []session.SessionMeta) []SessionMeta {
	out := make([]SessionMeta, len(ms))
	for i, m := range ms {
		out[i] = SessionMeta{ID: m.ID, Title: m.Title, UpdatedAt: m.UpdatedAt}
	}
	return out
}

func toAgentEvent(e agent.AgentEvent) AgentEvent {
	return AgentEvent{
		Kind:     string(e.Kind),
		Tool:     e.Tool,
		Text:     e.Text,
		Detail:   e.Detail,
		Status:   e.Status,
		StreamID: e.StreamID,
		RunID:    e.RunID,
	}
}

// ── 权限 ───────────────────────────────────────────────────

func fromPermissionAsker(fn PermissionAsker) hooks.PermissionAsker {
	if fn == nil {
		return nil
	}
	return func(ctx context.Context, req hooks.PermissionRequest) hooks.PermissionDecision {
		return hooks.PermissionDecision(fn(ctx, PermissionRequest{
			Tool:           req.Tool,
			Reason:         req.Reason,
			Scope:          req.Scope,
			Input:          req.Input,
			Ctx:            req.Ctx,
			SessionAllowed: req.SessionAllowed,
		}))
	}
}

func fromUserAsker(fn UserAsker) hooks.UserAsker {
	if fn == nil {
		return nil
	}
	return func(ctx context.Context, q hooks.UserQuestion) hooks.UserAnswer {
		ans := fn(ctx, UserQuestion{
			Question: q.Question,
			Options:  append([]string(nil), q.Options...),
		})
		return hooks.UserAnswer{Choice: ans.Choice, Cancelled: ans.Cancelled}
	}
}

// ── 权限：审批策略端口 ─────────────────────────────────────

// permissionPolicy 把配置中心适配为 hooks 的审批策略端口。
// 配置里的非法模式值在加载时已被规范化；适配层再做一次兜底，未知值按每次审批。
type permissionPolicy struct{ cfg *config.Config }

// toPermissionMode 把配置中的审批模式字符串转为 hooks 的枚举。
// 取值已由 config 复用 hooks 常量保证一致，未知值在 pendingGates 中
// 自然按「每次审批」处理，无需在此再兜底。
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

// ── 定时任务 ───────────────────────────────────────────────

func toCronJob(j cron.CronJob) CronJob {
	view := CronJob{
		ID:       j.ID,
		Kind:     string(j.Kind),
		Cron:     j.Cron,
		Prompt:   j.Prompt,
		State:    string(j.State),
		LastRun:  j.LastRun,
		RunCount: j.RunCount,
		NextRun:  j.NextRun,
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
		Kind:   cron.Kind(spec.Kind),
		Cron:   spec.Cron,
		OnceAt: spec.OnceAt,
		Prompt: spec.Prompt,
	}
}

func toCronRunRecords(rs []cron.CronRunRecord) []CronRunRecord {
	out := make([]CronRunRecord, len(rs))
	for i, r := range rs {
		out[i] = CronRunRecord{
			JobID:     r.JobID,
			StartedAt: r.StartedAt,
			Duration:  r.Duration,
			Status:    r.Status,
			Output:    r.Output,
			Error:     r.Error,
		}
	}
	return out
}

// ── 能力 ───────────────────────────────────────────────────

func toToolInfos(is []tools.ToolInfo) []ToolInfo {
	out := make([]ToolInfo, len(is))
	for i, ti := range is {
		out[i] = ToolInfo{Name: ti.Name, Description: ti.Description, Enabled: ti.Enabled}
	}
	return out
}

func toMCPServerStatuses(ss []mcp.MCPServerStatus) []MCPServerStatus {
	out := make([]MCPServerStatus, len(ss))
	for i, s := range ss {
		out[i] = MCPServerStatus{
			Name:      s.Name,
			Transport: s.Transport,
			Endpoint:  s.Endpoint,
			Enabled:   s.Enabled,
			Connected: s.Connected,
			ToolCount: s.ToolCount,
			ToolNames: s.ToolNames,
			ToolDis:   s.ToolDis,
			LastError: s.LastError,
		}
	}
	return out
}

func toSkillEntries(es []skill.SkillEntry) []SkillEntry {
	out := make([]SkillEntry, len(es))
	for i, e := range es {
		out[i] = SkillEntry{Name: e.Name, Description: e.Description, Enabled: e.Enabled}
	}
	return out
}

func toSkill(s skill.Skill) Skill {
	return Skill{
		Name:         s.Name,
		Description:  s.Description,
		Content:      s.Content,
		Instructions: s.Instructions,
	}
}

func toMemoryFiles(fs []memory.MemoryFile) []MemoryFile {
	out := make([]MemoryFile, len(fs))
	for i, f := range fs {
		out[i] = toMemoryFile(f)
	}
	return out
}

func toMemoryFile(f memory.MemoryFile) MemoryFile {
	return MemoryFile{
		Filename:    f.Filename,
		Name:        f.Name,
		Description: f.Description,
		Body:        f.Body,
	}
}

// ── 配置 ───────────────────────────────────────────────────

func toSMTP(c config.SMTPConfig) SMTPConfig {
	return SMTPConfig{
		Enabled:  c.Enabled,
		Host:     c.Host,
		Port:     c.Port,
		User:     c.User,
		Password: c.Password,
		From:     c.From,
		NotifyTo: c.NotifyTo,
	}
}

func fromSMTP(c SMTPConfig) config.SMTPConfig {
	return config.SMTPConfig{
		Enabled:  c.Enabled,
		Host:     c.Host,
		Port:     c.Port,
		User:     c.User,
		Password: c.Password,
		From:     c.From,
		NotifyTo: c.NotifyTo,
	}
}

func toWebSearch(c config.WebSearchConfig) WebSearchConfig {
	return WebSearchConfig{
		Provider:     c.Provider,
		BraveAPIKey:  c.BraveAPIKey,
		TavilyAPIKey: c.TavilyAPIKey,
		MaxResults:   c.MaxResults,
	}
}

func fromWebSearch(c WebSearchConfig) config.WebSearchConfig {
	return config.WebSearchConfig{
		Provider:     c.Provider,
		BraveAPIKey:  c.BraveAPIKey,
		TavilyAPIKey: c.TavilyAPIKey,
		MaxResults:   c.MaxResults,
	}
}
