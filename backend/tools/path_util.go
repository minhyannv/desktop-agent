package tools

// 路径安全工具函数

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// safePath 将路径解析为工作区内绝对路径，阻止路径逃逸（含符号链接逃逸）。
// 校验分两步：
//  1. 词法检查：绝对路径不得拼接到工作区下（filepath.Join 会把 C:\x 变成
//     workDir\C:\x 的伪路径，令越界检查失效），仅允许落在工作区内的绝对路径；
//  2. 物理检查：把路径里已存在的最长祖先做 EvalSymlinks，解析出的真实路径
//     仍必须落在工作区的真实路径内。否则「workspace/link -> /etc」这类软链接
//     可以骗过词法检查，让读写落到工作区外。
//
// 返回解析后的真实绝对路径：后续 IO 不再经过原链接，避免检查与打开之间
// 链接被替换（TOCTOU）。目标不存在时，不存在的尾段按原名拼接保留。
func safePath(workDir, p string) (string, error) {
	base, err := filepath.Abs(workDir)
	if err != nil {
		return "", err
	}
	abs, err := resolveInWorkspace(base, p)
	if err != nil {
		return "", err
	}
	if !withinWorkspace(base, abs) {
		return "", fmt.Errorf("path escapes workspace: %s", p)
	}

	realBase := base
	if resolved, err := filepath.EvalSymlinks(base); err == nil {
		realBase = resolved
	}
	real, err := resolveExistingSymlinks(abs)
	if err != nil {
		return "", err
	}
	if !withinWorkspace(realBase, real) {
		return "", fmt.Errorf("path escapes workspace via symlink: %s", p)
	}
	return real, nil
}

// resolveInWorkspace 解析路径：绝对路径直接清洗，相对路径以 base 解析。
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
				return "", fmt.Errorf("resolve symlink %s: %w", cur, err)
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

// withinWorkspace 判断 target 是否在 root 内。
// 精确判断而非 HasPrefix("..")，否则 "..config" 这类
// 合法文件名会被误判成逃逸。
func withinWorkspace(root, target string) bool {
	_, ok := workspaceRel(root, target)
	return ok
}

// workspaceRel 返回 target 相对 root 的路径及是否在 root 内：
// rel 不能是 ".."、以 "../" 开头，或仍是另一个绝对路径。
// 越界时 ok 为 false，rel 为空。
func workspaceRel(root, target string) (string, bool) {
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
	_, err := safePath(workDir, p)
	return err == nil
}
