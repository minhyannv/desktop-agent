// Package errcode 定义后端返回给界面的结构化错误码及中英文模板。
// 后端只构造带 Code 的错误，前端按当前界面语言渲染，不依赖对中文文案做正则匹配。
package errcode

import (
	"errors"
	"fmt"
	"strings"
)

// Code 是稳定错误标识；文案可调整，Code 不应随文案变化。
type Code string

// message 是一种错误码的中英文模板，%w 表示可包装的下层错误（与 fmt.Errorf 一致）。
type message struct {
	zh string
	en string
}

// Error 是带错误码的结构化错误；Error() 返回中文渲染结果，保持对模型与日志的可读性。
type Error struct {
	code    Code
	args    []any
	cause   error
	literal bool // New 创建：模板按字面返回，不做 fmt 格式化（与 errors.New 一致）
}

// New 创建一个无格式化参数的错误码错误；模板按字面返回（与 errors.New 一致）。
func New(code Code) *Error {
	return &Error{code: code, literal: true}
}

// Errorf 创建带格式化参数的错误码错误；模板中的 %w 与 fmt.Errorf 一样会包装下层错误，
// 其余占位符按 fmt.Sprintf 规则格式化。
func Errorf(code Code, args ...any) *Error {
	e := &Error{code: code, args: append([]any(nil), args...)}
	if msg, ok := catalog[code]; ok {
		for i, verb := range templateVerbs(msg.zh) {
			if verb == 'w' && i < len(args) {
				if err, ok := args[i].(error); ok {
					e.cause = err
				}
			}
		}
	}
	return e
}

// Code 返回错误码。
func (e *Error) Code() Code {
	if e == nil {
		return ""
	}
	return e.code
}

// Error 返回中文渲染结果。
func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return e.Localize("zh")
}

// Unwrap 返回 %w 包装的下层错误，支持 errors.Is / errors.As。
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

// Localize 按语言渲染错误：lang 为 "en" 时使用英文模板，其余使用中文模板。
func (e *Error) Localize(lang string) string {
	if e == nil {
		return ""
	}
	msg, ok := catalog[e.code]
	if !ok {
		return string(e.code)
	}
	tpl := msg.zh
	if lang == "en" {
		tpl = msg.en
	}
	if e.literal {
		return tpl
	}
	args := make([]any, len(e.args))
	for i, arg := range e.args {
		if err, ok := arg.(error); ok {
			args[i] = Message(err, lang)
		} else {
			args[i] = arg
		}
	}
	return fmt.Sprintf(wrapVerbAsValue(tpl), args...)
}

// Message 返回错误的本地化文案；非错误码错误保持原样，避免丢失第三方诊断信息。
// 对 fmt.Errorf 等包装过的错误码会递归本地化内层错误，并保留外层诊断前缀。
func Message(err error, lang string) string {
	if err == nil {
		return ""
	}
	var ce *Error
	if errors.As(err, &ce) && err.Error() == ce.Error() {
		return ce.Localize(lang)
	}
	raw := err.Error()
	if uw, ok := err.(interface{ Unwrap() error }); ok {
		if inner := uw.Unwrap(); inner != nil {
			innerRaw := inner.Error()
			localized := Message(inner, lang)
			if localized != innerRaw {
				if raw == innerRaw {
					return localized
				}
				if strings.Contains(raw, innerRaw) {
					return strings.Replace(raw, innerRaw, localized, 1)
				}
			}
		}
	}
	if uw, ok := err.(interface{ Unwrap() []error }); ok {
		out := raw
		for _, inner := range uw.Unwrap() {
			if inner == nil {
				continue
			}
			innerRaw := inner.Error()
			localized := Message(inner, lang)
			if localized != innerRaw {
				out = strings.ReplaceAll(out, innerRaw, localized)
			}
		}
		return out
	}
	return raw
}

// templateVerbs 返回模板中每个 fmt 占位符的动词字符（按参数顺序，%% 不计）。
// 目录中的模板只使用顺序占位符（不含显式索引与 * 宽度），测试会守护这个约定。
func templateVerbs(tpl string) []byte {
	var verbs []byte
	for i := 0; i < len(tpl); {
		if tpl[i] != '%' {
			i++
			continue
		}
		if i+1 < len(tpl) && tpl[i+1] == '%' {
			i += 2
			continue
		}
		j := scanDirective(tpl, i)
		if j < 0 {
			i++
			continue
		}
		verbs = append(verbs, tpl[j-1])
		i = j
	}
	return verbs
}

// wrapVerbAsValue 把模板中的 %w 改成 %v：fmt.Sprintf 不支持 %w，渲染时按普通值格式化。
func wrapVerbAsValue(tpl string) string {
	if !strings.Contains(tpl, "%") {
		return tpl
	}
	var b strings.Builder
	for i := 0; i < len(tpl); {
		if tpl[i] != '%' {
			b.WriteByte(tpl[i])
			i++
			continue
		}
		if i+1 < len(tpl) && tpl[i+1] == '%' {
			b.WriteString("%%")
			i += 2
			continue
		}
		end := scanDirective(tpl, i)
		if end < 0 {
			b.WriteByte(tpl[i])
			i++
			continue
		}
		if tpl[end-1] == 'w' {
			b.WriteString(tpl[i : end-1])
			b.WriteByte('v')
		} else {
			b.WriteString(tpl[i:end])
		}
		i = end
	}
	return b.String()
}

// scanDirective 从 i 处的 '%' 开始扫描一个 fmt 指令，返回指令结束后的下一个字节下标；
// 非法或不完整指令返回 -1。
func scanDirective(tpl string, i int) int {
	j := i + 1
	for j < len(tpl) && strings.ContainsRune("+-+# 0", rune(tpl[j])) {
		j++
	}
	for j < len(tpl) && tpl[j] >= '0' && tpl[j] <= '9' {
		j++
	}
	if j < len(tpl) && tpl[j] == '.' {
		j++
		for j < len(tpl) && tpl[j] >= '0' && tpl[j] <= '9' {
			j++
		}
	}
	if j >= len(tpl) || !((tpl[j] >= 'a' && tpl[j] <= 'z') || (tpl[j] >= 'A' && tpl[j] <= 'Z')) {
		return -1
	}
	return j + 1
}
