package hooks

// Hook 实现：权限、日志、大输出告警、上下文注入、会话摘要。
//
// 权限确认经 HookSystem 的 UI 询问通道（SetAsker）完成：
// 原生 UI 是唯一运行模式、无控制台可读，未接入通道时一律安全拒绝。
//
// 权限模型：
//   - 文件工具（read/write/edit）在工作区根上做硬性路径校验（safePath 拒绝逃逸），
//     用户确认无法解锁——越界写入直接说明限制，不提供假确认；
//   - bash 是全权通道：命令词级 deny/确认 + 工作区外路径绊线。
//     绊线（重定向目标、cp/mv 参数）是静态检查，不是沙箱——
//     cd 后相对写入、解释器内联代码等无法覆盖，属已知且接受的边界。

import (
	"context"
	"desktop-agent/backend/sensitiveword"
	"desktop-agent/backend/textutil"
	"desktop-agent/backend/tools"
	"fmt"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

// NewPermissionHook 返回权限 PreToolUse hook：
// bash 命令做命令词级 deny/确认与工作区外路径绊线；文件类做工作区硬校验。
// 确认经 hookSys 的 UI 询问通道进行，未接入通道时拒绝执行。
// deny 清单（sudo/shutdown/reboot/mkfs/dd/fdisk）与确认清单（rm/chmod 777）见 checkBashCommand。
func NewPermissionHook(hookSys *HookSystem) PreToolUseHook {
	return func(tc *ToolCallCtx) string {
		// 基目录：工具调用上下文指定的 cwd 优先，主代理用主工作区
		base := tc.Cwd
		if base == "" {
			base = tools.GetCwd()
		}

		if tc.Name == "bash" {
			cmd := textutil.GetString(tc.Input, "command")
			if blocked := checkBashCommand(hookSys, tc.Ctx, cmd, base); blocked != "" {
				return blocked
			}
		}

		if tc.Name == "write_file" || tc.Name == "edit_file" {
			p := textutil.GetString(tc.Input, "path")
			if !tools.PathInWorkspace(base, p) {
				// 文件工具的 safePath 会硬性拒绝逃逸路径，用户确认也无法解锁：
				// 直接说明限制，避免「确认后依然失败」的假确认流程
				slog.Warn("file tool outside workspace", "tool", tc.Name, "path", p)
				return "Blocked: path escapes workspace. File tools are workspace-locked; " +
					"if writing there is intentional, use bash with explicit user approval."
			}
		}
		return ""
	}
}

var (
	// 硬拒绝命令：出现即拒绝，不进入用户确认流程。
	hardDeniedCommands = map[string]bool{
		"sudo": true, "shutdown": true, "reboot": true,
		"dd": true, "fdisk": true,
	}
	// 这些解释器的 -c 参数按 shell 继续展开。
	shellInterpreters = map[string]bool{"sh": true, "bash": true, "zsh": true, "dash": true}
	// 这些解释器的 -c 参数是代码，提取其中的引号字符串继续检查。
	codeInterpreters = map[string]bool{
		"python": true, "python3": true, "node": true, "perl": true,
		"ruby": true, "php": true, "powershell": true, "pwsh": true, "cmd": true,
	}
)

// deniedCommand 把首词规整为 deny list 的键：兼容绝对路径与 mkfs.ext4 变体。
func deniedCommand(word string) string {
	base := path.Base(strings.Trim(word, `"'`))
	if hardDeniedCommands[base] {
		return base
	}
	if strings.HasPrefix(base, "mkfs") {
		return "mkfs"
	}
	return ""
}

// bashSegments 把命令展开为需要逐段检查的子命令：
// 除 ; | & 换行切分外，还递归展开 $(...) / 反引号，以及 sh -c / python -c
// 等内联命令。此前只按控制符切分，$() 与解释器内联是硬拒绝的盲区。
func bashSegments(cmd string) []string {
	segs := splitShellControl(cmd)
	// 命令替换中的子命令必须单独检查
	for _, inner := range commandSubstitutions(cmd) {
		segs = append(segs, bashSegments(inner)...)
	}
	// 解释器 -c 的参数再展开一层
	for _, seg := range append([]string(nil), segs...) {
		tokens := shellTokens(seg)
		if len(tokens) == 0 {
			continue
		}
		name := path.Base(tokens[0])
		for i, tok := range tokens {
			if tok != "-c" || i+1 >= len(tokens) {
				continue
			}
			switch {
			case shellInterpreters[name]:
				segs = append(segs, bashSegments(tokens[i+1])...)
			case codeInterpreters[name]:
				segs = append(segs, codeQuotedStrings(tokens[i+1])...)
			}
		}
	}
	return segs
}

// splitShellControl 按 shell 控制符切分，但忽略引号内与 $(...) 内的分隔符。
// 之前用 strings.FieldsFunc 会把 python -c "a; sudo b" 切成两段，漏掉内联命令。
func splitShellControl(cmd string) []string {
	var segs []string
	var cur strings.Builder
	var quote byte
	depth := 0
	flush := func() {
		if cur.Len() > 0 {
			segs = append(segs, cur.String())
			cur.Reset()
		}
	}
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		if quote != 0 {
			cur.WriteByte(c)
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"', '`':
			quote = c
			cur.WriteByte(c)
		case '(':
			depth++
			cur.WriteByte(c)
		case ')':
			if depth > 0 {
				depth--
			}
			cur.WriteByte(c)
		case '\n', '\r', ';', '|', '&':
			if depth == 0 {
				flush()
			} else {
				cur.WriteByte(c)
			}
		default:
			cur.WriteByte(c)
		}
	}
	flush()
	return segs
}

