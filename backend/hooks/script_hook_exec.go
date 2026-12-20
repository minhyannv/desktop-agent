package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"desktop-agent/backend/procutil"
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

	cmd, err := buildScriptCommand(ctx, cfg)
	if err != nil {
		return scriptRunResult{err: err}
	}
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
	// 超时/取消后若孙进程仍持有管道，WaitDelay 兜底释放，避免 Wait 永久阻塞；
	// 进程树经 StartTree 整体回收（Unix 进程组 / Windows Job Object），脚本的
	// Shell=true 孙进程不会变成孤儿继续运行。
	cmd.WaitDelay = time.Second

	cleanup, startErr := procutil.StartTree(cmd)
	if startErr != nil {
		return scriptRunResult{err: startErr}
	}
	defer cleanup()
	runErr := cmd.Wait()
	res := scriptRunResult{
		stdout:    strings.ToValidUTF8(stdout.String(), "\uFFFD"),
		stderr:    strings.ToValidUTF8(stderr.String(), "\uFFFD"),
		err:       runErr,
		truncated: stdout.Truncated(),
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

// scriptBuffer 是保留末尾 max 字节的有界输出缓冲，记录是否发生过截断
// （截断后开头丢失，JSON 决策无法解析，调用方须按显式失败处理而非静默降级）。
type scriptBuffer struct {
	buf       []byte
	max       int
	truncated bool
}

func newScriptBuffer(max int) *scriptBuffer {
	return &scriptBuffer{max: max}
}

func (b *scriptBuffer) Write(p []byte) (int, error) {
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.max {
		b.truncated = true
		tail := b.buf[len(b.buf)-b.max:]
		for len(tail) > 0 && !utf8.RuneStart(tail[0]) {
			tail = tail[1:]
		}
		b.buf = append(b.buf[:0], tail...)
	}
	return len(p), nil
}

func (b *scriptBuffer) String() string { return string(b.buf) }

// Truncated 报告输出是否超过上限被截掉过头部。
func (b *scriptBuffer) Truncated() bool { return b.truncated }
