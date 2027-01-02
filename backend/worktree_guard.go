package backend

import (
	"fmt"
	"path/filepath"
	"strings"

	"desktop-agent/backend/hooks"
	"desktop-agent/backend/workspace"
)

// worktreeGuard 为隔离会话增加主 checkout 保护：拦截直接写入主仓库和
// 修改共享 git 状态的命令（worktree 共享 .git、stash 与分支命名空间）。
func worktreeGuard(mainRoot, workDir string) hooks.PreToolUseHook {
	mainCanon := workspace.CanonicalOrClean(mainRoot)
	workCanon := workspace.CanonicalOrClean(workDir)
	mainSlash := strings.ToLower(filepath.ToSlash(mainCanon))
	mainBack := strings.ToLower(mainCanon)
	return func(tc *hooks.ToolCallCtx) string {
		if tc == nil || mainCanon == "" {
			return ""
		}
		switch tc.Name {
		case "write_file", "edit_file":
			for _, key := range []string{"path", "file_path", "filePath"} {
				if raw, ok := tc.Input[key]; ok {
					if p, ok := raw.(string); ok && p != "" {
						resolved, err := workspace.ResolvePath(workCanon, p, true)
						if err == nil {
							if rel, inside := workspace.WorkspaceRel(mainCanon, resolved); inside && rel != "." {
								return "隔离任务禁止写入主工作区：" + p
							}
						}
					}
				}
			}
		case "bash":
			cmd := ""
			if raw, ok := tc.Input["command"]; ok {
				cmd, _ = raw.(string)
			}
			lower := strings.ToLower(cmd)
			if mainSlash != "" && (strings.Contains(lower, mainSlash) || strings.Contains(lower, mainBack)) {
				return "隔离任务禁止通过命令直接操作主工作区"
			}
			if strings.Contains(lower, "--git-dir") || strings.Contains(lower, "--work-tree") ||
				strings.Contains(lower, "git_dir") || strings.Contains(lower, "git_work_tree") {
				return "隔离任务禁止改写共享 git 目录"
			}
			cleaned := strings.Join(strings.Fields(lower), " ")
			for _, bad := range []string{
				"git stash", "git -c", "git --git-dir", "git worktree", "git config --global",
			} {
				if strings.Contains(cleaned, bad) {
					return fmt.Sprintf("隔离任务禁止执行共享状态命令：%s", bad)
				}
			}
		}
		return ""
	}
}
