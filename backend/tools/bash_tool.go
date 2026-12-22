package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"

	"desktop-agent/backend/procutil"
	"desktop-agent/backend/safeenv"
	"desktop-agent/backend/textutil"
	"desktop-agent/backend/workspace"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// maxCombinedOutput 是单次命令输出的内存上限（字节）：
// 产出型命令（yes、cat 大文件、失控循环 echo）在超时窗口内可产出数 GB
// 输出，全量缓冲会触发 OOM。超限只保留末尾（错误信息通常在末尾）。
const maxCombinedOutput = 2 << 20 // 2MB

// BashTool 实现 bash 命令执行工具。
// 将工具定义与命令执行内聚在同一个类型中；命令词级安全由 PermissionHook
// 统一承担（deny/确认机制口径一致、可审计），工具本身不做黑名单拦截。
type BashTool struct {
	timeout time.Duration      // 单次命令超时
	workDir workspace.Provider // 当前工作区来源（命令 cwd）
	jobs    *JobManager        // 后台任务管理器（background=true 时使用）
}

// bashParams 定义 bash 工具接收的参数。
type bashParams struct {
	Command    string `json:"command"`              // 待执行的 shell 命令
	Background bool   `json:"background,omitempty"` // true 时后台运行并返回任务 ID
}

// NewBashTool 创建默认配置的 BashTool。
func NewBashTool(workDir workspace.Provider) *BashTool {
	return &BashTool{
		timeout: 120 * time.Second,
		workDir: workDir,
		jobs:    NewJobManager(),
	}
}

// NewBashToolWithJobs 创建共享后台任务管理器的 BashTool。
func NewBashToolWithJobs(workDir workspace.Provider, jobs *JobManager) *BashTool {
	b := NewBashTool(workDir)
	if jobs != nil {
		b.jobs = jobs
	}
	return b
}

// bashToolDescription 是 bash 工具的人类可读描述，Definition 与 Description 共用。
const bashToolDescription = "Run a shell command in the workspace. Commands time out after 120 seconds; for very large output only the tail is kept. Set background=true to keep a long-running command running and return a job ID."

// Name 返回工具名称。
func (b *BashTool) Name() string {
	return "bash"
}

// Description 返回工具的人类可读描述。
func (b *BashTool) Description() string {
	return bashToolDescription
}

// Definition 返回 OpenAI function tool 定义。
func (b *BashTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("bash", bashToolDescription, shared.FunctionParameters{
		"type": "object",
		"properties": map[string]any{
			"command": map[string]any{
				"type":        "string",
				"description": "Shell command to execute in the current working directory.",
			},
			"background": map[string]any{
				"type":        "boolean",
				"description": "Run the command in the background and return a job ID instead of waiting for it to finish.",
			},
		},
		"required": []string{"command"},
	})
}

// Execute 解析参数并执行 bash 命令，返回结果字符串与执行状态。
func (b *BashTool) Execute(args string) (string, ToolStatus) {
	return b.ExecuteWithContext(context.Background(), args)
}

// ExecuteWithContext 实现 ContextTool：Stop / Shutdown 取消 ctx 时立即终止整棵命令树，
// 不必等满 120 秒超时。
func (b *BashTool) ExecuteWithContext(ctx context.Context, args string) (string, ToolStatus) {
	// 参数解析为局部变量：工具是注册表中的单例，实例字段会被
	// 主回合/cron 子代理并发读写造成数据竞争。
	params, err := parseToolArgs[bashParams](args)
	if err != nil {
		return toolError(err)
	}
	// schema 声明 command 必填：漏传不能静默执行 bash -c ""（空命令
	// 会以 "(no output)" 成功返回），必须显式报错让模型补参数。
	if strings.TrimSpace(params.Command) == "" {
		return "Error: 'command' is required", ToolStatusError
	}
	if params.Background {
		if b.jobs == nil {
			return "Error: background jobs are unavailable", ToolStatusError
		}
		id, err := b.jobs.Start(params.Command, jobWorkDir(b.workDir))
		if err != nil {
			return toolError(err)
		}
		return fmt.Sprintf("Started background job %s", id), ToolStatusSuccess
	}
	return b.run(ctx, params.Command)
}

