package errcode

// 本文件补充近期收口的系统边界错误码；与 catalog.go 一样纳入 catalog/catalogCodes 单一事实来源，
// 由 TestCatalogComplete / TestRenderAndLocalize 守护。

const (
	ErrJobDoesNotExist                           Code = "job_does_not_exist"
	ErrFailedToSaveScheduledTasks                Code = "failed_to_save_scheduled_tasks"
	ErrMcpServerOAuthRequiresHandler             Code = "mcp_server_oauth_requires_handler"
	ErrMcpSseHasNoUrlConfigured                  Code = "mcp_sse_has_no_url_configured"
	ErrMcpHttpHasNoUrlConfigured                 Code = "mcp_http_has_no_url_configured"
	ErrMcpStdioDoesNotSupportOAuth               Code = "mcp_stdio_does_not_support_oauth"
	ErrMcpStdioHasNoCommandConfigured            Code = "mcp_stdio_has_no_command_configured"
	ErrMcpServerUsesUnsupportedTransport         Code = "mcp_server_uses_unsupported_transport"
	ErrMcpServerRequiresOAuthAuthorization       Code = "mcp_server_requires_oauth_authorization"
	ErrSkillNotFound                             Code = "skill_not_found"
	ErrSkillIsDisabled                           Code = "skill_is_disabled"
	ErrSkillResourcePathMustBeInsideSubdirectory Code = "skill_resource_path_must_be_inside_subdirectory"
	ErrSkillResourcePathMustNotPassThroughLink   Code = "skill_resource_path_must_not_pass_through_link"
	ErrSkillResourcePathEscapesSkillDirectory    Code = "skill_resource_path_escapes_skill_directory"
	ErrSkillResourcePathIsDirectory              Code = "skill_resource_path_is_directory"
	ErrSkillResourceExceedsSizeLimit             Code = "skill_resource_exceeds_size_limit"
	ErrPathEscapesWorkspace                      Code = "path_escapes_workspace"
	ErrPathEscapesWorkspaceViaSymlink            Code = "path_escapes_workspace_via_symlink"
	ErrFailedToResolveSymlink                    Code = "failed_to_resolve_symlink"
	ErrUnknownSubagentModel                      Code = "unknown_subagent_model"
	ErrOperationFailedAndRollbackFailed          Code = "operation_failed_and_rollback_failed"
	ErrUpdateSourceMissingSha256                 Code = "update_source_missing_sha256"
)

func init() {
	extra := map[Code]message{
		ErrJobDoesNotExist: {
			zh: "定时任务不存在：%s",
			en: "Task does not exist: %s",
		},
		ErrFailedToSaveScheduledTasks: {
			zh: "保存定时任务失败：%w",
			en: "Failed to save scheduled tasks: %w",
		},
		ErrMcpServerOAuthRequiresHandler: {
			zh: "MCP 服务器 '%s' 的 OAuth 认证需要 OAuth 处理器",
			en: "MCP server '%s' OAuth authentication requires an OAuth handler",
		},
		ErrMcpSseHasNoUrlConfigured: {
			zh: "MCP 服务器 '%s'（sse）未配置 URL",
			en: "MCP server '%s' (sse) has no URL configured",
		},
		ErrMcpHttpHasNoUrlConfigured: {
			zh: "MCP 服务器 '%s'（http）未配置 URL",
			en: "MCP server '%s' (http) has no URL configured",
		},
		ErrMcpStdioDoesNotSupportOAuth: {
			zh: "MCP 服务器 '%s'（stdio）不支持 OAuth 认证",
			en: "MCP server '%s' (stdio) does not support OAuth authentication",
		},
		ErrMcpStdioHasNoCommandConfigured: {
			zh: "MCP 服务器 '%s'（stdio）未配置命令",
			en: "MCP server '%s' (stdio) has no command configured",
		},
		ErrMcpServerUsesUnsupportedTransport: {
			zh: "MCP 服务器 '%s' 使用了不支持的传输方式 %q",
			en: "MCP server '%s' has unsupported transport %q",
		},
		ErrMcpServerRequiresOAuthAuthorization: {
			zh: "MCP 服务器 '%s' 需要 OAuth 授权，请在 MCP 服务器卡片点击「授权并连接」完成浏览器登录",
			en: "MCP server '%s' requires OAuth authorization; click \"Authorize and Connect\" on the MCP server card to complete browser login",
		},
		ErrSkillNotFound: {
			zh: "技能不存在：%s",
			en: "Skill not found: %s",
		},
		ErrSkillIsDisabled: {
			zh: "技能 '%s' 已禁用",
			en: "Skill '%s' is disabled",
		},
		ErrSkillResourcePathMustBeInsideSubdirectory: {
			zh: "技能资源路径 %q 必须位于技能目录的子目录中",
			en: "Skill resource path %q must be within a subdirectory of the skill directory",
		},
		ErrSkillResourcePathMustNotPassThroughLink: {
			zh: "技能资源路径 %q 不能经过链接",
			en: "Skill resource path %q must not pass through a link",
		},
		ErrSkillResourcePathEscapesSkillDirectory: {
			zh: "技能资源路径 %q 超出技能目录",
			en: "Skill resource path %q escapes the skill directory",
		},
		ErrSkillResourcePathIsDirectory: {
			zh: "技能资源路径 %q 是目录",
			en: "Skill resource path %q is a directory",
		},
		ErrSkillResourceExceedsSizeLimit: {
			zh: "技能资源 %q 大小为 %d 字节，超过 %d MB 上限",
			en: "Skill resource %q is %d bytes, exceeds the %d MB limit",
		},
		ErrPathEscapesWorkspace: {
			zh: "路径超出工作区：%s",
			en: "Path escapes workspace: %s",
		},
		ErrPathEscapesWorkspaceViaSymlink: {
			zh: "路径经符号链接超出工作区：%s",
			en: "Path escapes workspace via symlink: %s",
		},
		ErrFailedToResolveSymlink: {
			zh: "解析符号链接 %s 失败：%w",
			en: "Failed to resolve symlink %s: %w",
		},
		ErrUnknownSubagentModel: {
			zh: "未知模型 %q（已配置：%s）",
			en: "Unknown model %q (configured: %s)",
		},
		ErrOperationFailedAndRollbackFailed: {
			zh: "%w；回滚失败：%v",
			en: "%w; rollback failed: %v",
		},
		ErrUpdateSourceMissingSha256: {
			zh: "GitHub Release 未提供当前平台的 SHA256，无法校验更新包完整性，已取消下载",
			en: "The GitHub release provides no SHA256 for this platform; the update package cannot be verified, so the download was cancelled",
		},
	}
	for code, msg := range extra {
		catalog[code] = msg
		catalogCodes = append(catalogCodes, code)
	}
}
