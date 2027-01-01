package workspace

import (
	"os"
	"path/filepath"
	"strings"

	"desktop-agent/backend/errcode"
)

// Cwd 返回当前工作目录，失败时回退为 "."。
func Cwd() string {
	dir, err := os.Getwd()
	if err != nil {
		return "."
	}
	return dir
}

// SafePath 将路径解析为工作区内绝对路径，阻止路径逃逸（含符号链接逃逸）。
// 先做词法检查，绝对路径只接受落在工作区内的；再做物理检查，已存在祖先解析符号链接后仍须在工作区内。
// 返回真实绝对路径，后续 IO 不经原链接，避免检查与打开之间链接被替换（TOCTOU）。
// 目标不存在时，不存在的尾段按原名拼接保留。
func SafePath(workDir, p string) (string, error) {
	return resolvePath(workDir, p, false)
}

// ResolvePath 解析路径为真实绝对路径，规则同 SafePath，allowOutside 为 true 时不限制在工作区内。
// 符号链接照常解析，后续 IO 仍直接走真实路径以规避 TOCTOU。
func ResolvePath(workDir, p string, allowOutside bool) (string, error) {
	return resolvePath(workDir, p, allowOutside)
}

// resolvePath 是 SafePath / ResolvePath 的共同实现（见 SafePath 的校验说明）。
func resolvePath(workDir, p string, allowOutside bool) (string, error) {
	base, err := filepath.Abs(workDir)
	if err != nil {
		return "", err
	}
	abs, err := resolveInWorkspace(base, p)
	if err != nil {
		return "", err
	}
	if !allowOutside && !withinWorkspace(base, abs) {
		return "", errcode.Errorf(errcode.ErrPathEscapesWorkspace, p)
	}
	realBase := base
	if resolved, err := filepath.EvalSymlinks(base); err == nil {
		realBase = resolved
	}
	// 逐段链接检查：EvalSymlinks 对 Windows junction 不可靠（对链接本身原样
	// 返回、穿过时报错），只靠物理检查会让 workspace/lnk -> 外部目录 的
	// 写新文件落到工作区外且不触发越界审批。这里用 Readlink 逐段解析链接
	// 目标，工作区内部链接照常放行，逃逸的一律按软链接逃逸拒绝。
	// 逐段解析从 realBase 起步：工作区根自身可能穿过系统链接（如 macOS
	// /var → /private/var），从词法 base 起步得到的路径与 realBase 不同源，
	// 会把工作区内部链接误判成逃逸。
	if !allowOutside && HasLinkComponent(base, abs) {
		linked, ok := resolveLinkSegments(realBase, abs, base)
		if !ok || !withinWorkspace(realBase, linked) {
			return "", errcode.Errorf(errcode.ErrPathEscapesWorkspaceViaSymlink, p)
		}
	}

	real, err := resolveExistingSymlinks(abs)
	if err != nil {
		return "", err
	}
	if !allowOutside && !withinWorkspace(realBase, real) {
		return "", errcode.Errorf(errcode.ErrPathEscapesWorkspaceViaSymlink, p)
	}
	return real, nil
}

// resolveInWorkspace 解析路径，绝对路径直接清洗，相对路径以 base 解析。
func resolveInWorkspace(base, p string) (string, error) {
	if filepath.IsAbs(p) {
		return filepath.Clean(p), nil
	}
	return filepath.Abs(filepath.Join(base, p))
}

// resolveExistingSymlinks 从目标路径逐级向上找到第一个存在的祖先，解析它的
// 符号链接，再把不存在的尾段原样拼回去。目标本身不存在时 EvalSymlinks 会
// 直接报错，所以必须自己找祖先（写新文件的场景）。
func resolveExistingSymlinks(abs string) (string, error) {
	cur := abs
	var tail []string
	for {
		if _, err := os.Lstat(cur); err == nil {
			real, err := filepath.EvalSymlinks(cur)
			if err != nil {
				return "", errcode.Errorf(errcode.ErrFailedToResolveSymlink, cur, err)
			}
			for i := len(tail) - 1; i >= 0; i-- {
				real = filepath.Join(real, tail[i])
			}
			return real, nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.Clean(abs), nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

// resolveLinkSegments 逐段用 Readlink 解析目标路径上的链接，返回真实路径。
// 相对路径从 lexicalRoot 求得，逐段链接解析从 realRoot（已解析系统链接的
// 工作区根）起步，避免根路径本身穿过系统链接时结果与 realRoot 不同源。
// 对 junction 同样能读出目标，无法判定（词法越界、循环、超过 16 段链接）时 ok=false，由调用方按越界处理。
func resolveLinkSegments(realRoot, target, lexicalRoot string) (string, bool) {
	rel, ok := WorkspaceRel(lexicalRoot, target)
	if !ok {
		return "", false
	}
	if rel == "." {
		return realRoot, true
	}
	dir := realRoot
	redirects := 0
	for _, seg := range strings.Split(rel, string(filepath.Separator)) {
		dir = filepath.Join(dir, seg)
		dest, err := os.Readlink(dir)
		if err != nil {
			continue // 普通目录、文件段。
		}
		redirects++
		if redirects > 16 {
			return "", false // 链接环、嵌套过深。
		}
		if !filepath.IsAbs(dest) {
			dest = filepath.Join(filepath.Dir(dir), dest)
		}
		dir = filepath.Clean(dest)
	}
	// 链接目标可能是穿过系统链接的词法路径（如 macOS 下链接到 /var/...），
	// 比较前统一解析到真实路径。
	if resolved, err := resolveExistingSymlinks(dir); err == nil {
		dir = resolved
	}
	return dir, true
}

// withinWorkspace 判断 target 是否在 root 内。
// 精确判断而非 HasPrefix("..")，否则 "..config" 这类
// 合法文件名会被误判成逃逸。
func withinWorkspace(root, target string) bool {
	_, ok := WorkspaceRel(root, target)
	return ok
}

// WorkspaceRel 返回 target 相对 root 的路径及是否在 root 内，rel 不能是 ".."、以 "../" 开头或仍是绝对路径。
// 越界时 ok 为 false，rel 为空。
func WorkspaceRel(root, target string) (string, bool) {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return "", false
	}
	if filepath.IsAbs(rel) {
		return "", false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}

// PathInWorkspace 检查路径是否在工作区内。
func PathInWorkspace(workDir, p string) bool {
	_, err := SafePath(workDir, p)
	return err == nil
}

// HasLinkComponent 报告 root 到 target 的路径上（含 target，不含 root）是否存在链接段。
// 逐段用 os.Readlink 判定，它对符号链接与 Windows junction 语义一致，EvalSymlinks 对 junction 不可靠。
// Readlink 成功即该段是链接，target 在词法上不在 root 内时也报告 true。
func HasLinkComponent(root, target string) bool {
	rel, ok := WorkspaceRel(root, target)
	if !ok {
		return true
	}
	if rel == "." {
		return false // target 就是 root，不含任何路径段。
	}
	dir := root
	for _, seg := range strings.Split(rel, string(filepath.Separator)) {
		dir = filepath.Join(dir, seg)
		if _, err := os.Readlink(dir); err == nil {
			return true
		}
	}
	return false
}