// commandSubstitutions 提取 $(...) 与反引号里的内容（支持嵌套括号）。
func commandSubstitutions(cmd string) []string {
	var out []string
	for i := 0; i < len(cmd); {
		if i+1 < len(cmd) && cmd[i] == '$' && cmd[i+1] == '(' {
			depth, j := 1, i+2
			start := j
			for j < len(cmd) && depth > 0 {
				switch cmd[j] {
				case '(':
					depth++
				case ')':
					depth--
				}
				j++
			}
			if depth == 0 {
				out = append(out, cmd[start:j-1])
				i = j
				continue
			}
		}
		if cmd[i] == '`' {
			j := i + 1
			for j < len(cmd) && cmd[j] != '`' {
				j++
			}
			if j < len(cmd) {
				out = append(out, cmd[i+1:j])
				i = j + 1
				continue
			}
		}
		i++
	}
	return out
}

// shellTokens 是引号感知的简易分词器：'a b' / "a b" 作为单个 token，
// 引号本身剥掉，便于准确拿到 -c 后面的整段参数。
func shellTokens(s string) []string {
	var tokens []string
	var cur strings.Builder
	var quote rune
	flush := func() {
		if cur.Len() > 0 {
			tokens = append(tokens, cur.String())
			cur.Reset()
		}
	}
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote = r
		case unicode.IsSpace(r):
			flush()
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return tokens
}

// codeQuotedStrings 提取代码里的引号字符串（os.system('...')、
// subprocess.run(["sudo", ...]) 等），交给 shell 规则继续判定。
func codeQuotedStrings(src string) []string {
	var out []string
	for i := 0; i < len(src); {
		q := src[i]
		if q == '\'' || q == '"' || q == '`' {
			j := i + 1
			for j < len(src) && src[j] != q {
				if src[j] == '\\' && j+1 < len(src) {
					j++
				}
				j++
			}
			if j < len(src) {
				out = append(out, src[i+1:j])
			}
			i = j + 1
			continue
		}
		i++
	}
	return out
}

// expandHome 展开 ~ 前缀路径为绝对路径（展开失败时原样返回）。
func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}

// driveRootRe 匹配 Windows 盘符根及其通配：C:、C:\、C:/、C:\\、C:\*、C:/*。
var driveRootRe = regexp.MustCompile(`^[a-zA-Z]:[/\\]{0,2}\*?$`)

