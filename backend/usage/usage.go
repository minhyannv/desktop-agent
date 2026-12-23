// Package usage 负责统计并持久化 token 用量与成本。
// 统计按本地日期滚动，并同时维护今日、会话与累计维度。
package usage

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"sync"
	"time"

	"desktop-agent/backend/fileutil"
	"desktop-agent/backend/logger"
)

// dateLayout 是今日统计使用的本地日期格式。
const dateLayout = "2006-01-02"

// Bucket 表示一组用量与成本统计。
type Bucket struct {
	Calls            int64   `json:"calls"`
	PromptTokens     int64   `json:"promptTokens"`
	CompletionTokens int64   `json:"completionTokens"`
	CachedTokens     int64   `json:"cachedTokens"`
	CostUSD          float64 `json:"costUSD"`
}

// DayUsage 是某一天的用量汇总。
type DayUsage struct {
	Date string `json:"date"`
	Bucket
}

// Snapshot 是某一时刻的用量快照。
// Models 是今日按模型汇总；ModelTotal 是累计按模型汇总；SessionModels 是本会话按模型汇总。
type Snapshot struct {
	Today         Bucket            `json:"today"`
	Session       Bucket            `json:"session"`
	Total         Bucket            `json:"total"`
	Models        map[string]Bucket `json:"models"`
	ModelTotal    map[string]Bucket `json:"modelTotal"`
	SessionModels map[string]Bucket `json:"sessionModels"`
	History       []DayUsage        `json:"history"`
}

// diskState 是落盘 JSON 的结构。
type diskState struct {
	Date          string                       `json:"date"`
	Today         Bucket                       `json:"today"`
	Total         Bucket                       `json:"total"`
	Models        map[string]Bucket            `json:"models"`
	ModelTotal    map[string]Bucket            `json:"modelTotal,omitempty"`
	History       map[string]Bucket            `json:"history,omitempty"`
	Sessions      map[string]Bucket            `json:"sessions"`
	SessionModels map[string]map[string]Bucket `json:"sessionModels,omitempty"`
}

// Store 是线程安全的用量统计存储。
// 所有可变状态都封装在结构体内，由 mu 保护。
type Store struct {
	mu   sync.Mutex
	path string
	log  *slog.Logger

	date          string
	today         Bucket
	total         Bucket
	models        map[string]Bucket
	modelTotal    map[string]Bucket
	history       map[string]Bucket
	sessions      map[string]Bucket
	sessionModels map[string]map[string]Bucket
}

// NewStore 创建用量存储并从 path 加载已有数据。
// path 为空时仅在内存中统计，不做持久化。
// 文件缺失视为空统计；读取或解析失败时降级为空统计并记录 warn，不 panic。
func NewStore(path string, loggers ...*slog.Logger) *Store {
	s := &Store{
		path:          path,
		log:           logger.Or(loggers...),
		date:          todayKey(),
		models:        make(map[string]Bucket),
		modelTotal:    make(map[string]Bucket),
		history:       make(map[string]Bucket),
		sessions:      make(map[string]Bucket),
		sessionModels: make(map[string]map[string]Bucket),
	}
	if path == "" {
		return s
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			s.log.Warn("读取用量统计失败，已降级为空统计", "path", path, "err", err)
		}
		return s
	}
	var state diskState
	if err := json.Unmarshal(data, &state); err != nil {
		s.log.Warn("解析用量统计失败，已降级为空统计", "path", path, "err", err)
		return s
	}
	s.total = state.Total
	if state.Sessions != nil {
		s.sessions = state.Sessions
	}
	if state.ModelTotal != nil {
		s.modelTotal = state.ModelTotal
	}
	if state.History != nil {
		s.history = state.History
	}
	if state.SessionModels != nil {
		s.sessionModels = state.SessionModels
	}
	// 仅当落盘日期等于今日时才沿用今日与按模型统计，否则自然滚动。
	if state.Date == s.date {
		s.today = state.Today
		if state.Models != nil {
			s.models = state.Models
		}
	} else if state.Today.Calls > 0 {
		// 跨日：把磁盘上的昨日数据保留进历史。
		s.history[state.Date] = addBuckets(s.history[state.Date], state.Today)
	}
	s.pruneHistoryLocked()
	return s
}

