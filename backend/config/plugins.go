package config

import "fmt"

// PluginEnabled 返回插件是否启用（未配置视为未启用：插件默认关闭，由用户显式启用）。
func (c *Config) PluginEnabled(name string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.enabledPlugins[name]
}

// SetPluginEnabled 设置插件启用状态并落盘；插件存在性由 plugin.Manager 校验。
func (c *Config) SetPluginEnabled(name string, enabled bool) error {
	if name == "" {
		return fmt.Errorf("插件名不能为空")
	}
	c.mu.Lock()
	snap := c.snapshotLocked()
	defer c.mu.Unlock()
	if enabled {
		c.enabledPlugins[name] = true
	} else {
		delete(c.enabledPlugins, name)
	}
	return c.saveOrRestore(snap)
}
