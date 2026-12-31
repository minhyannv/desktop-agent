package frontend

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// errRule 是一条后端错误翻译规则：re 匹配整条中文错误消息，en 是替换模板
// （$1、$2… 依次对应中文模板里的占位符）。
type errRule struct {
	re *regexp.Regexp
	en string
}

// errPlaceholder 匹配错误模板里的格式占位符（Go fmt 动词）；%% 不是占位符。
var errPlaceholder = regexp.MustCompile(`%[sdqvfw]`)

// errRules 由 backendErrEN 编译而来，进程生命周期内只读。
var errRules = buildErrRules(backendErrEN)

// buildErrRules 把中文错误模板表编译成锚定正则 + 英文替换模板。
// 规则按中文模板长度降序排列，避免泛化的短模板抢先匹配具体消息。
func buildErrRules(table map[string]string) []errRule {
	keys := make([]string, 0, len(table))
	for zh := range table {
		keys = append(keys, zh)
	}
	sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
	rules := make([]errRule, 0, len(keys))
	for _, zh := range keys {
		re := templateToRegex(zh)
		rules = append(rules, errRule{re: re, en: englishReplacement(table[zh])})
	}
	return rules
}

// templateToRegex 把中文错误模板转成整串匹配的正则：字面量转义，每个占位符捕获为 (.*)。
func templateToRegex(tpl string) *regexp.Regexp {
	var b strings.Builder
	b.WriteString("^")
	last := 0
	for _, loc := range errPlaceholder.FindAllStringIndex(tpl, -1) {
		b.WriteString(regexp.QuoteMeta(unescapePercent(tpl[last:loc[0]])))
		b.WriteString("(.*)")
		last = loc[1]
	}
	b.WriteString(regexp.QuoteMeta(unescapePercent(tpl[last:])))
	b.WriteString("$")
	return regexp.MustCompile(b.String())
}

// englishReplacement 把英文模板里的占位符按顺序换成 $1、$2…，供 ReplaceAllString 使用。
func englishReplacement(en string) string {
	var b strings.Builder
	last := 0
	n := 0
	for _, loc := range errPlaceholder.FindAllStringIndex(en, -1) {
		b.WriteString(unescapePercent(en[last:loc[0]]))
		n++
		b.WriteString("$")
		b.WriteString(strconv.Itoa(n))
		last = loc[1]
	}
	b.WriteString(unescapePercent(en[last:]))
	return b.String()
}

// unescapePercent 把模板中转义写法的 %% 还原为单个 %（fmt 输出即如此）。
func unescapePercent(s string) string {
	return strings.ReplaceAll(s, "%%", "%")
}

// trErr 把后端返回的错误转成当前界面语言文案：中文界面原样返回；
// 英文界面按 backendErrEN 模板翻译，未收录的（多为系统/第三方错误）保持原文，
// 不丢诊断信息。nil 返回空串，调用方可直接拼接。
func trErr(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if currentUILang() != "en" {
		return msg
	}
	return translateBackendErr(msg)
}

// translateBackendErr 在英文界面下翻译一条后端错误消息；无规则命中时返回原文。
func translateBackendErr(msg string) string {
	for _, r := range errRules {
		if r.re.MatchString(msg) {
			return r.re.ReplaceAllString(msg, r.en)
		}
	}
	return msg
}
