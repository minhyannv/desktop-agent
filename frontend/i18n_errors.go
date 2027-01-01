package frontend

import "desktop-agent/backend/errcode"

// trErr 把后端返回的错误转成当前界面语言文案：后端错误带结构化错误码时按码渲染，
// 其余错误（系统/第三方错误）保持原文，避免丢失诊断信息。nil 返回空串。
func trErr(err error) string {
	if err == nil {
		return ""
	}
	return errcode.Message(err, currentUILang())
}
