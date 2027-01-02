package hooks

// 权限 hook：按配置中心审批策略逐道闸门判定，经 SetAsker 注入的 UI 通道确认。
// 权限模型三层：硬拒绝（bash deny list 与 rm -rf 根/家目录，不可配置）、
// 工具审批（按工具名取模式）、越过工作区（触及工作区外路径时独立审批）。
// bash 越界检查为静态检查而非沙箱，cd 后相对写入与解释器内联代码属已知边界。

import (
	"log/slog"
	"strings"

	logkit "desktop-agent/backend/logger"
	"desktop-agent/backend/textutil"
	"desktop-agent/backend/workspace"
)

// PermissionMode 是一个审批对象的审批模式（取值与配置中心一致）。
type PermissionMode string

const (
	ModeDeny    PermissionMode = "deny"    // 拒绝：始终拒绝，不弹窗也不受本会话许可影响
	ModeAsk     PermissionMode = "ask"     // 每次审批：默认每次调用都确认（弹窗中仍可选「本会话允许」临时记住）
	ModeSession PermissionMode = "session" // 本会话审批：当前会话内确认一次
	ModeAllow   PermissionMode = "allow"   // 无需审批：直接放行
)

// outsideScopeSuffix 拼在工具名后，构成「该工具越过工作区」的审批对象键。
const outsideScopeSuffix = ":outside_workspace"

// PermissionPolicy 是审批策略的查询端口，由组装根用配置中心适配。
type PermissionPolicy interface {
	ToolMode(tool string) PermissionMode  // 工具的审批模式（未单独配置时为默认模式）
	OutsideWorkspaceMode() PermissionMode // 越过工作区的审批模式
}

// NewPermissionHook 返回权限 PreToolUse hook：全部工具调用统一过此检查点。
// 先做硬拒绝，再按策略逐道闸门判定（工具审批 + 必要时的越过工作区审批）；
// 同一次调用的多道待确认闸门合并为一次弹窗。
// 审批记忆与询问通道经 ApprovalStore 注入，不反向依赖 HookSystem。
func NewPermissionHook(approvals *ApprovalStore, policy PermissionPolicy, loggers ...*slog.Logger) PreToolUseHook {
	log := logkit.Or(loggers...)
	if approvals == nil {
		approvals = NewApprovalStore()
	}
	return func(tc *ToolCallCtx) string {
		base := tc.Cwd

		// 硬拒绝 + 越界检测
		var outside []string
		switch tc.Name {
		case "bash":
			cmd := textutil.GetString(tc.Input, "command")
			if blocked := checkBashCommand(cmd, log); blocked != "" {
				return blocked
			}
			outside = bashOutsideTargets(cmd, base)
		case "read_file", "write_file", "edit_file", "grep", "save_artifact":
			if p := textutil.GetString(tc.Input, "path"); p != "" && !workspace.PathInWorkspace(base, p) {
				outside = []string{p}
			}
		}

		gates := []approvalGate{{
			scope: tc.Name, mode: toolMode(policy, tc.Name), reason: toolReason(tc.Name),
		}}
		if len(outside) > 0 {
			gates = append(gates, approvalGate{
				scope: tc.Name + outsideScopeSuffix, mode: outsideMode(policy),
				reason: "访问工作区外路径：" + strings.Join(outside, ", "),
			})
		}

		// 明确拒绝优先于询问与本会话许可：任一闸门设为拒绝即直接短路，不弹窗。
		for _, g := range gates {
			if g.mode == ModeDeny {
				log.Warn("permission denied by policy", "tool", tc.Name, "scope", g.scope, "reason", g.reason)
				return policyDeniedMessage(g.reason)
			}
		}
		pending := pendingGates(approvals, gates)
		if len(pending) > 0 {
			// 无人值守（cron 及其子代理）：绝不调用 UI 询问通道。
			// 全局 asker 是单例，只靠「有没有通道」判断会让定时任务的子代理
			// 弹主界面审批框，无人处理时整个任务与取消操作一起卡死。
			if tc.Unattended {
				log.Warn("permission denied: unattended call", "tool", tc.Name)
				return unattendedDeniedMessage()
			}
			reason := make([]string, 0, len(pending))
			for _, g := range pending {
				reason = append(reason, g.reason)
			}
			dec := approvals.AskPermissionIf(PermissionRequest{
				Tool: tc.Name, Reason: strings.Join(reason, "；"), Scope: tc.Name,
				Input: tc.Input, Ctx: tc.Ctx,
			}, gateScopes(pending), func() bool {
				// 排队等弹窗期间，同批并行调用可能已被用户授予「本会话允许」，无需重复询问。
				return len(pendingGates(approvals, gates)) == 0
			})
			if !dec.Allowed() {
				log.Warn("permission denied", "tool", tc.Name, "reason", strings.Join(reason, "；"))
				return deniedMessage(approvals)
			}
		}
		if len(outside) > 0 {
			tc.OutsideApproved = true
		}
		return ""
	}
}

