package frontend

import (
	"fmt"
	"log/slog"
	"time"

	logkit "desktop-agent/backend/logger"
	"desktop-agent/backend/safego"
	"desktop-agent/backend/textutil"
)

// logger 返回注入的日志器（未注入时回退进程默认日志器）。
func (a *chatApp) logger() *slog.Logger { return logkit.Or(a.log) }

// 全局提示的显示时长：成功短一些，失败更长（错误需要读完）。
const (
	noticeSuccessTTL = 5 * time.Second
	noticeErrorTTL   = 9 * time.Second
)

// showNotice 设置一条全局提示（主线程调用；视图层按 TTL 自动收起）。
func (a *chatApp) showNotice(text string, ok bool) {
	a.notice.notice, a.notice.noticeAt, a.notice.noticeOK = text, time.Now(), ok
}

// noticeTTL 返回当前提示的显示时长。
func (a *chatApp) noticeTTL() time.Duration {
	if a.notice.noticeOK {
		return noticeSuccessTTL
	}
	return noticeErrorTTL
}

// clipText 按 rune 截断长文本，用于活动记录与列表预览。
func clipText(s string, max int) string {
	trimmed := textutil.TruncateStr(s, max)
	if trimmed == s {
		return s
	}
	return trimmed + "…"
}

// runAsync 把可能阻塞的 UI 操作放后台执行，完成后经 win.Update 回到主线程；
// 窗口未就绪（测试路径）时同步执行 work 与 done。
func runAsync(a *chatApp, task string, work, done func()) {
	win := a.win
	if win == nil {
		work()
		done()
		return
	}
	safego.Go(task, func() {
		work()
		win.Update(done)
	})
}

// fmtTime 统一绝对时间格式：当年省略年份，跨年带年份。
func fmtTime(t time.Time) string {
	if t.Year() == time.Now().Year() {
		return t.Format("01-02 15:04")
	}
	return t.Format("2006-01-02 15:04")
}

// fmtRelative 相对时间：7 天内用「x 前」（会话列表等场景更直观），
// 更早回退到绝对时间。
func fmtRelative(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return trText("刚刚")
	case d < time.Hour:
		return fmt.Sprintf(trText("%d 分钟前"), int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf(trText("%d 小时前"), int(d.Hours()))
	case d < 7*24*time.Hour:
		return fmt.Sprintf(trText("%d 天前"), int(d.Hours()/24))
	default:
		return fmtTime(t)
	}
}
