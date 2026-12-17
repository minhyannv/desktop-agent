package config

import "strings"

// SMTPConfig 是 SMTP 发信配置（持久化于 config.json 的 smtp 段）。
// 配置类型归配置域：发信器（mailer）消费此类型，而非配置持有发信包的类型。
type SMTPConfig struct {
	Enabled  bool   `json:"enabled"`
	Host     string `json:"host"`               // SMTP 服务器，如 smtp.qq.com
	Port     int    `json:"port"`               // 端口：465 走隐式 TLS，其余走 STARTTLS
	User     string `json:"user"`               // 登录账号（通常是完整邮箱）
	Password string `json:"password"`           // 登录密码 / 授权码
	From     string `json:"from"`               // 发件人邮箱（留空时回退到 User）
	NotifyTo string `json:"notifyTo,omitempty"` // 定时任务运行结果通知收件人（留空时回退到发件人）
}

// EnabledConfigured 报告配置是否可用于发信（显式启用 + 服务器/端口/账号/密码齐备）。
func (c SMTPConfig) EnabledConfigured() bool {
	return c.Enabled && strings.TrimSpace(c.Host) != "" &&
		strings.TrimSpace(c.User) != "" && c.Password != "" && c.Port > 0
}

// FromAddress 返回实际发件人地址：From 为空时回退到登录账号。
func (c SMTPConfig) FromAddress() string {
	if f := strings.TrimSpace(c.From); f != "" {
		return f
	}
	return strings.TrimSpace(c.User)
}

// NotifyAddress 返回定时任务运行结果通知的收件人：
// 优先 NotifyTo，留空回退到发件人自己；两者都空时返回空串（视为未配置）。
func (c SMTPConfig) NotifyAddress() string {
	if to := strings.TrimSpace(c.NotifyTo); to != "" {
		return to
	}
	return c.FromAddress()
}

// SMTPInfo 返回 SMTP 配置的线程安全副本。
func (c *Config) SMTPInfo() SMTPConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.smtp
}

// SetSMTP 更新 SMTP 配置并落盘。对地址/账号/密码等做 strip，端口非法时回退 465。
func (c *Config) SetSMTP(cfg SMTPConfig) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	cfg.Host = strings.TrimSpace(cfg.Host)
	cfg.User = strings.TrimSpace(cfg.User)
	cfg.Password = strings.TrimSpace(cfg.Password)
	cfg.From = strings.TrimSpace(cfg.From)
	cfg.NotifyTo = strings.TrimSpace(cfg.NotifyTo)
	if cfg.Port <= 0 || cfg.Port > 65535 {
		cfg.Port = 465
	}
	c.smtp = cfg
	return c.save()
}
