package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"desktop-agent/backend/safeenv"
	"desktop-agent/backend/textutil"
	"desktop-agent/backend/workspace"
)

// executeScriptHook 同步执行单个脚本：stdin 传 JSON 载荷，捕获受限的 stdout/stderr。
func executeScriptHook(parent context.Context, cfg ScriptHookConfig, payload scriptHookInput) scriptRunResult {
	if parent == nil {
		parent = context.Background()
	}
	payload.Event = cfg.Event
	payload.HookEventName = cfg.Event
	input, err := json.Marshal(payload)
	if err != nil {
		return scriptRunResult{err: fmt.Errorf("marshal hook input: %w", err)}
	}
	ctx, cancel := context.WithTimeout(parent, time.Duration(cfg.TimeoutSeconds)*time.Second)
	defer cancel()

	cmd := buildScriptCommand(ctx, cfg)
	if payload.Cwd != "" {
		cmd.Dir = payload.Cwd
	}
	env, _ := safeenv.Filter(os.Environ())
	cmd.Env = setEnv(env, "DESKTOP_AGENT_HOOK_EVENT", payload.Event)
	cmd.Stdin = bytes.NewReader(input)
	stdout := newScriptBuffer(maxScriptCaptureBytes)
	stderr := newScriptBuffer(maxScriptCaptureBytes)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	// 超时/取消后若孙进程仍持有管道，WaitDelay 兜底释放，避免 Wait 永久阻塞。
	cmd.WaitDelay = time.Second

	runErr := cmd.Run()
	res := scriptRunResult{
		stdout: strings.ToValidUTF8(stdout.String(), "\uFFFD"),
		stderr: strings.ToValidUTF8(stderr.String(), "\uFFFD"),
		err:    runErr,
	}
	if runErr != nil {
		switch {
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			res.timedOut = true
		case ctx.Err() != nil:
			res.cancelled = true
		}
	}
	return res
}

// buildScriptCommand 构造要执行的命令：默认直接 exec；Shell=true 时经系统 shell 执行。
func buildScriptCommand(ctx context.Context, cfg ScriptHookConfig) *exec.Cmd {
	if !cfg.Shell {
		return exec.CommandContext(ctx, cfg.Command, cfg.Args...)
	}
	line := cfg.Command
	for _, arg := range cfg.Args {
		line += " " + shellQuoteArg(arg)
	}
	if runtime.GOOS == "windows" {
		return exec.CommandContext(ctx, "cmd.exe", "/C", line)
	}
	return exec.CommandContext(ctx, "sh", "-c", line)
}

// shellQuoteArg 为 shell 模式下的 args 加引号，避免参数中的空格/元字符被二次解析。
func shellQuoteArg(arg string) string {
	if runtime.GOOS == "windows" {
		return `"` + strings.ReplaceAll(arg, `"`, `\"`) + `"`
	}
	return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
}

// firstNonEmpty 返回第一个去空白后非空的字符串（保留原文）。
func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// clipScriptOutput 限制传给脚本的工具输出大小，保留完整 UTF-8 边界。
func clipScriptOutput(output string) (string, bool) {
	if len(output) <= maxScriptOutputBytes {
		return output, false
	}
	clipped := textutil.TruncateBytesUTF8([]byte(output), maxScriptOutputBytes)
	return string(clipped) + "\n[output truncated]", true
}

// scriptWorkspaceDir 返回当前工作区目录（未注入 Provider 时回退进程 cwd）。
func scriptWorkspaceDir(ws workspace.Provider) string {
	if ws != nil {
		if dir := ws.Current(); dir != "" {
			return dir
		}
	}
	dir, _ := os.Getwd()
	return dir
}

// scriptCallDir 返回本次工具调用的工作目录：优先 ToolCallCtx.Cwd，否则当前工作区。
func scriptCallDir(ws workspace.Provider, tc *ToolCallCtx) string {
	if tc != nil && tc.Cwd != "" {
		return tc.Cwd
	}
	return scriptWorkspaceDir(ws)
}

// setEnv 覆盖单个环境变量，避免重复键在不同平台上的取值差异。
func setEnv(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			continue
		}
		out = append(out, entry)
	}
	return append(out, prefix+value)
}

// scriptBuffer 是保留末尾 max 字节的有界输出缓冲。
type scriptBuffer struct {
	buf []byte
	max int
}

func newScriptBuffer(max int) *scriptBuffer {
	return &scriptBuffer{max: max}
}

func (b *scriptBuffer) Write(p []byte) (int, error) {
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.max {
		tail := b.buf[len(b.buf)-b.max:]
		for len(tail) > 0 && !utf8.RuneStart(tail[0]) {
			tail = tail[1:]
		}
		b.buf = append(b.buf[:0], tail...)
	}
	return len(p), nil
}

func (b *scriptBuffer) String() string { return string(b.buf) }
