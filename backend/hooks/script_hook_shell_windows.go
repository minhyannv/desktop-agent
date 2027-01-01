//go:build windows

package hooks

import (
	"context"
	"os/exec"
	"strings"
	"syscall"

	"desktop-agent/backend/errcode"
)

// buildScriptCommand 构造要执行的命令：默认直接 exec；Shell=true 时经 cmd.exe 执行。
// 命令行走显式 CmdLine，避免 Go 对整条命令行按 MSVCRT 规则转义引号后被 cmd.exe 误解析。
func buildScriptCommand(ctx context.Context, cfg ScriptHookConfig) (*exec.Cmd, error) {
	if !cfg.Shell {
		return exec.CommandContext(ctx, cfg.Command, cfg.Args...), nil
	}
	line, err := windowsShellCommandLine(cfg.Command, cfg.Args)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "cmd.exe")
	// /d 跳过 AutoRun；/v:off 禁用延迟扩展（! 不被展开）；/s 配合外层双引号剥离，
	// 让命令字符串内部的引号原样保留给 cmd 解析。
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine: `cmd.exe /d /v:off /s /c "` + line + `"`,
	}
	return cmd, nil
}

// ValidateShellHook 校验 shell:true 的 command/args 能否在 Windows cmd.exe 下安全执行；
// 配置保存/加载时用于提前拒绝，运行时构造命令行会再次执行同样校验。
func ValidateShellHook(command string, args []string) error {
	_, err := windowsShellCommandLine(command, args)
	return err
}

// windowsShellCommandLine 构造 cmd.exe /S /C 的命令字符串（不含 /c 外层引号）。
// command 作为 shell 代码原样保留；args 逐项经 windowsShellQuoteArg 编码后追加。
func windowsShellCommandLine(command string, args []string) (string, error) {
	if strings.ContainsAny(command, "\r\n\x00") {
		return "", errcode.Errorf(errcode.ErrShellCommandContainsANewlineOrNulCannotRunSafelyUnderWindowsCmdExe)
	}
	var b strings.Builder
	b.WriteString(command)
	for _, arg := range args {
		quoted, err := windowsShellQuoteArg(arg)
		if err != nil {
			return "", err
		}
		b.WriteByte(' ')
		b.WriteString(quoted)
	}
	return b.String(), nil
}

// windowsShellQuoteArg 把单个参数编码为可安全拼进 cmd.exe 命令行的片段：
//  1. 先按 MSVCRT/CommandLineToArgvW 规则加双引号并转义反斜杠与引号（\"），
//     保证子进程还原出的 argv 与原始参数逐字节一致；
//  2. 再对片段做 cmd 脱字符转义（^），让 cmd.exe 不把引号当作引号状态切换、
//     不解析 & | < > ( ) ^ 等元字符，把片段原样转交子进程。
//
// cmd.exe 在双引号内仍会展开 %VAR% 且无法可靠转义，参数含 % 时直接拒绝；
// 换行/回车/NUL 同样拒绝，避免命令行被截断或注入。
func windowsShellQuoteArg(arg string) (string, error) {
	if strings.ContainsRune(arg, '%') {
		return "", errcode.Errorf(errcode.ErrShellArgumentsContainWindowsCmdExeExpandsVarAndItCannotBeEscapedSafelyUseNonShellModeOrPutTheVariableInCommand)
	}
	if strings.ContainsAny(arg, "\r\n\x00") {
		return "", errcode.Errorf(errcode.ErrShellArgumentsContainANewlineOrNulCannotRunSafelyUnderWindowsCmdExe)
	}
	return cmdCaretEscape(crtQuoteArg(arg)), nil
}

// crtQuoteArg 按 MSVCRT/CommandLineToArgvW 规则引用单个参数：
// 连续反斜杠仅在引号前/参数末尾时倍增，引号前按 2n+1 规则转义为 \"。
func crtQuoteArg(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	backslashes := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			backslashes++
		case '"':
			b.WriteString(strings.Repeat(`\`, 2*backslashes+1))
			b.WriteByte('"')
			backslashes = 0
		default:
			if backslashes > 0 {
				b.WriteString(strings.Repeat(`\`, backslashes))
				backslashes = 0
			}
			b.WriteByte(s[i])
		}
	}
	if backslashes > 0 {
		// 闭合引号前反斜杠必须翻倍，否则 \" 会吞掉闭合引号。
		b.WriteString(strings.Repeat(`\`, 2*backslashes))
	}
	b.WriteByte('"')
	return b.String()
}

// cmdCaretEscape 给 cmd.exe 元字符（含引号与空白）加 ^ 前缀；
// cmd 解析后剥掉 ^ 并把剩余文本原样交给子进程，引号状态始终不会被切换。
func cmdCaretEscape(token string) string {
	const cmdMeta = " \t\"&|<>()^,;="
	var b strings.Builder
	for i := 0; i < len(token); i++ {
		if strings.IndexByte(cmdMeta, token[i]) >= 0 {
			b.WriteByte('^')
		}
		b.WriteByte(token[i])
	}
	return b.String()
}
