package hooks

// bash 命令静态分析：硬拒绝 deny list、rm -rf 根/家目录检查、命令替换与
// 解释器内联展开、越界目标提取。纯字符串逻辑，不依赖 HookSystem。

import (
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"unicode"

	logkit "desktop-agent/backend/logger"
	"desktop-agent/backend/workspace"
)

// wrapperSpec 描述一个「包装命令」：自身不产生副作用，真正的程序在它后面。
// optsWithArg 是必须连同下一个 token 一起跳过的选项；positional 是命令位之前
// 还要跳过的位置参数个数（如 timeout 的时长）。
type wrapperSpec struct {
	optsWithArg map[string]bool
	positional  int
}

var (
	// 硬拒绝命令：出现即拒绝，不进入用户确认流程。
	hardDeniedCommands = map[string]bool{
		"sudo": true, "shutdown": true, "reboot": true,
		"dd": true, "fdisk": true,
	}
	// 这些解释器的 -c 参数按 shell 继续展开。
	shellInterpreters = map[string]bool{"sh": true, "bash": true, "zsh": true, "dash": true}
	// Windows shell 解释器：cmd 用 /c、/k，PowerShell 用 -Command/-c 传入内联命令，
	// 内联命令同样按 shell 语法继续检查（重定向目标、deny 命令等）。
	windowsShellInterpreters = map[string]bool{"cmd": true, "powershell": true, "pwsh": true}
	// 这些解释器的 -c 参数是代码，提取其中的引号字符串继续检查。
	codeInterpreters = map[string]bool{
		"python": true, "python3": true, "node": true, "perl": true,
		"ruby": true, "php": true,
	}
	// 包装命令不改变「实际被启动的程序」：剥掉它们才能拿到真正的命令名，
	// 否则「timeout 1 sudo shutdown」之类可以绕过 deny list 与 rm 根目录保护。
	wrapperCommands = map[string]wrapperSpec{
		"env":     {optsWithArg: optionSet("-u", "--unset", "-C", "--chdir")},
		"command": {},
		"builtin": {},
		"nice":    {optsWithArg: optionSet("-n", "--adjustment")},
		"nohup":   {},
		"time":    {optsWithArg: optionSet("-f", "--format", "-o", "--output")},
		"exec":    {optsWithArg: optionSet("-a")},
		"xargs":   {optsWithArg: optionSet("-I", "-L", "-n", "-P", "-s", "-d", "-E", "-a")},
		"timeout": {optsWithArg: optionSet("-s", "--signal", "-k", "--kill-after"), positional: 1},
		"setsid":  {},
		"stdbuf":  {optsWithArg: optionSet("-i", "-o", "-e")},
	}
)

// optionSet 把选项名列表转成集合，用于 wrapperSpec.optsWithArg。
func optionSet(names ...string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, n := range names {
		set[n] = true
	}
	return set
}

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

// cleanShellGrouping 去掉 shell 分组符（(、{、! 与 )}），但保留变量展开
// ${HOME} / $(...) 的花括号/圆括号，避免把变量名截断。
func cleanShellGrouping(tok string) string {
	tok = strings.TrimLeft(tok, "({!")
	if strings.Contains(tok, "${") || strings.HasPrefix(tok, "$(") {
		return strings.TrimRight(tok, ")")
	}
	return strings.TrimRight(tok, ")}")
}

