package errcode

// 本文件补充近期收口的系统边界错误码；与 catalog.go 一样纳入 catalog/catalogCodes 单一事实来源，
// 由 TestCatalogComplete / TestRenderAndLocalize 守护。

const (
	ErrJobDoesNotExist                              Code = "job_does_not_exist"
	ErrFailedToSaveScheduledTasks                   Code = "failed_to_save_scheduled_tasks"
	ErrMcpServerOAuthRequiresHandler                Code = "mcp_server_oauth_requires_handler"
	ErrMcpSseHasNoUrlConfigured                     Code = "mcp_sse_has_no_url_configured"
	ErrMcpHttpHasNoUrlConfigured                    Code = "mcp_http_has_no_url_configured"
	ErrMcpStdioDoesNotSupportOAuth                  Code = "mcp_stdio_does_not_support_oauth"
	ErrMcpStdioHasNoCommandConfigured               Code = "mcp_stdio_has_no_command_configured"
	ErrMcpServerUsesUnsupportedTransport            Code = "mcp_server_uses_unsupported_transport"
	ErrMcpServerRequiresOAuthAuthorization          Code = "mcp_server_requires_oauth_authorization"
	ErrSkillNotFound                                Code = "skill_not_found"
	ErrSkillIsDisabled                              Code = "skill_is_disabled"
	ErrSkillResourcePathMustBeInsideSubdirectory    Code = "skill_resource_path_must_be_inside_subdirectory"
	ErrSkillResourcePathMustNotPassThroughLink      Code = "skill_resource_path_must_not_pass_through_link"
	ErrSkillResourcePathEscapesSkillDirectory       Code = "skill_resource_path_escapes_skill_directory"
	ErrSkillResourcePathIsDirectory                 Code = "skill_resource_path_is_directory"
	ErrSkillResourceExceedsSizeLimit                Code = "skill_resource_exceeds_size_limit"
	ErrPathEscapesWorkspace                         Code = "path_escapes_workspace"
	ErrPathEscapesWorkspaceViaSymlink               Code = "path_escapes_workspace_via_symlink"
	ErrFailedToResolveSymlink                       Code = "failed_to_resolve_symlink"
	ErrUnknownSubagentModel                         Code = "unknown_subagent_model"
	ErrOperationFailedAndRollbackFailed             Code = "operation_failed_and_rollback_failed"
	ErrNoWorkspaceAvailable                         Code = "no_workspace_available"
	ErrNoWorkspaceFound                             Code = "no_workspace_found"
	ErrWorkspaceNotFound                            Code = "workspace_not_found"
	ErrWorkspaceHasBoundCronJobs                    Code = "workspace_has_bound_cron_jobs"
	ErrWorkspaceIsNotAGitRepository                 Code = "workspace_is_not_a_git_repository"
	ErrFailedToCreateSession                        Code = "failed_to_create_session"
	ErrWorkspaceHasRunningTasks                     Code = "workspace_has_running_tasks"
	ErrFailedToCleanupWorkspaceTasks                Code = "failed_to_cleanup_workspace_tasks"
	ErrSessionHasRunningTask                        Code = "session_has_running_task"
	ErrNoActiveSession                              Code = "no_active_session"
	ErrNothingToMerge                               Code = "nothing_to_merge"
	ErrSessionIsNotIsolatedInAWorktree              Code = "session_is_not_isolated_in_a_worktree"
	ErrCannotMergeWhileTaskIsRunning                Code = "cannot_merge_while_task_is_running"
	ErrGitRepositoryHasNoHeadCommit                 Code = "git_repository_has_no_head_commit"
	ErrGitRepositoryHasNoHeadCommitToCreateWorktree Code = "git_repository_has_no_head_commit_to_create_worktree"
	ErrWorktreeDirectoryMustNotOverlapDataDirectory Code = "worktree_directory_must_not_overlap_data_directory"
	ErrWorktreeDirectoryAlreadyExists               Code = "worktree_directory_already_exists"
	ErrFailedToCreateGitWorktree                    Code = "failed_to_create_git_worktree"
	ErrWorktreeHasUncommittedChanges                Code = "worktree_has_uncommitted_changes"
	ErrFailedToRemoveWorktree                       Code = "failed_to_remove_worktree"
	ErrMainWorkspaceHasUncommittedChanges           Code = "main_workspace_has_uncommitted_changes"
	ErrTaskBranchDoesNotExist                       Code = "task_branch_does_not_exist"
	ErrMergeFailedAndAborted                        Code = "merge_failed_and_aborted"
	ErrInvalidWorktreeIncludePath                   Code = "invalid_worktree_include_path"
	ErrModelDoesNotSupportImages                    Code = "model_does_not_support_images"
	ErrModelIdRequiredToTestConnection              Code = "model_id_required_to_test_connection"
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
		ErrNoWorkspaceAvailable: {
			zh: "没有可用工作区，请先在应用中添加工作区",
			en: "No workspace is available; please add a workspace in the app first",
		},
		ErrNoWorkspaceFound: {
			zh: "还没有工作区，请先添加一个文件夹",
			en: "There is no workspace yet; please add a folder first",
		},
		ErrWorkspaceNotFound: {
			zh: "工作区不存在或已被移除",
			en: "The workspace does not exist or has been removed",
		},
		ErrWorkspaceHasBoundCronJobs: {
			zh: "该工作区还有 %d 个定时任务，请先改绑或删除后再移除",
			en: "This workspace still has %d scheduled task(s); rebind or delete them before removing the workspace",
		},
		ErrSessionHasRunningTask: {
			zh: "任务正在运行，无法删除",
			en: "The task is running and cannot be deleted",
		},
		ErrNoActiveSession: {
			zh: "请先选择或新建任务",
			en: "Please select or create a task first",
		},
		ErrNothingToMerge: {
			zh: "没有可合并的改动",
			en: "There are no changes to merge",
		},
		ErrWorkspaceIsNotAGitRepository: {
			zh: "该工作区不是 Git 仓库，无法创建 worktree 隔离任务",
			en: "This workspace is not a Git repository; cannot create a worktree-isolated task",
		},
		ErrFailedToCreateSession: {
			zh: "创建会话失败",
			en: "Failed to create session",
		},
		ErrWorkspaceHasRunningTasks: {
			zh: "该工作区还有运行中的任务，请先停止或等待完成",
			en: "This workspace still has running tasks; stop them or wait for completion first",
		},
		ErrFailedToCleanupWorkspaceTasks: {
			zh: "清理工作区任务失败",
			en: "Failed to clean up workspace tasks",
		},
		ErrSessionIsNotIsolatedInAWorktree: {
			zh: "该任务未使用 worktree 隔离",
			en: "This task is not isolated in a worktree",
		},
		ErrCannotMergeWhileTaskIsRunning: {
			zh: "任务正在运行，请先停止或等待结束再合并",
			en: "The task is running; stop it or wait for completion before merging",
		},
		ErrGitRepositoryHasNoHeadCommit: {
			zh: "git 仓库没有可用的 HEAD 提交",
			en: "The git repository has no HEAD commit",
		},
		ErrGitRepositoryHasNoHeadCommitToCreateWorktree: {
			zh: "git 仓库还没有可用的 HEAD 提交，无法创建隔离工作树：%v",
			en: "The git repository has no HEAD commit yet; cannot create an isolated worktree: %v",
		},
		ErrWorktreeDirectoryMustNotOverlapDataDirectory: {
			zh: "worktree 目录不能与数据目录重叠",
			en: "The worktree directory must not overlap with the data directory",
		},
		ErrWorktreeDirectoryAlreadyExists: {
			zh: "worktree 目录已存在：%s",
			en: "Worktree directory already exists: %s",
		},
		ErrFailedToCreateGitWorktree: {
			zh: "创建 git worktree 失败：%s",
			en: "Failed to create git worktree: %s",
		},
		ErrWorktreeHasUncommittedChanges: {
			zh: "worktree 存在未提交改动",
			en: "The worktree has uncommitted changes",
		},
		ErrFailedToRemoveWorktree: {
			zh: "移除 worktree 失败：%s",
			en: "Failed to remove worktree: %s",
		},
		ErrMainWorkspaceHasUncommittedChanges: {
			zh: "主工作区存在未提交改动，请先提交或暂存后再合并",
			en: "The main workspace has uncommitted changes; commit or stash them before merging",
		},
		ErrTaskBranchDoesNotExist: {
			zh: "任务分支不存在：%s",
			en: "Task branch does not exist: %s",
		},
		ErrMergeFailedAndAborted: {
			zh: "合并失败（已放弃合并）：%s",
			en: "Merge failed and was aborted: %s",
		},
		ErrInvalidWorktreeIncludePath: {
			zh: ".worktreeinclude 路径非法 %q：%v",
			en: "Invalid .worktreeinclude path %q: %v",
		},
		ErrModelDoesNotSupportImages: {
			zh: "当前模型不支持图片输入，请切换支持视觉的模型或移除图片附件",
			en: "The current model does not support image input; switch to a vision-capable model or remove the image attachments",
		},
		ErrModelIdRequiredToTestConnection: {
			zh: "当前端点不支持 /models，请填写模型 ID 后再测试连接",
			en: "This endpoint does not support /models; enter a model ID before testing the connection",
		},
	}
	for code, msg := range extra {
		catalog[code] = msg
		catalogCodes = append(catalogCodes, code)
	}
}
