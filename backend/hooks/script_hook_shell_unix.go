//go:build !windows

package hooks

import (
	"context"
	"os/exec"
	"strings"

	"desktop-agent/backend/errcode"
)

// ValidateShellHook 校验 shell:true 的 command/args；POSIX 下单引号可承载任意字符，
// 仅拒绝会破坏 argv 的 NUL 字节（与运行时 exec 限制一致）。
func ValidateShellHook(command string, args []string) error {
	if strings.ContainsRune(command, 0) {
		return errcode.Errorf(errcode.ErrShellCommandContainsANulCharacterCannotExecute)
	}
	for _, arg := range args {
		if strings.ContainsRune(arg, 0) {
			return errcode.Errorf(errcode.ErrShellArgumentsContainANulCharacterCannotExecute)
		}
	}
	return nil
}

// buildScriptCommand 构造要执行的命令：默认直接 exec；Shell=true 时经 sh -c 执行，
// args 逐项单引号转义后追加到命令字符串末尾。
func buildScriptCommand(ctx context.Context, cfg ScriptHookConfig) (*exec.Cmd, error) {
	if !cfg.Shell {
		return exec.CommandContext(ctx, cfg.Command, cfg.Args...), nil
	}
	line := cfg.Command
	for _, arg := range cfg.Args {
		line += " " + posixShellQuoteArg(arg)
	}
	return exec.CommandContext(ctx, "sh", "-c", line), nil
}

// posixShellQuoteArg 用单引号包裹参数，单引号本身按 '\” 拼接，避免任何二次解析。
func posixShellQuoteArg(arg string) string {
	return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
}
