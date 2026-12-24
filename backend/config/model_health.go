package config

import (
	"sort"
	"sync"
	"time"
	"unicode/utf8"
)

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

// ModelHealthTracker 是模型运行时冷却/失败熔断状态，独立于持久化 Config 管理：
// 不随配置落盘，自带互斥锁，由主 Agent、cron Agent 与门面共享同一实例。
// 所有方法对 nil 接收者安全（零值未初始化时使用）。
type ModelHealthTracker struct {
	mu     sync.Mutex
	states map[string]modelHealthState
}

// NewModelHealthTracker 创建运行时模型健康追踪器。
func NewModelHealthTracker() *ModelHealthTracker {
	return &ModelHealthTracker{states: make(map[string]modelHealthState)}
}

// RecordModelSuccess 清除模型失败计数与冷却状态。
func (t *ModelHealthTracker) RecordModelSuccess(name string) {
	if t == nil || name == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.states, name)
}

// RecordModelFailure 记录一次模型瞬态失败：连续失败达到阈值后进入冷却期。
func (t *ModelHealthTracker) RecordModelFailure(name, errText string) {
	if t == nil || name == "" {
		return
	}
	if utf8.RuneCountInString(errText) > 200 {
		r := []rune(errText)
		errText = string(r[:200]) + "…"
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.states == nil {
		t.states = make(map[string]modelHealthState)
	}
	st := t.states[name]
	st.failures++
	st.lastErr = errText
	if st.failures >= modelFailureThreshold {
		st.until = time.Now().Add(modelCooldown)
	}
	t.states[name] = st
}

// IsModelUnavailable 报告模型是否处于失败冷却期。
func (t *ModelHealthTracker) IsModelUnavailable(name string) bool {
	if t == nil || name == "" {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	st, ok := t.states[name]
	return ok && time.Now().Before(st.until)
}

// Snapshot 返回给定模型列表的运行时健康快照（按名称排序）。
func (t *ModelHealthTracker) Snapshot(models []ModelConfig) []ModelHealthInfo {
	var states map[string]modelHealthState
	if t != nil {
		t.mu.Lock()
		defer t.mu.Unlock()
		states = t.states
	}
	out := make([]ModelHealthInfo, 0, len(models))
	now := time.Now()
	for _, m := range models {
		st := states[m.Name]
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
