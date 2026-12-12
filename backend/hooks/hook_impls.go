package hooks

// Hook 实现：权限、日志、大输出告警、上下文注入、会话摘要。
//
// 权限确认经 HookSystem 的 UI 询问通道（SetAsker）完成：
// 原生 UI 是唯一运行模式、无控制台可读，未接入通道时一律安全拒绝
// （无人值守的定时任务/子代理因此只能执行「无需审批」的工具）。
//
// 权限模型分三层：
//   - 硬拒绝（不可配置）：bash 的 deny list 命令与 rm -rf 根目录/家目录，
//     出现即拒绝，任何审批模式都不放行；
//   - 工具审批（配置驱动）：每次工具调用按「工具名」查审批模式，
//     每次审批 / 本会话审批一次 / 无需审批；
//   - 越过工作区（单独审批）：调用触及工作区外路径时加一道独立闸门，
//     按「越过工作区」配置的模式审批 —— 文件工具的 path、bash 的 cp/mv 参数
//     与重定向目标。bash 侧是静态检查，不是沙箱：cd 后相对写入、解释器内联
//     代码等无法覆盖，属已知且接受的边界。

import (
	"desktop-agent/backend/sensitiveword"
	"desktop-agent/backend/textutil"
	"desktop-agent/backend/workspace"
	"fmt"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

// PermissionMode 是一个审批对象的审批模式（取值与配置中心一致）。
type PermissionMode string

const (
	ModeAsk     PermissionMode = "ask"     // 每次审批：每次调用都确认，仅可「允许一次」
	ModeSession PermissionMode = "session" // 本会话审批：当前会话内确认一次
	ModeAllow   PermissionMode = "allow"   // 无需审批：直接放行
)

// outsideScopeSuffix 拼在工具名后，构成「该工具越过工作区」的审批对象键。
const outsideScopeSuffix = ":outside_workspace"

// PermissionPolicy 是审批策略的查询端口，由组装根用配置中心适配。
type PermissionPolicy interface {
	ToolMode(tool string) PermissionMode  // 工具的审批模式（未单独配置时为默认模式）
	OutsideWorkspaceMode() PermissionMode // 越过工作区的审批模式
}

// NewPermissionHook 返回权限 PreToolUse hook：全部工具调用统一过此检查点。
// 先做硬拒绝，再按策略逐道闸门判定（工具审批 + 必要时的越过工作区审批）；
// 同一次调用的多道待确认闸门合并为一次弹窗。
func NewPermissionHook(hookSys *HookSystem, policy PermissionPolicy) PreToolUseHook {
	return func(tc *ToolCallCtx) string {
		base := tc.Cwd

		// 硬拒绝 + 越界检测
		var outside []string
		switch tc.Name {
		case "bash":
			cmd := textutil.GetString(tc.Input, "command")
			if blocked := checkBashCommand(cmd); blocked != "" {
				return blocked
			}
			outside = bashOutsideTargets(cmd, base)
		case "read_file", "write_file", "edit_file":
			if p := textutil.GetString(tc.Input, "path"); p != "" && !workspace.PathInWorkspace(base, p) {
				outside = []string{p}
			}
		}

		gates := []approvalGate{{
			scope: tc.Name, mode: toolMode(policy, tc.Name), reason: toolReason(tc.Name),
		}}
		if len(outside) > 0 {
			gates = append(gates, approvalGate{
				scope: tc.Name + outsideScopeSuffix, mode: outsideMode(policy),
				reason: "访问工作区外路径：" + strings.Join(outside, ", "),
			})
		}

		pending := pendingGates(hookSys, gates)
		if len(pending) > 0 {
			// 无人值守（cron 及其子代理）：绝不调用 UI 询问通道。
			// 全局 asker 是单例，只靠「有没有通道」判断会让定时任务的子代理
			// 弹主界面审批框，无人处理时整个任务与取消操作一起卡死。
			if tc.Unattended {
				slog.Warn("permission denied: unattended call", "tool", tc.Name)
				return unattendedDeniedMessage()
			}
			reason := make([]string, 0, len(pending))
			for _, g := range pending {
				reason = append(reason, g.reason)
			}
			dec := hookSys.askPermission(PermissionRequest{
				Tool: tc.Name, Reason: strings.Join(reason, "；"), Scope: tc.Name,
				Input: tc.Input, Ctx: tc.Ctx,
			}, sessionScopes(pending))
			if !dec.Allowed() {
				slog.Warn("permission denied", "tool", tc.Name, "reason", strings.Join(reason, "；"))
				return deniedMessage(hookSys)
			}
		}
		if len(outside) > 0 {
			tc.OutsideApproved = true
		}
		return ""
	}
}

// approvalGate 是一次工具调用上的一道审批闸门。
type approvalGate struct {
	scope  string         // 审批对象键（工具名，或「工具名:outside_workspace」）
	mode   PermissionMode // 该对象的审批模式
	reason string         // 人类可读的确认原因
}

// toolMode 返回工具的审批模式；策略未注入时按最严格的每次审批处理。
func toolMode(policy PermissionPolicy, tool string) PermissionMode {
	if policy == nil {
		return ModeAsk
	}
	return policy.ToolMode(tool)
}

// outsideMode 返回越过工作区的审批模式；策略未注入时按每次审批处理。
func outsideMode(policy PermissionPolicy) PermissionMode {
	if policy == nil {
		return ModeAsk
	}
	return policy.OutsideWorkspaceMode()
}

// pendingGates 过滤出仍需用户确认的闸门：无需审批的直接放行，
// 本会话审批且当前会话已批准过的放行，其余保留。
func pendingGates(hookSys *HookSystem, gates []approvalGate) []approvalGate {
	pending := make([]approvalGate, 0, len(gates))
	for _, g := range gates {
		switch g.mode {
		case ModeAllow:
			continue
		case ModeSession:
			if hookSys.IsSessionAllowed(g.scope) {
				continue
			}
		}
		pending = append(pending, g)
	}
	return pending
}

// sessionScopes 返回待确认闸门中会话级审批的对象键：
// 用户选「本会话允许」后，这些对象在当前会话内不再询问。
func sessionScopes(pending []approvalGate) []string {
	var scopes []string
	for _, g := range pending {
		if g.mode == ModeSession {
			scopes = append(scopes, g.scope)
		}
	}
	return scopes
}

// toolReason 返回工具审批闸门的确认原因。
func toolReason(tool string) string {
	switch tool {
	case "bash":
		return "执行命令"
	case "write_file":
		return "写入文件"
	case "edit_file":
		return "修改文件"
	case "create_schedule_task":
		return "创建定时任务（到点将无人值守自动执行）"
	case "delete_schedule_task":
		return "永久删除定时任务（不可恢复）"
	case "web_fetch":
		return "访问外部网页（仅公网地址）"
	case "ask_user":
		return "向用户提出选择题"
	}
	if strings.HasPrefix(tool, "mcp__") {
		return "调用 MCP 工具 " + tool
	}
	return "调用工具 " + tool
}

// deniedMessage 返回回填给模型的拒绝原因。无人值守执行没有确认通道，
// 明确提示需在设置里把该工具改为无需审批，而不是让模型反复重试。
func deniedMessage(hookSys *HookSystem) string {
	if !hookSys.canAsk() {
		return unattendedDeniedMessage()
	}
	return "Permission denied by user"
}

// unattendedDeniedMessage 是无人值守调用的固定拒绝原因：
// 明确告知把该工具改为「无需审批」，而不是让模型反复重试。
func unattendedDeniedMessage() string {
	return "Permission denied: unattended run has no approval channel; " +
		"set this tool's approval mode to \"allow\" in Settings to permit it"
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
	// 包装命令不改变「实际被启动的程序」：跳过它们才能拿到真正的命令名。
	// env/command/builtin/nice/nohup/time/exec/xargs 后的第一个非选项 token
	// 才是命令位，否则「env sudo shutdown」「command sudo shutdown」可以绕过 deny list。
	wrapperCommands = map[string]bool{
		"env": true, "command": true, "builtin": true, "nice": true,
		"nohup": true, "time": true, "exec": true, "xargs": true,
	}
)

// isEnvAssignment 判断 token 是否为前导环境变量赋值（X=1 / X+=1）。
func isEnvAssignment(tok string) bool {
	i := strings.IndexByte(tok, '=')
	if i <= 0 {
		return false
	}
	for j := 0; j < i; j++ {
		c := tok[j]
		if j == 0 {
			if !(c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
				return false
			}
			continue
		}
		if c == '+' && j == i-1 {
			continue // X+=1
		}
		if !(c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

// commandName 返回一段命令实际启动的程序名：依次剥掉前导环境变量赋值、
// 包装命令及其选项/赋值。返回值已取 path.Base，供 deny list 与解释器判定共用。
// 只认命令位、不扫描全部参数，避免 `echo sudo` 之类普通文本被误伤。
func commandName(tokens []string) string {
	for i := 0; i < len(tokens); {
		tok := tokens[i]
		if isEnvAssignment(tok) {
			i++
			continue
		}
		name := path.Base(tok)
		if wrapperCommands[name] {
			i++
			// 跳过包装命令的选项（含 -u NAME / -n 10 等带参形式）与赋值
			for i < len(tokens) {
				t := tokens[i]
				if isEnvAssignment(t) {
					i++
					continue
				}
				if strings.HasPrefix(t, "-") && t != "-" {
					i++
					if (t == "-u" || t == "-n" || t == "--unset" || t == "--nice" ||
						t == "-C" || t == "--chdir" || t == "-S") && i < len(tokens) {
						i++ // 该选项的参数不是命令名
					}
					continue
				}
				break
			}
			continue // 回到循环首，把第一个非选项 token 当命令位
		}
		return name
	}
	return ""
}

// commandPositions 返回一段命令中所有可作为命令位的程序名：
// 包装命令本身与其后实际启动的程序都要过 deny list。
func commandPositions(tokens []string) []string {
	var out []string
	for i := 0; i < len(tokens); {
		tok := tokens[i]
		if isEnvAssignment(tok) {
			i++
			continue
		}
		name := path.Base(tok)
		if !wrapperCommands[name] {
			out = append(out, name)
			break
		}
		out = append(out, name)
		i++
		for i < len(tokens) {
			t := tokens[i]
			if isEnvAssignment(t) {
				i++
				continue
			}
			if strings.HasPrefix(t, "-") && t != "-" {
				i++
				if (t == "-u" || t == "-n" || t == "--unset" || t == "--nice" ||
					t == "-C" || t == "--chdir" || t == "-S") && i < len(tokens) {
					i++
				}
				continue
			}
			break
		}
	}
	return out
}

// deniedCommand 判断已规整的命令名是否在 deny list（兼容 mkfs.ext4 变体）。
func deniedCommand(name string) string {
	if hardDeniedCommands[name] {
		return name
	}
	if strings.HasPrefix(name, "mkfs") {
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
		name := commandName(tokens)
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
// 判定前统一 Clean + 去尾部通配符/分隔符，让 `/../../`、`/./`、
// `C:\.\` 这类「规整后就是根/家目录」的写法无法绕过。
// 命中任一形态即置 rootTarget，配合递归+强制标志直接硬拒绝。
func isRootOrHomeTarget(f string) bool {
	switch f {
	case "~", "~/", `~\`, "~/*", `~\*`:
		return true
	}
	p := expandHome(f)
	if driveRootRe.MatchString(p) {
		return true
	}
	// 顶层通配（`/*`、`~/*`）等价于清空该目录内容，单独识别；
	// `/a/*` 之类子目录通配不在此列。
	wildcard := strings.HasSuffix(p, "*")
	base := strings.TrimRight(strings.TrimSuffix(p, "*"), `/\`)
	clean := filepath.Clean(base)
	if clean == "." || clean == "" || clean == string(filepath.Separator) {
		return true // Unix 根 / 或空路径
	}
	if len(clean) == 2 && clean[1] == ':' &&
		(clean[0] >= 'a' && clean[0] <= 'z' || clean[0] >= 'A' && clean[0] <= 'Z') {
		return true // Windows 盘符根（Clean 后形如 C:）
	}
	if !wildcard && driveRootRe.MatchString(clean) {
		return true
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	return strings.TrimRight(clean, `/\`) == strings.TrimRight(home, `/\`)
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
	return !workspace.PathInWorkspace(base, p)
}

// checkBashCommand 对 bash 命令做硬拒绝检查，返回 "" 放行、非空为拒绝原因。
// deny list 命令与 rm -rf 根目录/家目录出现即拒绝，不进入审批流程。
func checkBashCommand(cmd string) string {
	for _, seg := range bashSegments(cmd) {
		fields := shellTokens(seg)
		if len(fields) == 0 {
			continue
		}

		// 命令位判定：已展开 $()/反引号/-c 内联，再剥掉前导赋值与包装命令。
		// 只看首词会让 `env sudo shutdown` / `X=1 sudo shutdown` 绕过硬拒绝。
		for _, name := range commandPositions(fields) {
			if denied := deniedCommand(name); denied != "" {
				slog.Warn("blocked: command on deny list", "command", name)
				return "Permission denied: command '" + denied + "' is on the deny list"
			}
		}
		if commandName(fields) == "rm" && rmForcesRootHome(fields[1:]) {
			slog.Warn("blocked: rm -rf on root/home")
			return "Permission denied: rm -rf on root or home directory is forbidden"
		}
	}
	return ""
}

// rmForcesRootHome 判断 rm 的参数是否带递归+强制标志且目标为根目录/家目录。
// 标志按参数累加：`rm -r -f /` 与 `rm --recursive --force /` 与 `rm -rf /` 等价，
// 此前要求 -r 与 -f 落在同一个 token，分开写即可绕过。
func rmForcesRootHome(args []string) bool {
	recursive, force, rootTarget := false, false, false
	for _, f := range args {
		if f == "--" {
			continue
		}
		if strings.HasPrefix(f, "--") {
			switch f {
			case "--recursive":
				recursive = true
			case "--force":
				force = true
			}
			continue
		}
		if strings.HasPrefix(f, "-") {
			for _, r := range f[1:] {
				switch r {
				case 'r', 'R':
					recursive = true
				case 'f':
					force = true
				}
			}
			continue
		}
		if isRootOrHomeTarget(f) {
			rootTarget = true
		}
	}
	return recursive && force && rootTarget
}

// bashOutsideTargets 返回命令触及的工作区外绝对路径：cp/mv 的参数与重定向目标。
// 静态检查而非沙箱 —— cd 后的相对路径、解释器内联代码等无法覆盖。
func bashOutsideTargets(cmd, base string) []string {
	var out []string
	for _, seg := range bashSegments(cmd) {
		fields := shellTokens(seg)
		if len(fields) == 0 {
			continue
		}
		switch commandName(fields) {
		case "cp", "mv":
			for _, f := range fields[1:] {
				if outOfWorkspace(base, f) {
					out = append(out, f)
				}
			}
		}
		for i, f := range fields {
			if !strings.HasPrefix(f, ">") && !strings.HasPrefix(f, "2>") {
				continue
			}
			target := strings.TrimLeft(strings.TrimPrefix(f, "2"), ">")
			if target == "" && i+1 < len(fields) {
				target = fields[i+1]
			}
			// 常用无害目标不算越界
			if target == "/dev/null" || target == "NUL" || target == "&1" || target == "" {
				continue
			}
			if outOfWorkspace(base, target) {
				out = append(out, target)
			}
		}
	}
	return out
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
		slog.Info("hook: user prompt submit", "cwd", workspace.Cwd())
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