// unwrapCommand 剥掉命令列前导的环境变量赋值与包装命令，返回：
// 依次遇到的包装命令名、实际启动的程序名、该命令的参数。
// 返回空程序名表示整段只有包装命令/赋值（没有可执行目标）。
func unwrapCommand(tokens []string) (wrappers []string, cmd string, args []string) {
	// 去掉 shell 分组/保留字包装符（(rm ...)、{ rm ...; }、! rm ...）与子句尾部右括号，
	// 否则命令名会变成 "(rm" / "{" / "rm)" 从而绕过命令位判定。
	for i := range tokens {
		tokens[i] = cleanShellGrouping(tokens[i])
	}
	for i := 0; i < len(tokens); {
		tok := tokens[i]
		if tok == "" || tok == "{" || tok == "}" || tok == "(" || tok == ")" || tok == "!" {
			i++
			continue
		}
		if isEnvAssignment(tok) {
			i++
			continue
		}
		// 命令名剥掉反斜杠：`\rm`、`\sudo`、`/bin/\rm` 在 shell 里就是 rm/sudo。
		name := path.Base(strings.ReplaceAll(tok, `\`, ""))
		spec, ok := wrapperCommands[name]
		if !ok {
			return wrappers, name, tokens[i+1:]
		}
		wrappers = append(wrappers, name)
		// GNU env 的 -S/--split-string 会把参数再拆成一条命令行执行，
		// 必须先展开成独立 token 才能看到真正被启动的程序。
		if name == "env" {
			if expanded, ok := expandEnvSplit(tokens[i+1:]); ok {
				tokens, i = expanded, 0
				continue
			}
		}
		i = skipWrapperArgs(tokens, i+1, spec)
	}
	return wrappers, "", nil
}

// skipWrapperArgs 跳过包装命令的选项（含带参选项）与保留位置参数，
// 返回其后第一个命令位 token 的下标。
func skipWrapperArgs(tokens []string, i int, spec wrapperSpec) int {
	positional := spec.positional
	for ; i < len(tokens); i++ {
		t := tokens[i]
		switch {
		case isEnvAssignment(t):
		case strings.HasPrefix(t, "-") && t != "-":
			if !strings.Contains(t, "=") && spec.optsWithArg[t] {
				i++ // 该选项的参数不是命令名
			}
		case positional > 0:
			positional--
		default:
			return i
		}
	}
	return i
}

// expandEnvSplit 在 env 参数中寻找 -S/--split-string 并展开为 token 序列。
// 返回的切片是「拆分出的命令 token + 原 -S 之后的其余参数」。
func expandEnvSplit(tokens []string) ([]string, bool) {
	envArgOpts := optionSet("-u", "--unset", "-C", "--chdir")
	for i := 0; i < len(tokens); i++ {
		t := tokens[i]
		switch {
		case isEnvAssignment(t):
		case t == "-S" || t == "--split-string":
			if i+1 >= len(tokens) {
				return nil, false
			}
			return append(shellTokens(tokens[i+1]), tokens[i+2:]...), true
		case strings.HasPrefix(t, "--split-string="):
			return append(shellTokens(strings.TrimPrefix(t, "--split-string=")), tokens[i+1:]...), true
		case envArgOpts[t]:
			if i+1 < len(tokens) {
				i++ // 选项参数（变量名/目录）不是命令
			}
		case strings.HasPrefix(t, "-") && t != "-":
		default:
			return nil, false
		}
	}
	return nil, false
}

// deniedCommand 判断已规整的命令名是否在 deny list（识别 mkfs.ext4 变体）。
func deniedCommand(name string) string {
	if hardDeniedCommands[name] {
		return name
	}
	if strings.HasPrefix(name, "mkfs") {
		return "mkfs"
	}
	return ""
}

// interpreterInlineFlag 报告选项 token 是否为解释器的内联代码选项。
// shell 解释器支持组合短选项（bash -lc、sh -ec：同时含 -c 与 -l/-e）；
// cmd 支持 /c、/k，PowerShell 支持 -Command / -c（大小写不敏感）；
// 其余代码解释器按精确 -c 判定，避免误伤普通参数。
func interpreterInlineFlag(name, tok string) bool {
	if windowsShellInterpreters[name] {
		switch name {
		case "cmd":
			return strings.EqualFold(tok, "/c") || strings.EqualFold(tok, "/k")
		default:
			return strings.EqualFold(tok, "-command") || strings.EqualFold(tok, "-c")
		}
	}
	if tok == "-c" {
		return true
	}
	if !shellInterpreters[name] || !strings.HasPrefix(tok, "-") || strings.HasPrefix(tok, "--") || len(tok) < 2 {
		return false
	}
	return strings.ContainsRune(tok[1:], 'c')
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
		_, name, _ := unwrapCommand(tokens)
		for i, tok := range tokens {
			if !interpreterInlineFlag(name, tok) || i+1 >= len(tokens) {
				continue
			}
			switch {
			case shellInterpreters[name]:
				segs = append(segs, bashSegments(tokens[i+1])...)
			case windowsShellInterpreters[name]:
				// cmd /c、powershell -Command 后接完整命令行：拼回后递归展开，
				// 使其中内联的重定向目标、deny 命令同样进入静态检查。
				segs = append(segs, bashSegments(strings.Join(tokens[i+1:], " "))...)
			case codeInterpreters[name]:
				// 代码里的引号串既逐个检查（单条 os.system('sudo ...')），
				// 也拼成一行检查（subprocess.run(["rm", "-rf", "/"]) 的数组参数
				// 拆开后每段都不完整，拼回去才命中 rm 根目录硬拒绝）。
				quoted := codeQuotedStrings(tokens[i+1])
				segs = append(segs, quoted...)
				if len(quoted) > 1 {
					segs = append(segs, strings.Join(quoted, " "))
				}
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
// 引号本身剥掉，便于准确拿到 -c 后面的整段参数。反斜杠不做转义处理：
// Windows 原生路径（C:\Users\...）里的反斜杠必须原样保留，命令名里的
// 反斜杠逃逸（\rm / \sudo）在 commandName 判定处单独剥掉。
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

// expandHomeEnv 展开 $HOME 与 ${HOME}（后接变量字符时不替换，避免误改 $HOMELESS）。
func expandHomeEnv(p string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	p = strings.ReplaceAll(p, "${HOME}", home)
	for {
		idx := strings.Index(p, "$HOME")
		if idx < 0 {
			break
		}
		end := idx + len("$HOME")
		if end < len(p) {
			c := p[end]
			if c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
				break // 变量名尚未结束（$HOME_DIR 等）
			}
		}
		p = p[:idx] + home + p[end:]
	}
	return p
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

// msysToWindows 把 POSIX 风格的盘符路径规范为 C:/...（仅 Windows 生效），同时覆盖：
//   - Git Bash / MSYS 的 /c/...、/c（bash 工具在 Windows 上优先解析到 Git Bash）
//   - WSL 挂载盘的 /mnt/c/...、/mnt/c（用户手动配置 WSL bash 时）
//
// Windows 上 filepath.IsAbs("/c/x") 为 false、filepath.Clean("/c/*") 也不是盘符根，
// 不转换会让这些路径同时绕过根目录保护与越界判定。
func msysToWindows(p string) string {
	if runtime.GOOS != "windows" || len(p) < 2 || p[0] != '/' || p[1] == '/' {
		return p
	}
	if strings.HasPrefix(p, "/mnt/") {
		rest := p[len("/mnt/"):]
		if len(rest) >= 1 && isDriveLetter(rest[0]) && (len(rest) == 1 || rest[1] == '/') {
			tail := ""
			if len(rest) > 2 {
				tail = rest[2:]
			}
			return strings.ToUpper(string(rest[0])) + ":/" + tail
		}
		return p
	}
	drive := p[1]
	if !isDriveLetter(drive) || len(p) > 2 && p[2] != '/' {
		return p
	}
	rest := ""
	if len(p) > 3 {
		rest = p[3:]
	}
	return strings.ToUpper(string(drive)) + ":/" + rest
}

// isDriveLetter 判断字节是否为 ASCII 盘符字母。
func isDriveLetter(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

// isRootOrHomeTarget 判断 rm 的目标 token 是否指向根目录或家目录。
// 判定前统一 Clean 并去尾部通配符/分隔符，覆盖 ~ 原始形态与展开形态、Unix 根、
// 盘符根与 Windows 下 Git Bash 的 /c/... 写法。
// 命中即置 rootTarget，配合递归与强制标志直接硬拒绝。
func isRootOrHomeTarget(f string) bool {
	p := expandHomeEnv(f)
	switch p {
	case "~", "~/", `~\`, "~/*", `~\*`:
		return true
	}
	p = msysToWindows(expandHome(p))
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
	return strings.EqualFold(strings.TrimRight(clean, `/\`), strings.TrimRight(home, `/\`))
}

// outOfWorkspace 判断路径是否为指向工作区外的绝对路径（~ 展开后判定）。
// 相对路径跟随 shell 的 cd，无法静态判定，返回 false（保守放行给后续绊线或自然执行）。
func outOfWorkspace(base, p string) bool {
	if p == "" {
		return false
	}
	p = msysToWindows(expandHome(expandHomeEnv(p)))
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
		// 包装命令自身与真正的程序都要过 deny list。
		wrappers, name, args := unwrapCommand(fields)
		for _, candidate := range append(wrappers, name) {
			if denied := deniedCommand(candidate); denied != "" {
				log.Warn("blocked: command on deny list", "command", denied)
				return "Permission denied: command '" + denied + "' is on the deny list"
			}
		}
		if name == "rm" && rmForcesRootHome(args) {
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
	add := func(p string) {
		if outOfWorkspace(base, p) {
			out = append(out, p)
		}
	}
	for _, seg := range bashSegments(cmd) {
		fields := shellTokens(seg)
		if len(fields) == 0 {
			continue
		}
		_, name, args := unwrapCommand(fields)
		if name == "cp" || name == "mv" {
			for i := 0; i < len(args); i++ {
				f := args[i]
				switch {
				case f == "-t" || f == "--target-directory":
					if i+1 < len(args) {
						i++
						add(args[i])
					}
				case strings.HasPrefix(f, "--target-directory="):
					add(strings.TrimPrefix(f, "--target-directory="))
				case strings.HasPrefix(f, "-t") && len(f) > 2:
					add(f[2:])
				default:
					add(f)
				}
			}
		}
		for _, target := range redirectTargetsInSegment(seg) {
			if target == "" || target == "/dev/null" || target == "NUL" ||
				target == "&1" || target == "&2" {
				continue // 常用无害目标
			}
			add(target)
		}
	}
	return out
}

// redirectTargetsInSegment 从原始命令段中提取全部输出重定向目标，支持无空格写法
// （hi>/etc/passwd、2>/tmp/x）并跳过引号内的 >；保留带引号目标的完整路径。
// 反斜杠不做转义处理（与 shellTokens 口径一致），以保留 Windows 路径。
func redirectTargetsInSegment(seg string) []string {
	var out []string
	var quote byte
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' || c == '`' {
			quote = c
			continue
		}
		if c != '>' {
			continue
		}
		j := i + 1
		if j < len(seg) && (seg[j] == '>' || seg[j] == '|') {
			j++
		}
		for j < len(seg) && (seg[j] == ' ' || seg[j] == '\t') {
			j++
		}
		if j >= len(seg) {
			out = append(out, "")
			break
		}
		if seg[j] == '&' {
			if j+1 < len(seg) && (seg[j+1] >= '0' && seg[j+1] <= '9' || seg[j+1] == '-') {
				// fd 复制（>&1 / >&2 / >&-）不是文件路径。
				j += 2
				for j < len(seg) && !isShellWordEnd(seg[j]) {
					j++
				}
				i = j - 1
				continue
			}
			j++ // >&file：去掉 & 后取文件路径
		}
		target, next := readRedirectWord(seg, j)
		out = append(out, target)
		i = next - 1
	}
	return out
}

func isShellWordEnd(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\r', ';', '|', '&', '(', ')', '<', '>':
		return true
	}
	return false
}

