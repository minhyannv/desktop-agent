package frontend

import (
	"fmt"
	"strings"
	"sync/atomic"
)

// uiLang 保存当前界面语言（"zh" / "en"），供包级翻译函数 trText 读取；
// 默认空值按中文处理。只在 UI 主线程写入（启动恢复、配置同步与设置页切换）。
var uiLang atomic.Value // string

// normalizeLang 归一界面语言取值：仅 "en" 视为英文，其余（含空串）回退中文。
func normalizeLang(lang string) string {
	if strings.EqualFold(strings.TrimSpace(lang), "en") {
		return "en"
	}
	return "zh"
}

// setUILang 更新当前界面语言（启动恢复、配置同步与设置页切换调用）。
func setUILang(lang string) {
	uiLang.Store(normalizeLang(lang))
}

// currentUILang 返回当前界面语言（未设置时为 "zh"）。
func currentUILang() string {
	if v, ok := uiLang.Load().(string); ok && v != "" {
		return v
	}
	return "zh"
}

// trText 按当前界面语言翻译中文源文案：中文界面原样返回；英文界面查 i18nEN，
// 未收录时回退中文原文，保证新增界面不会出现空标签。
func trText(s string) string {
	if currentUILang() != "en" {
		return s
	}
	if v, ok := i18nEN[s]; ok {
		return v
	}
	return s
}

// trTextf 先翻译格式串再格式化，确保占位符顺序随英文译法一致。
func trTextf(format string, args ...any) string {
	return fmt.Sprintf(trText(format), args...)
}

// tr 按当前界面语言翻译静态文案（保留既有调用点形态）。
func (a *chatApp) tr(s string) string { return trText(s) }