// Record 记录一次模型调用。负数输入归零；成本为 0 也计入调用次数。
// 数据写入后原子落盘，落盘失败只记录 warn，不阻塞调用方。
func (s *Store) Record(sessionID, model string, prompt, completion, cached int64, costUSD float64) {
	prompt = clampNonNegative(prompt)
	completion = clampNonNegative(completion)
	cached = clampNonNegative(cached)
	if costUSD < 0 {
		costUSD = 0
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.rolloverLocked()
	addToBucket(&s.today, prompt, completion, cached, costUSD)
	addToBucket(&s.total, prompt, completion, cached, costUSD)
	day := s.history[s.date]
	addToBucket(&day, prompt, completion, cached, costUSD)
	s.history[s.date] = day
	if model != "" {
		b := s.models[model]
		addToBucket(&b, prompt, completion, cached, costUSD)
		s.models[model] = b
		tb := s.modelTotal[model]
		addToBucket(&tb, prompt, completion, cached, costUSD)
		s.modelTotal[model] = tb
	}
	if sessionID != "" {
		b := s.sessions[sessionID]
		addToBucket(&b, prompt, completion, cached, costUSD)
		s.sessions[sessionID] = b
		if model != "" {
			if s.sessionModels[sessionID] == nil {
				s.sessionModels[sessionID] = make(map[string]Bucket)
			}
			mb := s.sessionModels[sessionID][model]
			addToBucket(&mb, prompt, completion, cached, costUSD)
			s.sessionModels[sessionID][model] = mb
		}
	}
	s.pruneHistoryLocked()
	s.saveLocked()
}

// Snapshot 返回当前统计的独立副本。sessionID 为空时返回零值会话桶。
func (s *Store) Snapshot(sessionID string) Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.rolloverLocked()
	models := make(map[string]Bucket, len(s.models))
	for name, b := range s.models {
		models[name] = b
	}
	modelTotal := make(map[string]Bucket, len(s.modelTotal))
	for name, b := range s.modelTotal {
		modelTotal[name] = b
	}
	sessionModels := make(map[string]Bucket)
	for name, b := range s.sessionModels[sessionID] {
		sessionModels[name] = b
	}
	dates := make([]string, 0, len(s.history))
	for d := range s.history {
		dates = append(dates, d)
	}
	// 最新日期在前。
	for i := 1; i < len(dates); i++ {
		for j := i; j > 0 && dates[j] > dates[j-1]; j-- {
			dates[j], dates[j-1] = dates[j-1], dates[j]
		}
	}
	if len(dates) > 30 {
		dates = dates[:30]
	}
	history := make([]DayUsage, 0, len(dates))
	for _, d := range dates {
		history = append(history, DayUsage{Date: d, Bucket: s.history[d]})
	}
	return Snapshot{
		Today:         s.today,
		Session:       s.sessions[sessionID],
		Total:         s.total,
		Models:        models,
		ModelTotal:    modelTotal,
		SessionModels: sessionModels,
		History:       history,
	}
}

// Reset 清空全部统计并落盘。
func (s *Store) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.date = todayKey()
	s.today = Bucket{}
	s.total = Bucket{}
	s.models = make(map[string]Bucket)
	s.modelTotal = make(map[string]Bucket)
	s.history = make(map[string]Bucket)
	s.sessions = make(map[string]Bucket)
	s.sessionModels = make(map[string]map[string]Bucket)
	s.saveLocked()
}

// rolloverLocked 在本地日期变化时清空今日与按模型统计，保留总量与会话统计。
func (s *Store) rolloverLocked() {
	key := todayKey()
	if s.date == key {
		return
	}
	s.date = key
	s.today = Bucket{}
	s.models = make(map[string]Bucket)
}

// saveLocked 将当前状态原子写入磁盘；失败时只记录 warn。
func (s *Store) saveLocked() {
	if s.path == "" {
		return
	}
	state := diskState{
		Date:          s.date,
		Today:         s.today,
		Total:         s.total,
		Models:        s.models,
		ModelTotal:    s.modelTotal,
		History:       s.history,
		Sessions:      s.sessions,
		SessionModels: s.sessionModels,
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		s.log.Warn("序列化用量统计失败", "path", s.path, "err", err)
		return
	}
	if err := fileutil.WriteFile(s.path, append(data, '\n')); err != nil {
		s.log.Warn("写入用量统计失败", "path", s.path, "err", err)
	}
}

func addBuckets(a, b Bucket) Bucket {
	a.Calls += b.Calls
	a.PromptTokens += b.PromptTokens
	a.CompletionTokens += b.CompletionTokens
	a.CachedTokens += b.CachedTokens
	a.CostUSD += b.CostUSD
	return a
}

// pruneHistoryLocked 只保留最近 90 天历史（调用方持锁）。
func (s *Store) pruneHistoryLocked() {
	if len(s.history) <= 90 {
		return
	}
	dates := make([]string, 0, len(s.history))
	for d := range s.history {
		dates = append(dates, d)
	}
	sortStringsDesc(dates)
	for _, d := range dates[90:] {
		delete(s.history, d)
	}
}

func sortStringsDesc(a []string) {
	for i := 1; i < len(a); i++ {
		for j := i; j > 0 && a[j] > a[j-1]; j-- {
			a[j], a[j-1] = a[j-1], a[j]
		}
	}
}

// addToBucket 累加一次调用。
func addToBucket(b *Bucket, prompt, completion, cached int64, costUSD float64) {
	b.Calls++
	b.PromptTokens += prompt
	b.CompletionTokens += completion
	b.CachedTokens += cached
	b.CostUSD += costUSD
}

// clampNonNegative 将负数归零。
func clampNonNegative(v int64) int64 {
	if v < 0 {
		return 0
	}
	return v
}

// todayKey 返回当前本地日期字符串。
func todayKey() string {
	return time.Now().Format(dateLayout)
}
