package config

import (
	"strings"

	"desktop-agent/backend/errcode"
)

// ModelRouting 是模型路由配置快照。
type ModelRouting struct {
	UtilityModel   string
	SubagentModel  string
	FallbackModels []string
}

// ModelRoutingInfo 返回模型路由配置快照。
func (c *Config) ModelRoutingInfo() ModelRouting {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return ModelRouting{
		UtilityModel:   c.utilityModel,
		SubagentModel:  c.subagentModel,
		FallbackModels: append([]string(nil), c.fallbackModels...),
	}
}

// SetModelRouting 校验并保存模型路由配置：utility/subagent 为空表示沿用当前模型；
// fallbacks 为失败回退链（去重、不能是当前模型）。
func (c *Config) SetModelRouting(utility, subagent string, fallbacks []string) error {
	c.mu.Lock()
	snap := c.snapshotLocked()
	defer c.mu.Unlock()
	utility, subagent, clean, err := validateModelRouting(c.models, c.active, utility, subagent, fallbacks)
	if err != nil {
		return err
	}
	c.utilityModel = utility
	c.subagentModel = subagent
	c.fallbackModels = clean
	return c.saveOrRestore(snap)
}

// SetSubagentModel 仅更新默认子代理模型（空表示沿用当前模型），保留辅助模型与回退链。
func (c *Config) SetSubagentModel(name string) error {
	c.mu.Lock()
	snap := c.snapshotLocked()
	defer c.mu.Unlock()
	name = strings.TrimSpace(name)
	if name != "" {
		usable := false
		for _, m := range c.models {
			if m.Name == name && !m.Disabled {
				usable = true
				break
			}
		}
		if !usable {
			return errcode.Errorf(errcode.ErrDefaultSubagentModelDoesNotExistOrIsDisabled, name)
		}
	}
	c.subagentModel = name
	return c.saveOrRestore(snap)
}

// validateModelRouting 纯函数校验路由配置相对目标模型列表可用（不依赖 Config 锁或全局状态）。
func validateModelRouting(models []ModelConfig, active, utility, subagent string, fallbacks []string) (string, string, []string, error) {
	utility = strings.TrimSpace(utility)
	subagent = strings.TrimSpace(subagent)
	usable := func(name string) bool {
		for _, m := range models {
			if m.Name == name && !m.Disabled {
				return true
			}
		}
		return false
	}
	if utility != "" && !usable(utility) {
		return "", "", nil, errcode.Errorf(errcode.ErrUtilityModelDoesNotExistOrIsDisabled, utility)
	}
	if subagent != "" && !usable(subagent) {
		return "", "", nil, errcode.Errorf(errcode.ErrDefaultSubagentModelDoesNotExistOrIsDisabled, subagent)
	}
	seen := map[string]bool{}
	clean := make([]string, 0, len(fallbacks))
	for _, raw := range fallbacks {
		name := strings.TrimSpace(raw)
		if name == "" || seen[name] || name == active {
			continue
		}
		if !usable(name) {
			return "", "", nil, errcode.Errorf(errcode.ErrFallbackModelDoesNotExistOrIsDisabled, name)
		}
		seen[name] = true
		clean = append(clean, name)
	}
	return utility, subagent, clean, nil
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

// cleanupModelRoutingLocked 在模型列表变更后清理失效的路由与会话覆盖（调用方持写锁）。
func (c *Config) cleanupModelRoutingLocked() {
	usable := func(name string) bool {
		for _, m := range c.models {
			if m.Name == name && !m.Disabled {
				return true
			}
		}
		return false
	}
	if c.utilityModel != "" && !usable(c.utilityModel) {
		c.utilityModel = ""
	}
	if c.subagentModel != "" && !usable(c.subagentModel) {
		c.subagentModel = ""
	}
	clean := c.fallbackModels[:0]
	seen := map[string]bool{}
	for _, name := range c.fallbackModels {
		if name == c.active || seen[name] || !usable(name) {
			continue
		}
		seen[name] = true
		clean = append(clean, name)
	}
	c.fallbackModels = clean
	for sid, name := range c.sessionModels {
		if !usable(name) {
			delete(c.sessionModels, sid)
		}
	}
}
