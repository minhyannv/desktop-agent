package config

import (
	"strings"
	"time"
	_ "time/tzdata"

	"desktop-agent/backend/errcode"
)

// commonTimezones 是设置页可选的常用 IANA 时区列表（空串表示跟随系统，不在列表内）。
var commonTimezones = []string{
	"UTC",
	"Asia/Shanghai",
	"Asia/Hong_Kong",
	"Asia/Taipei",
	"Asia/Tokyo",
	"Asia/Seoul",
	"Asia/Singapore",
	"Asia/Bangkok",
	"Asia/Kolkata",
	"Asia/Dubai",
	"Europe/London",
	"Europe/Paris",
	"Europe/Berlin",
	"Europe/Moscow",
	"America/New_York",
	"America/Toronto",
	"America/Chicago",
	"America/Denver",
	"America/Los_Angeles",
	"America/Sao_Paulo",
	"Australia/Sydney",
	"Pacific/Auckland",
}

// TimezoneOptions 返回常用 IANA 时区名副本（不含「跟随系统」）。
func TimezoneOptions() []string {
	return append([]string(nil), commonTimezones...)
}

// normalizeTimezone 规范化磁盘加载的时区：空串表示跟随系统；
// 非法 IANA 名称回退为空（跟随系统），不让坏配置阻断启动或导致时间工具失败。
func normalizeTimezone(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	if _, err := time.LoadLocation(name); err != nil {
		return ""
	}
	return name
}

// TimezoneInfo 返回配置的时区名（空串表示跟随系统本地时区）。
func (c *Config) TimezoneInfo() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.timezone
}

// SetTimezone 校验并保存时区配置：空串表示跟随系统，其余必须是有效 IANA 名称。
// 非法名称返回错误且不改动配置与磁盘。
func (c *Config) SetTimezone(name string) error {
	name = strings.TrimSpace(name)
	if name != "" {
		if _, err := time.LoadLocation(name); err != nil {
			return errcode.Errorf(errcode.ErrInvalidTimezoneUseAnIanaNameSuchAsAsiaShanghai, name)
		}
	}
	c.mu.Lock()
	snap := c.snapshotLocked()
	defer c.mu.Unlock()
	c.timezone = name
	return c.saveOrRestore(snap)
}
