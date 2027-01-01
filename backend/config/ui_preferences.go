package config

import (
	"strings"

	"desktop-agent/backend/errcode"
)

// 应用界面偏好：主题、语言与更新源。
const (
	ThemeSystem = "system"
	ThemeLight  = "light"
	ThemeDark   = "dark"

	LanguageZH = "zh"
	LanguageEN = "en"
)

// UIPreferences 是界面偏好快照。
type UIPreferences struct {
	Theme        string
	Language     string
	UpdateSource string
}

func normalizeTheme(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case ThemeLight:
		return ThemeLight
	case ThemeDark:
		return ThemeDark
	default:
		return ThemeSystem
	}
}

func normalizeLanguage(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case LanguageEN:
		return LanguageEN
	default:
		return LanguageZH
	}
}

// UIPreferencesInfo 返回界面偏好快照。
func (c *Config) UIPreferencesInfo() UIPreferences {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return UIPreferences{Theme: c.theme, Language: c.language, UpdateSource: c.updateSource}
}

// SetTheme 更新主题（system/light/dark）并落盘。
func (c *Config) SetTheme(theme string) error {
	theme = normalizeTheme(theme)
	c.mu.Lock()
	snap := c.snapshotLocked()
	defer c.mu.Unlock()
	c.theme = theme
	return c.saveOrRestore(snap)
}

// SetLanguage 更新界面语言（zh/en）并落盘。
func (c *Config) SetLanguage(lang string) error {
	lang = normalizeLanguage(lang)
	c.mu.Lock()
	snap := c.snapshotLocked()
	defer c.mu.Unlock()
	c.language = lang
	return c.saveOrRestore(snap)
}

// SetUpdateSource 更新更新检查源地址并落盘（空串表示未配置）。
func (c *Config) SetUpdateSource(url string) error {
	url = strings.TrimSpace(url)
	if url != "" && !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		return errcode.Errorf(errcode.ErrUpdateSourceMustBeAnHttpHttpsUrl)
	}
	c.mu.Lock()
	snap := c.snapshotLocked()
	defer c.mu.Unlock()
	c.updateSource = url
	return c.saveOrRestore(snap)
}
