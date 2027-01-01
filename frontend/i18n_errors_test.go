package frontend

import (
	"errors"
	"fmt"
	"testing"

	"desktop-agent/backend/errcode"
)

var errTestBusy = errcode.New(errcode.ErrThePreviousTurnIsStillRunningOrTheAppIsShuttingDownPleaseTryAgainLater)

func TestTrErrBehavior(t *testing.T) {
	t.Cleanup(func() { setUILang("zh") })

	setUILang("zh")
	if got := trErr(errTestBusy); got != "上一回合尚未结束或应用正在关闭，请稍后再发送" {
		t.Fatalf("中文界面应返回中文错误文案：%q", got)
	}

	setUILang("en")
	if got := trErr(errTestBusy); got != "The previous turn is still running or the app is shutting down; please try again later" {
		t.Errorf("英文界面应按错误码翻译 = %q", got)
	}

	// 带 %w 包装：外层按错误码翻译，下层第三方错误保持原文。
	wrapped := fmt.Errorf("outer: %w", errors.New("disk full"))
	if got := trErr(errcode.Errorf(errcode.ErrFailedToWriteBackupFile, wrapped)); got != "Failed to write backup file: outer: disk full" {
		t.Errorf("包装错误翻译 = %q", got)
	}

	// 非错误码错误保持原文，不猜测、不改写。
	if got := trErr(errors.New("dial tcp: connection refused")); got != "dial tcp: connection refused" {
		t.Errorf("未编码错误应保持原文：%q", got)
	}
	// 普通 fmt.Errorf 包装的错误码：保留外层诊断前缀，同时递归翻译内层错误码。
	if got := trErr(fmt.Errorf("outer: %w", errTestBusy)); got != "outer: The previous turn is still running or the app is shutting down; please try again later" {
		t.Errorf("带额外上下文的普通包装错误应翻译内层错误码：%q", got)
	}
	if got := trErr(nil); got != "" {
		t.Errorf("nil 错误应返回空串：%q", got)
	}
}
