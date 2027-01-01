package plugin

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"

	"desktop-agent/backend/errcode"
	"desktop-agent/backend/procutil"
	"desktop-agent/backend/safeenv"
	"desktop-agent/backend/textutil"
)

func mergeEnvOverrides(base, extra []string) []string {
	if len(extra) == 0 {
		return base
	}
	override := make(map[string]bool, len(extra))
	for _, e := range extra {
		if k, _, ok := strings.Cut(e, "="); ok {
			override[strings.ToLower(k)] = true
		}
	}
	out := make([]string, 0, len(base)+len(extra))
	for _, e := range base {
		if k, _, ok := strings.Cut(e, "="); ok && override[strings.ToLower(k)] {
			continue
		}
		out = append(out, e)
	}
	return append(out, extra...)
}

// execTailBuffer 是有界输出缓冲：只保留尾部 max 字节，避免恶意/失控子进程输出耗尽内存。
type execTailBuffer struct {
	buf []byte
	max int
}

func (b *execTailBuffer) Write(p []byte) (int, error) {
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.max {
		b.buf = append(b.buf[:0], b.buf[len(b.buf)-b.max:]...)
	}
	return len(p), nil
}

func (b *execTailBuffer) String() string { return string(b.buf) }

const maxExecCaptureBytes = 256 << 10

// runExecEnv 执行外部命令并收集有界输出；带超时、进程树回收与退出码错误包装。
func runExecEnv(ctx context.Context, dir string, extraEnv []string, name string, args ...string) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.WaitDelay = 5 * time.Second
	// 与 bash/MCP/hooks 子进程同一边界：过滤宿主凭据类环境变量后再继承。
	// 即使过滤后为空也必须显式赋值非 nil 切片，否则 os/exec 会回退继承完整宿主环境。
	env, _ := safeenv.Filter(os.Environ())
	if env == nil {
		env = []string{}
	}
	cmd.Env = mergeEnvOverrides(env, extraEnv)
	stdout := &execTailBuffer{max: maxExecCaptureBytes}
	stderr := &execTailBuffer{max: maxExecCaptureBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cleanup, startErr := procutil.StartTree(cmd)
	if startErr != nil {
		return nil, errcode.Errorf(errcode.ErrFailedToStart, name, textutil.RedactSecrets(startErr.Error()))
	}
	defer cleanup()
	runErr := cmd.Wait()
	if runErr != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = runErr.Error()
		}
		// 错误会展示到界面/日志：脱敏并截断，且不回显完整参数（可能含凭据 URL）。
		msg = textutil.RedactSecrets(msg)
		if len(msg) > 300 {
			msg = textutil.TruncateStr(msg, 300)
		}
		return []byte(stdout.String()), errcode.Errorf(errcode.ErrFailed, name, msg)
	}
	return []byte(stdout.String()), nil
}