// approvalGate 是一次工具调用上的一道审批闸门。
type approvalGate struct {
	scope  string         // 审批对象键（工具名，或「工具名:outside_workspace」）
	mode   PermissionMode // 该对象的审批模式
	reason string         // 人类可读的确认原因
}

// toolMode 返回工具的审批模式；策略未注入时按最严格的每次审批处理。
func toolMode(policy PermissionPolicy, tool string) PermissionMode {
	return modeOrAsk(policy, func(p PermissionPolicy) PermissionMode { return p.ToolMode(tool) })
}

// outsideMode 返回越过工作区的审批模式；策略未注入时按最严格的每次审批处理。
func outsideMode(policy PermissionPolicy) PermissionMode {
	return modeOrAsk(policy, PermissionPolicy.OutsideWorkspaceMode)
}

// modeOrAsk 在策略缺省时回退到 ModeAsk（最严格），具体取值由 get 从策略读取。
func modeOrAsk(policy PermissionPolicy, get func(PermissionPolicy) PermissionMode) PermissionMode {
	if policy == nil {
		return ModeAsk
	}
	return get(policy)
}

// pendingGates 过滤出仍需用户确认的闸门：无需审批的直接放行，
// 当前会话已批准过的审批对象（无论配置为每次审批还是本会话审批）放行，其余保留。
func pendingGates(approvals *ApprovalStore, gates []approvalGate) []approvalGate {
	pending := make([]approvalGate, 0, len(gates))
	for _, g := range gates {
		if g.mode == ModeAllow || approvals.IsAllowed(g.scope) {
			continue
		}
		pending = append(pending, g)
	}
	return pending
}

// gateScopes 返回待确认闸门的审批对象键：
// 弹窗统一提供「本会话允许」，用户选择后这些对象在当前会话内不再询问。
func gateScopes(pending []approvalGate) []string {
	scopes := make([]string, 0, len(pending))
	for _, g := range pending {
		scopes = append(scopes, g.scope)
	}
	return scopes
}

// toolReason 返回工具审批闸门的确认原因。
func toolReason(tool string) string {
	switch tool {
	case "bash":
		return "执行命令"
	case "write_file":
		return "写入文件"
	case "edit_file":
		return "修改文件"
	case "grep":
		return "搜索文件内容"
	case "create_schedule_task":
		return "创建定时任务（到点将无人值守自动执行）"
	case "delete_schedule_task":
		return "永久删除定时任务（不可恢复）"
	case "save_artifact":
		return "保存产物"
	case "delete_artifact":
		return "永久删除产物（全部版本，不可恢复）"
	case "load_artifact", "list_artifacts", "list_artifact_versions":
		return "读取产物"
	case "web_fetch":
		return "访问外部网页（仅公网地址）"
	case "ask_user":
		return "向用户提问"
	}
	if strings.HasPrefix(tool, "mcp__") {
		return "调用 MCP 工具 " + tool
	}
	return "调用工具 " + tool
}

// policyDeniedMessage 返回审批策略设为「拒绝」时回填给模型的原因。
func policyDeniedMessage(reason string) string {
	return "Permission denied by approval policy: " + reason
}

// deniedMessage 返回回填给模型的拒绝原因。无人值守执行没有确认通道，
// 明确提示需在设置里把该工具改为无需审批，而不是让模型反复重试。
func deniedMessage(approvals *ApprovalStore) string {
	if !approvals.CanAsk() {
		return unattendedDeniedMessage()
	}
	return "Permission denied by user"
}

// unattendedDeniedMessage 是无人值守调用的固定拒绝原因：
// 明确告知把该工具改为「无需审批」，而不是让模型反复重试。
func unattendedDeniedMessage() string {
	return "Permission denied: unattended run has no approval channel; " +
		"set this tool's approval mode to \"allow\" in Settings to permit it"
}