// isRootOrHomeTarget 判断 rm 的目标 token 是否指向根目录/家目录。
// 展开前后双重判定：
//   - 原始 token："~"、"~/"、"~\"、"~/*"、"~\*"（UserHomeDir 失败时展开不可用，
//     原始形态命中即直接拒绝）；
//   - ~ 展开后恰等于家目录，或家目录下的顶层通配（rm -rf ~ 与 rm -rf ~/*
//     等价于清空家目录）；
//   - Unix 根与根通配：/、/*、/*/；
//   - Windows 盘符根：C:\、C:/、C:\* 等。
//
// 命中任一形态即置 rootTarget，配合 -rf 标志直接硬拒绝。
func isRootOrHomeTarget(f string) bool {
	switch f {
	case "~", "~/", `~\`, "~/*", `~\*`:
		return true
	}
	p := expandHome(f)
	switch p {
	case "/", "/*", "/*/":
		return true
	}
	if driveRootRe.MatchString(p) {
		return true
	}
	if home, err := os.UserHomeDir(); err == nil {
		if p == home || p == filepath.Join(home, "*") {
			return true
		}
	}
	return false
}

// outOfWorkspace 判断路径是否为指向工作区外的绝对路径（~ 展开后判定）。
// 相对路径跟随 shell 的 cd，无法静态判定，返回 false（保守放行给后续绊线或自然执行）。
func outOfWorkspace(base, p string) bool {
	if p == "" {
		return false
	}
	p = expandHome(p)
	if !filepath.IsAbs(p) {
		return false
	}
	return !tools.PathInWorkspace(base, p)
}

// checkBashCommand 对 bash 命令做权限检查，返回 "" 放行、非空为拒绝原因。
// scope 是决策记忆键（如 "bash:rm"）：UI 可按「本次/本回合/永久」三级放宽。
// 六种规则按命令词分派到 checkRm / checkChmod / checkCpMv / checkRedirect。
func checkBashCommand(hookSys *HookSystem, ctx context.Context, cmd, base string) string {
	ask := func(scope, reason string) bool {
		return hookSys.askPermission(PermissionRequest{
			Tool: "bash", Reason: reason, Scope: scope,
			Input: map[string]any{"command": cmd}, Ctx: ctx,
		}).Allowed()
	}

	for _, seg := range bashSegments(cmd) {
		fields := shellTokens(seg)
		if len(fields) == 0 {
			continue
		}

		// 命令词级判定：已展开 $()/反引号/-c 内联，首词规整后匹配 deny list
		if denied := deniedCommand(fields[0]); denied != "" {
			slog.Warn("blocked: command on deny list", "command", fields[0])
			return "Permission denied: command '" + denied + "' is on the deny list"
		}
		switch path.Base(fields[0]) {
		case "rm":
			if blocked := checkRm(ask, seg, fields); blocked != "" {
				return blocked
			}
		case "chmod":
			if blocked := checkChmod(ask, seg, fields); blocked != "" {
				return blocked
			}
		case "cp", "mv":
			if blocked := checkCpMv(ask, base, fields); blocked != "" {
				return blocked
			}
		}

		if blocked := checkRedirect(ask, base, fields); blocked != "" {
			return blocked
		}
	}
	return ""
}

// checkRm 检查 rm 命令段：rm -rf 根目录/家目录直接拒绝，其余 rm 需确认。
func checkRm(ask func(scope, reason string) bool, seg string, fields []string) string {
	hasRF, rootTarget := false, false
	for _, f := range fields[1:] {
		if strings.HasPrefix(f, "-") && strings.ContainsAny(f, "rR") && strings.ContainsAny(f, "f") {
			hasRF = true
		}
		if isRootOrHomeTarget(f) {
			rootTarget = true
		}
	}
	if hasRF && rootTarget {
		slog.Warn("blocked: rm -rf on root/home")
		return "Permission denied: rm -rf on root or home directory is forbidden"
	}
	slog.Warn("rm command needs confirmation", "command", seg)
	if !ask("bash:rm", "删除命令，需要确认") {
		return "Permission denied by user"
	}
	return ""
}

// checkChmod 检查 chmod 命令段：chmod 777 需确认。
func checkChmod(ask func(scope, reason string) bool, seg string, fields []string) string {
	for _, f := range fields[1:] {
		if strings.Contains(f, "777") {
			slog.Warn("chmod 777 needs confirmation", "command", seg)
			if !ask("bash:chmod-777", "宽松权限修改（chmod 777），需要确认") {
				return "Permission denied by user"
			}
			break
		}
	}
	return ""
}

// checkCpMv 检查 cp/mv 命令段：拷贝/移动涉及工作区外绝对路径需确认。
func checkCpMv(ask func(scope, reason string) bool, base string, fields []string) string {
	for _, f := range fields[1:] {
		if outOfWorkspace(base, f) {
			slog.Warn("command touches path outside workspace", "command", fields[0], "path", f)
			if !ask("bash:"+fields[0]+"-outside", fields[0]+" 涉及工作区外路径，需要确认") {
				return "Permission denied by user"
			}
			break
		}
	}
	return ""
}

// checkRedirect 检查重定向绊线：> / >> / 2> 的目标是工作区外绝对路径时需确认。
func checkRedirect(ask func(scope, reason string) bool, base string, fields []string) string {
	for i, f := range fields {
		if !strings.HasPrefix(f, ">") && !strings.HasPrefix(f, "2>") {
			continue
		}
		target := strings.TrimLeft(strings.TrimPrefix(f, "2"), ">")
		if target == "" && i+1 < len(fields) {
			target = fields[i+1]
		}
		// 常用无害目标直接放行
		if target == "/dev/null" || target == "NUL" || target == "&1" || target == "" {
			continue
		}
		if outOfWorkspace(base, target) {
			slog.Warn("redirect outside workspace", "target", target)
			if !ask("bash:redirect-outside", "重定向目标在工作区外，需要确认") {
				return "Permission denied by user"
			}
			break
		}
	}
	return ""
}

// NewLogHook 返回 PreToolUse 日志 hook：打印工具调用的简要日志。
func NewLogHook() PreToolUseHook {
	return func(tc *ToolCallCtx) string {
		var vals []string
		count := 0
		for _, v := range tc.Input {
			if count >= 2 {
				break
			}
			vals = append(vals, fmt.Sprintf("%v", v))
			count++
		}
		// 按 rune 截断：工具参数普遍含中文等多字节字符，
		// 字节截断会产生无效 UTF-8 序列，日志乱码甚至整条被丢弃
		preview := textutil.RedactSecrets(fmt.Sprintf("%v", vals))
		preview = textutil.TruncateStr(preview, 60)
		slog.Info("hook: tool call", "tool", tc.Name, "args", preview)
		return ""
	}
}

// NewLargeOutputHook 返回 PostToolUse 大输出告警 hook（仅观察）。
func NewLargeOutputHook() PostToolUseHook {
	return func(tc *ToolCallCtx, output string) {
		if len(output) > 100000 {
			slog.Warn("hook: large tool output", "tool", tc.Name, "chars", len(output))
		}
	}
}

// NewContextInjectHook 返回 UserPromptSubmit 上下文注入 hook：打印当前工作目录信息。
func NewContextInjectHook() UserPromptSubmitHook {
	return func(prompt string) string {
		slog.Info("hook: user prompt submit", "cwd", tools.GetCwd())
		return ""
	}
}

// NewSensitiveWordPromptHook 返回 UserPromptSubmit 敏感词拦截 hook：
// 输入命中即拦截（不发给模型），返回拦截原因展示给用户。
// 服务未启用时 Check 恒不命中，hook 保持静默注册、开关即时生效。
func NewSensitiveWordPromptHook(svc *sensitiveword.Service) UserPromptSubmitHook {
	return func(prompt string) string {
		r := svc.Check(prompt)
		if !r.Hit() {
			return ""
		}
		seen := make(map[string]bool, len(r.Matches))
		words := make([]string, 0, len(r.Matches))
		for _, m := range r.Matches {
			if !seen[m.Word] {
				seen[m.Word] = true
				words = append(words, m.Word)
			}
		}
		slog.Warn("sensitiveword: prompt blocked", "words", words)
		return "输入包含敏感词（" + strings.Join(words, "、") + "），已拦截"
	}
}
