package plugin

import (
	"fmt"
	"sort"
	"strings"
)

// ConfigInfo 是插件 userConfig 的表单快照：字段声明、当前值（敏感值不回显）与缺失必填项。
type ConfigInfo struct {
	Plugin  string
	Fields  []UserConfigField
	Values  map[string]any // 非敏感字段当前生效值（含默认值）
	Missing []string       // 尚未填写的必填字段键
}

// UserConfig 返回指定插件的配置表单信息（字段声明 + 已存值 + 缺失必填项）。
func (m *Manager) UserConfig(name string) (ConfigInfo, error) {
	m.mu.RLock()
	b := m.bundles[name]
	broken := m.broken[name]
	m.mu.RUnlock()
	if b == nil {
		if broken != "" {
			return ConfigInfo{}, fmt.Errorf("插件 %q 加载失败：%s", name, broken)
		}
		return ConfigInfo{}, fmt.Errorf("插件不存在：%s", name)
	}
	var stored map[string]any
	if us, ok := m.state.(UserConfigStore); ok && us != nil {
		stored = us.PluginUserConfig(name)
	}
	effective := effectiveUserConfig(b.UserConfig, stored)
	values := map[string]any{}
	for _, f := range b.UserConfig {
		if f.Sensitive {
			continue
		}
		if v, ok := effective[f.Key]; ok {
			values[f.Key] = v
		}
	}
	return ConfigInfo{
		Plugin:  name,
		Fields:  append([]UserConfigField(nil), b.UserConfig...),
		Values:  values,
		Missing: MissingUserConfig(b.UserConfig, stored),
	}, nil
}

// SetUserConfig 保存插件的 userConfig 值：合并已存值，敏感字段空值表示保持不变；
// 校验类型与必填项，并用新值重新加载插件（展开 hooks / MCP 变量）；
// 保存失败或加载校验失败时回滚并返回错误。
func (m *Manager) SetUserConfig(name string, values map[string]any) error {
	us, ok := m.state.(UserConfigStore)
	if !ok || us == nil {
		return fmt.Errorf("插件配置存储未初始化")
	}
	m.mu.RLock()
	b := m.bundles[name]
	broken := m.broken[name]
	m.mu.RUnlock()
	if b == nil {
		if broken != "" {
			return fmt.Errorf("插件 %q 加载失败：%s", name, broken)
		}
		return fmt.Errorf("插件不存在：%s", name)
	}
	fields := map[string]UserConfigField{}
	for _, f := range b.UserConfig {
		fields[f.Key] = f
	}
	old := us.PluginUserConfig(name)
	merged := make(map[string]any, len(old)+len(values))
	for k, v := range old {
		merged[k] = v
	}
	// 按 key 排序处理，错误信息稳定。
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		f, exists := fields[k]
		if !exists {
			return fmt.Errorf("未知配置项：%s", k)
		}
		v := values[k]
		// 敏感字段：空字符串表示沿用已保存值。
		if f.Sensitive && configValueEmpty(v) {
			continue
		}
		norm, err := normalizeUserConfigValue(f, v)
		if err != nil {
			return fmt.Errorf("配置项 %s 非法：%w", k, err)
		}
		if configValueEmpty(norm) {
			delete(merged, k) // 清空恢复默认值
			continue
		}
		merged[k] = norm
	}
	if missing := MissingUserConfig(b.UserConfig, merged); len(missing) > 0 {
		return fmt.Errorf("插件 %q 缺少必填配置：%s", name, strings.Join(missing, "、"))
	}
	// 先用新值试加载，确保变量展开后的 MCP/hook 配置合法，再落盘。
	if _, err := LoadBundleWithConfig(b.Root, b.DataDir, merged); err != nil {
		return fmt.Errorf("配置校验失败：%w", err)
	}
	if err := us.SetPluginUserConfig(name, merged); err != nil {
		return err
	}
	m.Reload()
	return nil
}

// sensitiveConfigValues 收集插件敏感字段的有效值（已存值优先，其次默认值），
// 用于展示摘要/错误文本脱敏，避免展开后的凭据回显到 UI、日志或错误信息。
func sensitiveConfigValues(fields []UserConfigField, stored map[string]any) []string {
	var out []string
	for _, f := range fields {
		if !f.Sensitive {
			continue
		}
		var v any
		if stored != nil {
			if x, ok := stored[f.Key]; ok {
				v = x
			}
		}
		if v == nil {
			v = f.Default
		}
		collectConfigValueStrings(v, &out)
	}
	if len(out) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(out))
	uniq := out[:0]
	for _, v := range out {
		if v != "" && !seen[v] {
			seen[v] = true
			uniq = append(uniq, v)
		}
	}
	// 先替换更长的值，避免一个敏感值是另一个的子串时留下残片。
	sort.Slice(uniq, func(i, j int) bool { return len(uniq[i]) > len(uniq[j]) })
	return uniq
}

func collectConfigValueStrings(v any, out *[]string) {
	switch x := v.(type) {
	case nil:
	case string:
		if s := strings.TrimSpace(x); s != "" {
			*out = append(*out, s)
		}
	case []string:
		for _, item := range x {
			collectConfigValueStrings(item, out)
		}
	case []any:
		for _, item := range x {
			collectConfigValueStrings(item, out)
		}
	default:
		if s := strings.TrimSpace(scalarString(x)); s != "" {
			*out = append(*out, s)
		}
	}
}

// redactConfigSecrets 把文本中出现的敏感配置值替换为占位符。
func redactConfigSecrets(text string, secrets []string) string {
	for _, secret := range secrets {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "[REDACTED]")
		}
	}
	return text
}

// userConfigVarsLocked 返回已启用插件当前生效的 userConfig 变量表（用于斜杠命令展开）。
func (m *Manager) userConfigVars(name string, fields []UserConfigField) map[string]any {
	if us, ok := m.state.(UserConfigStore); ok && us != nil {
		return effectiveUserConfig(fields, us.PluginUserConfig(name))
	}
	return effectiveUserConfig(fields, nil)
}
