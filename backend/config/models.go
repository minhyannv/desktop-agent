package config

import (
	"fmt"
	"strings"
)

// ModelConfig 描述列表里的一个可切换模型。Name 既是显示名，也是发给 API 的
// model 参数。BaseURL / APIKey 必填：每个模型独占自己的连接参数，
// 同一个列表可以混用不同供应商的模型，互不共享。
type ModelConfig struct {
	Name    string `json:"name"`
	BaseURL string `json:"baseUrl"`
	APIKey  string `json:"apiKey"`
}

// modelFileConfig 是 config.json 中 model 段落的磁盘结构。
type modelFileConfig struct {
	Active string        `json:"active"`
	Models []ModelConfig `json:"models"`
}

// hasModel 判断 name 是否存在于模型列表。
func hasModel(models []ModelConfig, name string) bool {
	for _, m := range models {
		if m.Name == name {
			return true
		}
	}
	return false
}

// normalizeModels 校验并规范化整份列表：去首尾空白、禁空名、禁重名，
// BaseURL 可选（不填默认 OpenAI 官方地址），APIKey 必填；
// active 为空时取第一个，active 不在列表里直接报错（避免选中一个无法调用的模型）。
// 返回新切片，不修改入参。
func normalizeModels(models []ModelConfig, active string) ([]ModelConfig, string, error) {
	out := make([]ModelConfig, 0, len(models))
	seen := make(map[string]bool, len(models))
	for _, m := range models {
		m.Name = strings.TrimSpace(m.Name)
		if m.Name == "" {
			return nil, "", fmt.Errorf("模型名称不能为空")
		}
		if seen[m.Name] {
			return nil, "", fmt.Errorf("模型名称重复：%s", m.Name)
		}
		seen[m.Name] = true
		m.BaseURL = strings.TrimSpace(m.BaseURL)
		m.APIKey = strings.TrimSpace(m.APIKey)
		if m.APIKey == "" {
			return nil, "", fmt.Errorf("模型 %s 缺少 API Key", m.Name)
		}
		out = append(out, m)
	}
	if len(out) == 0 {
		return nil, "", fmt.Errorf("至少保留一个模型")
	}
	if active == "" {
		active = out[0].Name
	}
	if !seen[active] {
		return nil, "", fmt.Errorf("当前模型 %q 不在列表中", active)
	}
	return out, active, nil
}

// SetActiveModel 切换当前模型；name 必须在列表中。
// 只改选中项，不动列表与密钥，供输入框左下角的模型选择器即时调用。
func (c *Config) SetActiveModel(name string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !hasModel(c.models, name) {
		return fmt.Errorf("模型 %q 不在配置列表中", name)
	}
	c.active = name
	return c.save()
}

// SetModels 整体替换模型列表并指定当前模型，落盘持久化。
// 「所见即所得」语义：前端草稿带完整值提交，APIKey 必填，
// BaseURL 可选（不填默认 OpenAI 官方地址）。
func (c *Config) SetModels(models []ModelConfig, active string) error {
	clean, wantActive, err := normalizeModels(models, active)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.models = clean
	c.active = wantActive
	return c.save()
}