// readRedirectWord 读取重定向目标词（支持引号包裹空格），返回去引号后的目标与下一位置。
// 反斜杠不做转义处理（与 shellTokens 口径一致）：Windows/Git Bash 路径里的 \ 必须保留，
// 否则 "C:\Users\..." 会被吞成 "C:Users..."，IsAbs 判假后绕过越界检查。
func readRedirectWord(s string, start int) (string, int) {
	var b strings.Builder
	var quote byte
	i := start
	for ; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
				continue
			}
			b.WriteByte(c)
			continue
		}
		if c == '\'' || c == '"' || c == '`' {
			quote = c
			continue
		}
		if isShellWordEnd(c) {
			break
		}
		b.WriteByte(c)
	}
	return b.String(), i
}

// redirectTarget 解析输出重定向 token（>、>>、2>、1>、&>、>&、>|），返回目标路径。
// 目标为空（如 `echo x > out` 的 `>`）时由调用方取下一个 token。
// 含 > 但不是重定向的普通词（如 `a>b`、引号内文本）返回 ok=false。
func redirectTarget(f string) (string, bool) {
	idx := strings.IndexByte(f, '>')
	if idx < 0 {
		return "", false
	}
	prefix := f[:idx]
	if prefix != "" && prefix != "&" && !allDigits(prefix) {
		return "", false
	}
	target := f[idx+1:]
	target = strings.TrimLeft(target, ">")   // >> 追加
	target = strings.TrimPrefix(target, "|") // >| 覆盖
	return target, true
}

// allDigits 报告 s 非空且全为 ASCII 数字（重定向前的 fd 编号，如 2>、1>）。
func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
