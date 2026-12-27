package frontend

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/oneo-me/onevra/source/components"
)

// 定时任务文本与时间辅助：cron 表达式的中文描述、运行状态文案、
// 相对时刻格式化与一次性任务时刻解析。纯函数（fmtNextRun 依赖当前时间），
// 供任务卡片、运行历史与编辑表单共用。

// cronRunStatusText 将定时任务运行状态转为中文文案。
func cronRunStatusText(status string) string {
	switch status {
	case "completed":
		return trText("完成")
	case "failed":
		return trText("失败")
	case "timeout":
		return trText("超时")
	case "cancelled":
		return trText("已取消")
	default:
		if status == "" {
			return trText("未知状态")
		}
		return status // 未知状态原样显示。
	}
}

// cronRunTone 返回定时任务运行状态徽标的色调。
func cronRunTone(status string) components.BadgeTone {
	switch status {
	case "completed":
		return components.BadgeSuccess
	case "failed":
		return components.BadgeDanger
	case "timeout":
		return components.BadgeWarning
	case "cancelled":
		return components.BadgeNeutral
	default: // 未知状态
		return components.BadgeNeutral
	}
}

// cronScheduleText 把常见 5 字段 cron 表达式翻译成
// 人类可读的中文调度描述。只覆盖能安全判断的常用模式；复杂/多字段表达式
// 原样返回，避免给出与真实调度不符的误导性描述。
func cronScheduleText(expr string) string {
	e := strings.TrimSpace(expr)
	switch e {
	case "@yearly", "@annually":
		return trText("每年 1 月 1 日 00:00")
	case "@monthly":
		return trText("每月 1 日 00:00")
	case "@weekly":
		return trText("每周日 00:00")
	case "@daily", "@midnight":
		return trText("每天 00:00")
	case "@hourly":
		return trText("每小时整点")
	}
	if strings.HasPrefix(e, "@every ") {
		return e // @every 1h30m 已经足够可读
	}
	f := strings.Fields(e)
	if len(f) != 5 {
		return expr
	}
	min, hour, dom, mon, dow := f[0], f[1], f[2], f[3], f[4]
	every := func(x string) (int, bool) {
		if !strings.HasPrefix(x, "*/") {
			return 0, false
		}
		n, err := strconv.Atoi(strings.TrimPrefix(x, "*/"))
		return n, err == nil && n > 0
	}
	allStar := func(fields ...string) bool {
		for _, v := range fields {
			if v != "*" {
				return false
			}
		}
		return true
	}
	if allStar(min, hour, dom, mon, dow) {
		return trText("每分钟")
	}
	if n, ok := every(min); ok && allStar(hour, dom, mon, dow) {
		return fmt.Sprintf(trText("每 %d 分钟"), n)
	}
	if min == "0" {
		if n, ok := every(hour); ok && allStar(dom, mon, dow) {
			return fmt.Sprintf(trText("每 %d 小时"), n)
		}
	}
	if !cronNumList(min) || !cronNumList(hour) {
		return expr
	}
	when := cronJoinTime(hour, min)
	if allStar(dom, mon, dow) {
		return trText("每天 ") + when
	}
	if (dow == "1-5" || strings.EqualFold(dow, "MON-FRI")) && allStar(dom, mon) {
		return trText("工作日 ") + when
	}
	if d, err := strconv.Atoi(dow); err == nil && d >= 0 && d <= 7 && allStar(dom, mon) {
		names := []string{trText("日"), trText("一"), trText("二"), trText("三"), trText("四"), trText("五"), trText("六"), trText("日")}
		return fmt.Sprintf(trText("每周%s %s"), names[d], when)
	}
	if d, err := strconv.Atoi(dom); err == nil && d >= 1 && d <= 31 && mon == "*" && dow == "*" {
		return fmt.Sprintf(trText("每月 %d 日 %s"), d, when)
	}
	return expr
}

// cronNumList 判断字符串是否为纯数字或逗号分隔的纯数字（如 "9"、"9,18"）。
func cronNumList(s string) bool {
	if s == "" {
		return false
	}
	for _, part := range strings.Split(s, ",") {
		if part == "" {
			return false
		}
		for _, r := range part {
			if r < '0' || r > '9' {
				return false
			}
		}
	}
	return true
}

// cronJoinTime 把小时与分钟的（列表）值组合成 "09:00、18:00"。
func cronJoinTime(hours, mins string) string {
	hs, ms := strings.Split(hours, ","), strings.Split(mins, ",")
	parts := make([]string, 0, len(hs)*len(ms))
	for _, h := range hs {
		for _, m := range ms {
			hi, _ := strconv.Atoi(h)
			mi, _ := strconv.Atoi(m)
			parts = append(parts, fmt.Sprintf("%02d:%02d", hi, mi))
		}
	}
	return strings.Join(parts, trText("、"))
}

// sameDay 判断两个时刻是否同一天（自然日，非 24 小时窗口）。
func sameDay(a, b time.Time) bool {
	return a.Year() == b.Year() && a.Month() == b.Month() && a.Day() == b.Day()
}

// fmtNextRun 格式化下次触发时刻（定时任务卡片次行）：
// 今天/明天用相对说法，7 天内带星期，更远回退绝对时间。
// 零值（已停用）返回空串，由调用方决定占位文案。
func fmtNextRun(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	now := time.Now()
	switch {
	case sameDay(t, now):
		return trText("今天 ") + t.Format("15:04")
	case sameDay(t, now.AddDate(0, 0, 1)):
		return trText("明天 ") + t.Format("15:04")
	case t.Sub(now) < 7*24*time.Hour:
		weekdays := []string{trText("周日"), trText("周一"), trText("周二"), trText("周三"), trText("周四"), trText("周五"), trText("周六")}
		return weekdays[int(t.Weekday())] + " " + t.Format("15:04")
	default:
		return fmtTime(t)
	}
}

// parseOnceTime 解析一次性任务的时刻输入：
// 完整格式「2026-11-25 22:00」直接解析；短格式「11-25 22:00」补当前年份，
// 若今年该时刻已过则顺延到明年（否则预览与提交会被后端判为过期）。
func parseOnceTime(s string) (time.Time, bool) {
	now := time.Now()
	e := strings.TrimSpace(s)
	if t, err := time.ParseInLocation("2006-01-02 15:04", e, time.Local); err == nil {
		return t, true
	}
	if t, err := time.ParseInLocation("01-02 15:04", e, time.Local); err == nil {
		t = t.AddDate(now.Year(), 0, 0)
		if !t.After(now) {
			t = t.AddDate(1, 0, 0)
		}
		return t, true
	}
	return time.Time{}, false
}
