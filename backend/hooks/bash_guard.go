package hooks

// bash 命令静态分析：硬拒绝 deny list、rm -rf 根/家目录检查、命令替换与
// 解释器内联展开、越界目标提取。纯字符串逻辑，不依赖 HookSystem。

import (
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	logkit "desktop-agent/backend/logger"
	"desktop-agent/backend/workspace"
)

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
// 等内联命令，避免 $() 与解释器内联绕过硬拒绝。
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

// splitShellControl 按 shell 控制符切分，忽略引号与 $() 内的分隔符。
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

// isRootOrHomeTarget 判断 rm 的目标 token 是否指向根目录或家目录。
// 判定前统一 Clean 并去尾部通配符/分隔符，覆盖 ~ 原始形态与展开形态、Unix 根与盘符根。
// 命中即置 rootTarget，配合递归与强制标志直接硬拒绝。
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
func checkBashCommand(cmd string, loggers ...*slog.Logger) string {
	log := logkit.Or(loggers...)
	for _, seg := range bashSegments(cmd) {
		fields := shellTokens(seg)
		if len(fields) == 0 {
			continue
		}

		// 命令位判定：已展开 $()/反引号/-c 内联，再剥掉前导赋值与包装命令。
		// 只看首词会让 `env sudo shutdown` / `X=1 sudo shutdown` 绕过硬拒绝。
		for _, name := range commandPositions(fields) {
			if denied := deniedCommand(name); denied != "" {
				log.Warn("blocked: command on deny list", "command", name)
				return "Permission denied: command '" + denied + "' is on the deny list"
			}
		}
		if commandName(fields) == "rm" && rmForcesRootHome(fields[1:]) {
			log.Warn("blocked: rm -rf on root/home")
			return "Permission denied: rm -rf on root or home directory is forbidden"
		}
	}
	return ""
}

// rmForcesRootHome 判断 rm 的参数是否带递归与强制标志且目标为根目录/家目录。
// 标志按参数累加，rm -r -f /、rm --recursive --force / 与 rm -rf / 等价。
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
