package config

import "strings"

// 应用界面偏好：主题与语言。
const (
	ThemeSystem = "system"
	ThemeLight  = "light"
	ThemeDark   = "dark"

	LanguageZH = "zh"
	LanguageEN = "en"
)

// UIPreferences 是界面偏好快照。
type UIPreferences struct {
	Theme    string
	Language string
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
	return UIPreferences{Theme: c.theme, Language: c.language}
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
