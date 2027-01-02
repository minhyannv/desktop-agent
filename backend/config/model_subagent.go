package config

import (
	"strings"

	"desktop-agent/backend/errcode"
)

// DefaultSubagentModel 返回默认子代理模型（空表示沿用当前默认模型）。
func (c *Config) DefaultSubagentModel() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.subagentModel
}

// SetSubagentModel 更新默认子代理模型（空表示沿用当前模型）。
func (c *Config) SetSubagentModel(name string) error {
	c.mu.Lock()
	snap := c.snapshotLocked()
	defer c.mu.Unlock()
	name = strings.TrimSpace(name)
	if name != "" {
		if _, err := validateSubagentModel(c.models, name); err != nil {
			return err
		}
	}
	c.subagentModel = name
	return c.saveOrRestore(snap)
}

// validateSubagentModel 校验默认子代理模型相对目标模型列表可用。
func validateSubagentModel(models []ModelConfig, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", nil
	}
	for _, m := range models {
		if m.Name == name && !m.Disabled {
			return name, nil
		}
	}
	return "", errcode.Errorf(errcode.ErrDefaultSubagentModelDoesNotExistOrIsDisabled, name)
}

// SessionModelConfig 返回会话生效模型的完整配置（会话覆盖 > 全局当前模型），
// 找不到或已停用时返回 false。
func (c *Config) SessionModelConfig(sessionID string) (ModelConfig, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	name := c.active
	if sessionID != "" {
		if override := c.sessionModels[sessionID]; override != "" {
			for _, m := range c.models {
				if m.Name == override && !m.Disabled {
					name = override
					break
				}
			}
		}
	}
	for _, m := range c.models {
		if m.Name == name && !m.Disabled {
			return m, true
		}
	}
	return ModelConfig{}, false
}

// SessionModel 返回会话生效模型：存在有效会话覆盖时用覆盖，否则用全局当前模型。
func (c *Config) SessionModel(sessionID string) string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if sessionID != "" {
		if name := c.sessionModels[sessionID]; name != "" {
			for _, m := range c.models {
				if m.Name == name && !m.Disabled {
					return name
				}
			}
		}
	}
	return c.active
}

// SetSessionModel 设置会话级模型覆盖（空串或等于全局当前模型表示清除覆盖）。
func (c *Config) SetSessionModel(sessionID, modelName string) error {
	if strings.TrimSpace(sessionID) == "" {
		return errcode.Errorf(errcode.ErrSessionIdIsRequired)
	}
	modelName = strings.TrimSpace(modelName)
	c.mu.Lock()
	snap := c.snapshotLocked()
	defer c.mu.Unlock()
	if modelName == "" || modelName == c.active {
		delete(c.sessionModels, sessionID)
		return c.saveOrRestore(snap)
	}
	found := false
	for _, m := range c.models {
		if m.Name == modelName {
			if m.Disabled {
				return errcode.Errorf(errcode.ErrModelIsDisabled, modelName)
			}
			found = true
			break
		}
	}
	if !found {
		return errcode.Errorf(errcode.ErrModelIsNotInTheConfiguredList, modelName)
	}
	if c.sessionModels == nil {
		c.sessionModels = make(map[string]string)
	}
	c.sessionModels[sessionID] = modelName
	return c.saveOrRestore(snap)
}

// DropSessionModel 删除会话级模型覆盖（会话删除时调用）。
func (c *Config) DropSessionModel(sessionID string) {
	c.mu.Lock()
	snap := c.snapshotLocked()
	defer c.mu.Unlock()
	if _, ok := c.sessionModels[sessionID]; !ok {
		return
	}
	delete(c.sessionModels, sessionID)
	_ = c.saveOrRestore(snap)
}

// cleanupModelSelectionLocked 在模型列表变更后清理失效的默认子代理模型与会话覆盖（调用方持写锁）。
func (c *Config) cleanupModelSelectionLocked() {
	usable := func(name string) bool {
		for _, m := range c.models {
			if m.Name == name && !m.Disabled {
				return true
			}
		}
		return false
	}
	if c.subagentModel != "" && !usable(c.subagentModel) {
		c.subagentModel = ""
	}
	for sid, name := range c.sessionModels {
		if !usable(name) {
			delete(c.sessionModels, sid)
		}
	}
}
