package config

import "fmt"

// copyAnyMap 深拷贝可 JSON 序列化的配置值映射（含嵌套 map / 切片）。
func copyAnyMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = copyAnyValue(v)
	}
	return out
}

func copyAnyValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		return copyAnyMap(x)
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = copyAnyValue(item)
		}
		return out
	case []string:
		return append([]string(nil), x...)
	default:
		return v
	}
}

// PluginUserConfig 返回指定插件已保存的 userConfig 值副本（无则返回 nil）。
func (c *Config) PluginUserConfig(name string) map[string]any {
	c.mu.RLock()
	defer c.mu.RUnlock()
	vals := c.pluginConfigs[name]
	if len(vals) == 0 {
		return nil
	}
	return copyAnyMap(vals)
}

// SetPluginUserConfig 保存指定插件的 userConfig 值并落盘；空映射表示清除。
func (c *Config) SetPluginUserConfig(name string, values map[string]any) error {
	if name == "" {
		return fmt.Errorf("插件名不能为空")
	}
	c.mu.Lock()
	snap := c.snapshotLocked()
	defer c.mu.Unlock()
	if len(values) == 0 {
		delete(c.pluginConfigs, name)
	} else {
		c.pluginConfigs[name] = copyAnyMap(values)
	}
	return c.saveOrRestore(snap)
}

// PluginMarketplaces 返回已添加插件市场记录副本（名称 → 来源）。
func (c *Config) PluginMarketplaces() map[string]string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make(map[string]string, len(c.marketplaces))
	for k, v := range c.marketplaces {
		out[k] = v
	}
	return out
}

// SetPluginMarketplace 新增或更新一条插件市场记录并落盘。
func (c *Config) SetPluginMarketplace(name, source string) error {
	if name == "" || source == "" {
		return fmt.Errorf("插件市场名称与来源不能为空")
	}
	c.mu.Lock()
	snap := c.snapshotLocked()
	defer c.mu.Unlock()
	c.marketplaces[name] = source
	return c.saveOrRestore(snap)
}

// RemovePluginMarketplace 删除一条插件市场记录并落盘；不存在返回错误。
func (c *Config) RemovePluginMarketplace(name string) error {
	c.mu.Lock()
	snap := c.snapshotLocked()
	defer c.mu.Unlock()
	if _, ok := c.marketplaces[name]; !ok {
		return fmt.Errorf("插件市场不存在：%s", name)
	}
	delete(c.marketplaces, name)
	return c.saveOrRestore(snap)
}
