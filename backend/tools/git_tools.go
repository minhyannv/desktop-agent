package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"desktop-agent/backend/safeenv"
	"desktop-agent/backend/textutil"
	"desktop-agent/backend/workspace"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

const gitToolTimeout = 30 * time.Second

func relPath(root, abs string) (string, error) {
	return filepath.Rel(root, abs)
}

// runGit 在工作区执行 git 子命令：不走 shell、过滤凭据环境、输出有界、超时 30s。
func runGit(ctx context.Context, workDir workspace.Provider, args ...string) (string, ToolStatus) {
	if _, err := exec.LookPath("git"); err != nil {
		return "Error: git is not installed or not on PATH", ToolStatusError
	}
	cctx, cancel := context.WithTimeout(ctx, gitToolTimeout)
	defer cancel()
	full := append([]string{"--no-pager", "-c", "core.quotepath=false"}, args...)
	cmd := exec.CommandContext(cctx, "git", full...)
	cmd.WaitDelay = 2 * time.Second
	if workDir != nil {
		if dir := workDir.Current(); dir != "" {
			cmd.Dir = dir
		}
	}
	env, _ := safeenv.Filter(os.Environ())
	cmd.Env = env
	out := newBoundedOutput(maxCombinedOutput)
	cmd.Stdout = out
	cmd.Stderr = out
	err := cmd.Run()
	if errors.Is(cctx.Err(), context.DeadlineExceeded) {
		return "Error: git command timed out", ToolStatusError
	}
	if ctx.Err() != nil {
		return "Error: git command cancelled", ToolStatusError
	}
	text := strings.TrimRight(textutil.DecodeText(out.Bytes(), ""), "\n")
	if err != nil {
		var ee *exec.ExitError
		code := -1
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		}
		if text == "" {
			text = err.Error()
		}
		return fmt.Sprintf("%s\n[git failed, exit code %d]", text, code), ToolStatusError
	}
	if text == "" {
		return "(no output)", ToolStatusSuccess
	}
	if out.Truncated() {
		text = "(earlier output truncated)\n" + text
	}
	return text, ToolStatusSuccess
}

// GitStatusTool 查看工作区 git 状态。
type GitStatusTool struct{ workDir workspace.Provider }

func NewGitStatusTool(workDir workspace.Provider) *GitStatusTool {
	return &GitStatusTool{workDir: workDir}
}
func (t *GitStatusTool) Name() string        { return "git_status" }
func (t *GitStatusTool) Description() string { return gitStatusToolDescription }
func (t *GitStatusTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("git_status", gitStatusToolDescription, shared.FunctionParameters{
		"type":       "object",
		"properties": map[string]any{},
	})
}
func (t *GitStatusTool) Execute(args string) (string, ToolStatus) {
	return t.ExecuteWithContext(context.Background(), args)
}

// ExecuteWithContext 实现 ContextTool：Stop/Shutdown 取消时立即终止 git 子进程。
func (t *GitStatusTool) ExecuteWithContext(ctx context.Context, args string) (string, ToolStatus) {
	return runGit(ctx, t.workDir, "status", "--short", "--branch")
}

const gitStatusToolDescription = "Show the git status of the current workspace: branch and changed files."

// GitDiffTool 查看工作区未提交改动。
type GitDiffTool struct{ workDir workspace.Provider }

func NewGitDiffTool(workDir workspace.Provider) *GitDiffTool { return &GitDiffTool{workDir: workDir} }
func (t *GitDiffTool) Name() string                          { return "git_diff" }
func (t *GitDiffTool) Description() string                   { return gitDiffToolDescription }

type gitDiffParams struct {
	Path   string `json:"path,omitempty"`
	Staged bool   `json:"staged,omitempty"`
}

func (t *GitDiffTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("git_diff", gitDiffToolDescription, shared.FunctionParameters{
		"type": "object",
		"properties": map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "Optional file path relative to the workspace to limit the diff.",
			},
			"staged": map[string]any{
				"type":        "boolean",
				"description": "Show staged changes instead of unstaged changes.",
			},
		},
	})
}

func (t *GitDiffTool) Execute(args string) (string, ToolStatus) {
	return t.ExecuteWithContext(context.Background(), args)
}

// ExecuteWithContext 实现 ContextTool。
func (t *GitDiffTool) ExecuteWithContext(ctx context.Context, args string) (string, ToolStatus) {
	params, err := parseToolArgs[gitDiffParams](args)
	if err != nil {
		return toolError(err)
	}
	gitArgs := []string{"diff", "--no-color"}
	if params.Staged {
		gitArgs = append(gitArgs, "--cached")
	}
	if p := strings.TrimSpace(params.Path); p != "" {
		abs, err := workspace.ResolvePath(providerDir(t.workDir), p, false)
		if err != nil {
			return toolError(err)
		}
		rel := abs
		if root := providerDir(t.workDir); root != "" {
			if r, err := relPath(root, abs); err == nil {
				rel = r
			}
		}
		gitArgs = append(gitArgs, "--", rel)
	}
	return runGit(ctx, t.workDir, gitArgs...)
}

const gitDiffToolDescription = "Show the git diff of uncommitted changes in the workspace. Optionally limit to one path or show staged changes."

// GitLogTool 查看最近提交历史。
type GitLogTool struct{ workDir workspace.Provider }

func NewGitLogTool(workDir workspace.Provider) *GitLogTool { return &GitLogTool{workDir: workDir} }
func (t *GitLogTool) Name() string                         { return "git_log" }
func (t *GitLogTool) Description() string                  { return gitLogToolDescription }

type gitLogParams struct {
	Limit int `json:"limit,omitempty"`
}

func (t *GitLogTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("git_log", gitLogToolDescription, shared.FunctionParameters{
		"type": "object",
		"properties": map[string]any{
			"limit": map[string]any{
				"type":        "integer",
				"description": "Number of recent commits to show (default 20, max 100).",
			},
		},
	})
}

func (t *GitLogTool) Execute(args string) (string, ToolStatus) {
	return t.ExecuteWithContext(context.Background(), args)
}

// ExecuteWithContext 实现 ContextTool。
func (t *GitLogTool) ExecuteWithContext(ctx context.Context, args string) (string, ToolStatus) {
	params, err := parseToolArgs[gitLogParams](args)
	if err != nil {
		return toolError(err)
	}
	limit := params.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	return runGit(ctx, t.workDir, "log", fmt.Sprintf("-%d", limit),
		"--date=short", "--pretty=format:%h %ad %s")
}

const gitLogToolDescription = "Show recent git commits in the current workspace with hash, date and subject."
