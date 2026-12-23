package config

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// ModelRouting 是模型路由配置快照。
type ModelRouting struct {
	UtilityModel   string
	SubagentModel  string
	FallbackModels []string
}

// UsageBudget 是 token 成本预算配置（0 表示不限）。
type UsageBudget struct {
	DailyUSD   float64
	SessionUSD float64
}

// ModelHealthInfo 是模型运行时健康状态快照。
type ModelHealthInfo struct {
	Name        string `json:"name"`
	Unavailable bool   `json:"unavailable"`
	Failures    int    `json:"failures"`
	LastError   string `json:"lastError,omitempty"`
	RetryAt     int64  `json:"retryAt,omitempty"`
}

type modelHealthState struct {
	failures int
	until    time.Time
	lastErr  string
}

const (
	modelFailureThreshold = 2
	modelCooldown         = 60 * time.Second
)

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
	utility = strings.TrimSpace(utility)
	subagent = strings.TrimSpace(subagent)
	c.mu.Lock()
	defer c.mu.Unlock()
	usable := func(name string) bool {
		for _, m := range c.models {
			if m.Name == name && !m.Disabled {
				return true
			}
		}
		return false
	}
	if utility != "" && !usable(utility) {
		return fmt.Errorf("辅助模型 %q 不存在或已停用", utility)
	}
	if subagent != "" && !usable(subagent) {
		return fmt.Errorf("默认子代理模型 %q 不存在或已停用", subagent)
	}
	seen := map[string]bool{}
	clean := make([]string, 0, len(fallbacks))
	for _, raw := range fallbacks {
		name := strings.TrimSpace(raw)
		if name == "" || seen[name] || name == c.active {
			continue
		}
		if !usable(name) {
			return fmt.Errorf("回退模型 %q 不存在或已停用", name)
		}
		seen[name] = true
		clean = append(clean, name)
	}
	c.utilityModel = utility
	c.subagentModel = subagent
	c.fallbackModels = clean
	return c.save()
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
		return fmt.Errorf("会话 ID 不能为空")
	}
	modelName = strings.TrimSpace(modelName)
	c.mu.Lock()
	defer c.mu.Unlock()
	if modelName == "" || modelName == c.active {
		delete(c.sessionModels, sessionID)
		return c.save()
	}
	found := false
	for _, m := range c.models {
		if m.Name == modelName {
			if m.Disabled {
				return fmt.Errorf("模型 %q 已停用", modelName)
			}
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("模型 %q 不在配置列表中", modelName)
	}
	if c.sessionModels == nil {
		c.sessionModels = make(map[string]string)
	}
	c.sessionModels[sessionID] = modelName
	return c.save()
}

// DropSessionModel 删除会话级模型覆盖（会话删除时调用）。
func (c *Config) DropSessionModel(sessionID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.sessionModels[sessionID]; !ok {
		return
	}
	delete(c.sessionModels, sessionID)
	_ = c.save()
}

// UsageBudget 返回用量预算配置。
func (c *Config) UsageBudget() UsageBudget {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return UsageBudget{DailyUSD: c.dailyBudget, SessionUSD: c.sessionBudget}
}

// SetUsageBudget 校验并保存用量预算（0 表示不限）。
func (c *Config) SetUsageBudget(daily, session float64) error {
	if math.IsNaN(daily) || math.IsInf(daily, 0) || daily < 0 ||
		math.IsNaN(session) || math.IsInf(session, 0) || session < 0 {
		return fmt.Errorf("预算必须是非负数字")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.dailyBudget = daily
	c.sessionBudget = session
	return c.save()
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

// RecordModelSuccess 清除模型失败计数与冷却状态。
func (c *Config) RecordModelSuccess(name string) {
	if c == nil || name == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.modelHealth == nil {
		c.modelHealth = make(map[string]modelHealthState)
	}
	delete(c.modelHealth, name)
}

// RecordModelFailure 记录一次模型失败：连续失败达到阈值后进入冷却期。
func (c *Config) RecordModelFailure(name, errText string) {
	if c == nil || name == "" {
		return
	}
	if len(errText) > 200 {
		errText = errText[:200]
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.modelHealth == nil {
		c.modelHealth = make(map[string]modelHealthState)
	}
	st := c.modelHealth[name]
	st.failures++
	st.lastErr = errText
	if st.failures >= modelFailureThreshold {
		st.until = time.Now().Add(modelCooldown)
	}
	c.modelHealth[name] = st
}

// IsModelUnavailable 报告模型是否处于失败冷却期。
func (c *Config) IsModelUnavailable(name string) bool {
	if c == nil || name == "" {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	st, ok := c.modelHealth[name]
	return ok && time.Now().Before(st.until)
}

// ModelHealth 返回全部配置模型的运行时健康快照（按名称排序）。
func (c *Config) ModelHealth() []ModelHealthInfo {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]ModelHealthInfo, 0, len(c.models))
	now := time.Now()
	for _, m := range c.models {
		st := c.modelHealth[m.Name]
		info := ModelHealthInfo{
			Name:      m.Name,
			Failures:  st.failures,
			LastError: st.lastErr,
		}
		if !st.until.IsZero() && now.Before(st.until) {
			info.Unavailable = true
			info.RetryAt = st.until.Unix()
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
