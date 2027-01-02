package config

import (
	"strings"

	"desktop-agent/backend/errcode"
	"desktop-agent/backend/hooks"
)

// 工具审批模式的取值（permissions 段）。
// 直接复用 hooks 的审批模式常量，避免同一套取值在配置与执行两处各写一份。
const (
	PermissionDeny    = string(hooks.ModeDeny)    // 拒绝：始终拒绝，不弹窗
	PermissionAsk     = string(hooks.ModeAsk)     // 每次审批：默认每次弹窗确认（弹窗中仍可选「本会话允许」临时记住）
	PermissionSession = string(hooks.ModeSession) // 本会话审批：当前会话内同一审批对象确认一次，之后免确认
	PermissionAllow   = string(hooks.ModeAllow)   // 无需审批：直接放行
)

// 审批配置的全局对象键（SetPermission 的 target 取值）。
// 按工具的审批用工具名作 target（MCP 工具为 mcp__服务器__工具 完整名）。
const (
	PermissionTargetDefault          = "default"           // 默认审批模式（未单独配置的工具）
	PermissionTargetOutsideWorkspace = "outside_workspace" // 越过工作区（文件工具路径、bash 的 cp/mv/重定向目标）
)

// PermissionsConfig 是工具审批配置（持久化于 config.json 的 permissions 段）。
// 每次工具调用按「工具名 → Tools 覆盖，否则 Default」取审批模式；
// 调用触及工作区外路径时，额外按 OutsideWorkspace 单独审批。
type PermissionsConfig struct {
	Default          string            `json:"default"`          // 默认审批模式
	Tools            map[string]string `json:"tools,omitempty"`  // 按工具名的审批模式覆盖（未列出的跟随 Default）
	OutsideWorkspace string            `json:"outsideWorkspace"` // 越过工作区的审批模式
}

// defaultPermissions 返回内置默认审批配置：只读与无外部副作用的工具免审批，
// 工作区内文件写入按会话审批一次，其余（bash / MCP / 定时任务 / 子代理等）每次审批。
func defaultPermissions() PermissionsConfig {
	return PermissionsConfig{
		Default:          PermissionAsk,
		OutsideWorkspace: PermissionAsk,
		Tools: map[string]string{
			"read_file":              PermissionAllow,
			"glob":                   PermissionAllow,
			"grep":                   PermissionAllow,
			"list_skills":            PermissionAllow,
			"load_skill":             PermissionAllow,
			"load_skill_resource":    PermissionAllow,
			"memory_read":            PermissionAllow, // 只读本用户自己的记忆库
			"list_schedule_tasks":    PermissionAllow,
			"list_artifacts":         PermissionAllow,
			"list_artifact_versions": PermissionAllow,
			"todo_write":             PermissionAllow,
			"compact":                PermissionAllow,
			"ask_user":               PermissionAllow, // 弹窗本身就是用户决策，不再叠一层权限确认
			"write_file":             PermissionSession,
			"edit_file":              PermissionSession,
			"save_artifact":          PermissionSession, // 与文件写入同属写操作，会话确认一次
			"delete_artifact":        PermissionAsk,     // 删除产物全部版本不可恢复，每次确认
			"web_fetch":              PermissionSession, // 每会话确认一次：URL 可能来自网页里的提示词注入
			"web_search":             PermissionSession, // 与 web_fetch 同属外发，会话确认一次
		},
	}
}

// validPermission 报告 mode 是否为合法审批模式取值。
func validPermission(mode string) bool {
	return mode == PermissionDeny || mode == PermissionAsk || mode == PermissionSession || mode == PermissionAllow
}

// normalizePermissions 规范化审批配置：非法的模式取值回退为最严格的
// 每次审批，非法的工具条目直接丢弃；合法取值原样保留。
func normalizePermissions(p PermissionsConfig) PermissionsConfig {
	if !validPermission(p.Default) {
		p.Default = PermissionAsk
	}
	if !validPermission(p.OutsideWorkspace) {
		p.OutsideWorkspace = PermissionAsk
	}
	tools := make(map[string]string, len(p.Tools))
	for name, mode := range p.Tools {
		name = strings.TrimSpace(name)
		if name != "" && validPermission(mode) {
			tools[name] = mode
		}
	}
	p.Tools = tools
	return p
}

// copyPermissions 返回审批配置的深拷贝（Tools 为独立副本）。
func copyPermissions(p PermissionsConfig) PermissionsConfig {
	out := p
	out.Tools = make(map[string]string, len(p.Tools))
	for name, mode := range p.Tools {
		out.Tools[name] = mode
	}
	return out
}

// Permissions 返回工具审批配置的线程安全副本。
func (c *Config) Permissions() PermissionsConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return copyPermissions(c.permissions)
}

// ToolPermission 返回工具的审批模式：优先按工具名的显式配置，未配置时跟随默认模式。
// 权限 hook 对每次工具调用查询此值决定是否弹窗确认。
func (c *Config) ToolPermission(tool string) string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if mode, ok := c.permissions.Tools[tool]; ok {
		return mode
	}
	return c.permissions.Default
}

// SetPermission 更新一个审批对象的模式并落盘，下一回合的工具调用即时按新值判定。
// target 为 PermissionTargetDefault / PermissionTargetOutsideWorkspace 或工具名；
// mode 必须是合法审批模式；工具名 target 传空 mode 表示删除该工具的覆盖（改回跟随默认）。
func (c *Config) SetPermission(target, mode string) error {
	target = strings.TrimSpace(target)
	if target == "" {
		return errcode.Errorf(errcode.ErrApprovalTargetIsRequired)
	}
	if mode != "" && !validPermission(mode) {
		return errcode.Errorf(errcode.ErrInvalidApprovalMode, mode)
	}
	c.mu.Lock()
	snap := c.snapshotLocked()
	defer c.mu.Unlock()
	switch target {
	case PermissionTargetDefault:
		if mode == "" {
			return errcode.Errorf(errcode.ErrDefaultApprovalModeIsRequired)
		}
		c.permissions.Default = mode
	case PermissionTargetOutsideWorkspace:
		if mode == "" {
			return errcode.Errorf(errcode.ErrOutsideWorkspaceApprovalModeIsRequired)
		}
		c.permissions.OutsideWorkspace = mode
	default:
		tools := copyPermissions(c.permissions).Tools
		if mode == "" {
			delete(tools, target)
		} else {
			tools[target] = mode
		}
		// 新建 map 而非原地改：Permissions() 的副本可能仍引用旧 map
		c.permissions.Tools = tools
	}
	return c.saveOrRestore(snap)
}