// run 执行实际的 bash 命令，包含超时/取消、进程树终止和输出截断。
func (b *BashTool) run(parent context.Context, command string) (string, ToolStatus) {
	ctx, cancel := context.WithTimeout(parent, b.timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "bash", "-c", command)
	// WaitDelay 兜底：孙进程持有管道时，取消后最多等 2s 即释放管道返回。
	cmd.WaitDelay = 2 * time.Second
	if b.workDir != nil {
		if dir := b.workDir.Current(); dir != "" {
			cmd.Dir = dir
		}
	}
	// 剥离主机凭据后再交给子进程：默认继承的 os.Environ() 含
	// AWS_SECRET_ACCESS_KEY / GH_TOKEN 等主机秘密，一条 `env` 命令
	// 即可取走并经输出持久化落入日志。PATH/HOME 等系统变量不受影响。
	env, _ := safeenv.Filter(os.Environ())
	cmd.Env = env

	out := newBoundedOutput(maxCombinedOutput)
	cmd.Stdout = out
	cmd.Stderr = out
	cleanup, startErr := procutil.StartTree(cmd) // 超时/取消终止整棵子进程树，杜绝孤儿孙进程
	if startErr != nil {
		return toolError(startErr)
	}
	defer cleanup()
	runErr := cmd.Wait()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Sprintf("Error: Timeout (%vs)", int(b.timeout.Seconds())), ToolStatusError
	}
	if ctx.Err() != nil {
		return "Error: Command cancelled", ToolStatusError
	}
	// 命令有输出不代表成功（编译失败会打印错误后返回非 0）。
	// 退出码必须回传给模型与工具状态，否则界面显示「已完成」、
	// 模型还会以为命令成功继续执行下一步。
	exitCode := -1
	if runErr != nil {
		var ee *exec.ExitError
		if errors.As(runErr, &ee) {
			exitCode = ee.ExitCode()
		}
	}
	if runErr != nil && out.Len() == 0 {
		return toolError(fmt.Errorf("%w (exit code %d)", runErr, exitCode))
	}

	// 中文 Windows 控制台常用 GBK/GB18030，统一转 UTF-8 后再进上下文与日志。
	result := strings.TrimSpace(textutil.DecodeText(out.Bytes(), ""))
	if out.Truncated() {
		// 前置标记保留在头部，LLM 一眼可见输出不完整。
		result = "(earlier output truncated)\n" + result
	}
	if runErr != nil {
		return fmt.Sprintf("%s\n[command failed, exit code %d]", result, exitCode), ToolStatusError
	}
	if result == "" {
		return "(no output)", ToolStatusSuccess
	}
	// 全文交给调用方：超长输出由 agent 层落盘（persistLargeOutput 同款），
	// 内存上限仍由 boundedOutput（2MB）兜底。
	return result, ToolStatusSuccess
}

// boundedOutput 是有内存上限的输出缓冲：只保留末尾 max 字节。
type boundedOutput struct {
	buf       []byte
	max       int
	truncated bool
}

func newBoundedOutput(max int) *boundedOutput {
	return &boundedOutput{max: max}
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.max {
		tail := b.buf[len(b.buf)-b.max:]
		// 切点可能落在多字节 UTF-8 字符中间：丢弃开头残缺字节，
		// 回退到首个完整字符的边界再保留，String() 不产出半个字符。
		// 最多丢 3 字节，保留末尾诊断信息的前提不变。
		for len(tail) > 0 && !utf8.RuneStart(tail[0]) {
			tail = tail[1:]
		}
		b.buf = append(b.buf[:0], tail...)
		b.truncated = true
	}
	return len(p), nil
}

func (b *boundedOutput) Len() int        { return len(b.buf) }
func (b *boundedOutput) String() string  { return string(b.buf) }
func (b *boundedOutput) Bytes() []byte   { return b.buf }
func (b *boundedOutput) Truncated() bool { return b.truncated }
