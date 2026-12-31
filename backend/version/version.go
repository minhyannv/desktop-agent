// Package version 提供不依赖整数宽度的语义化版本比较。
package version

import "strings"

// Compare 比较两个版本号：a 小于 b 返回 -1，相等返回 0，大于返回 1。
// 忽略前缀 v/V、空白与构建元数据（+...），按语义化版本规则比较核心数字段与
// -pre 预发布后缀：1.2.3-beta < 1.2.3-rc1 < 1.2.3，同核心版本无后缀更大。
func Compare(a, b string) int {
	ac, ap := split(a)
	bc, bp := split(b)
	n := len(ac)
	if len(bc) > n {
		n = len(bc)
	}
	for i := 0; i < n; i++ {
		av, bv := "0", "0"
		if i < len(ac) {
			av = ac[i]
		}
		if i < len(bc) {
			bv = bc[i]
		}
		if cmp := compareNumeric(av, bv); cmp != 0 {
			return cmp
		}
	}
	switch {
	case len(ap) == 0 && len(bp) == 0:
		return 0
	case len(ap) == 0:
		return 1 // 正式版大于预发布版
	case len(bp) == 0:
		return -1
	}
	for i := 0; i < len(ap) && i < len(bp); i++ {
		if cmp := comparePrerelease(ap[i], bp[i]); cmp != 0 {
			return cmp
		}
	}
	switch {
	case len(ap) < len(bp):
		return -1
	case len(ap) > len(bp):
		return 1
	}
	return 0
}

// split 去掉版本号前缀、构建元数据与预发布后缀，返回核心数值段与预发布标识段。
func split(v string) (core []string, prerelease []string) {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	v = strings.TrimPrefix(v, "V")
	if idx := strings.IndexByte(v, '+'); idx >= 0 {
		v = v[:idx]
	}
	if idx := strings.IndexByte(v, '-'); idx >= 0 {
		pre := v[idx+1:]
		v = v[:idx]
		if pre != "" {
			for _, seg := range strings.Split(pre, ".") {
				if seg = strings.TrimSpace(seg); seg != "" {
					prerelease = append(prerelease, seg)
				}
			}
		}
	}
	if v == "" {
		return nil, prerelease
	}
	raw := strings.Split(v, ".")
	core = make([]string, 0, len(raw))
	for _, seg := range raw {
		core = append(core, numericPrefix(seg))
	}
	return core, prerelease
}

// comparePrerelease 比较两个预发布标识：纯数字按数值比较且小于非数字标识，
// 非数字按字典序比较（大小写不敏感）。
func comparePrerelease(a, b string) int {
	an, aNum := parseNonNegative(a)
	bn, bNum := parseNonNegative(b)
	switch {
	case aNum && bNum:
		return compareNumeric(an, bn)
	case aNum:
		return -1
	case bNum:
		return 1
	default:
		return strings.Compare(strings.ToLower(a), strings.ToLower(b))
	}
}

func parseNonNegative(s string) (string, bool) {
	if s == "" {
		return "", false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return "", false
		}
	}
	trimmed := strings.TrimLeft(s, "0")
	if trimmed == "" {
		return "0", true
	}
	return trimmed, true
}

// numericPrefix 提取段首连续数字并去掉多余前导零；无数字时返回 "0"。
func numericPrefix(seg string) string {
	end := 0
	for end < len(seg) && seg[end] >= '0' && seg[end] <= '9' {
		end++
	}
	if end == 0 {
		return "0"
	}
	digits := strings.TrimLeft(seg[:end], "0")
	if digits == "" {
		return "0"
	}
	return digits
}

// compareNumeric 比较两个非负十进制整数字符串，不受整数宽度限制。
func compareNumeric(a, b string) int {
	if len(a) != len(b) {
		if len(a) < len(b) {
			return -1
		}
		return 1
	}
	return strings.Compare(a, b)
}
