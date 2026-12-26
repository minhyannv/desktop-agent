package agent

import (
	"sync"

	"desktop-agent/backend/session"

	"github.com/openai/openai-go/v3"
)

// SessionState 是会话级可变状态的唯一持有者：当前会话 ID、对话历史、
// 回合摘要与会话级 hook 上下文槽。所有读写经方法进出并由内部互斥锁保护。
type SessionState struct {
	mu        sync.RWMutex
	sessionID string
	messages  []openai.ChatCompletionMessageParamUnion
	turns     []session.TurnSummary
	contexts  map[string][]string
}

// SessionID 返回当前会话 ID。
func (s *SessionState) SessionID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sessionID
}

// Messages 返回对话历史的浅拷贝副本。元素为含指针的结构体，但所有压缩路径
// 只做元素级替换、不修改指针指向的内容，浅拷贝即可避免遍历与 append 扩容竞争。
func (s *SessionState) Messages() []openai.ChatCompletionMessageParamUnion {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]openai.ChatCompletionMessageParamUnion, len(s.messages))
	copy(out, s.messages)
	return out
}

// AppendMessages 追加消息到对话历史。
func (s *SessionState) AppendMessages(msgs ...openai.ChatCompletionMessageParamUnion) {
	s.mu.Lock()
	s.messages = append(s.messages, msgs...)
	s.mu.Unlock()
}

// ReplaceMessages 整体替换对话历史（压缩改写前缀时使用）。
func (s *SessionState) ReplaceMessages(msgs []openai.ChatCompletionMessageParamUnion) {
	s.mu.Lock()
	s.messages = msgs
	s.mu.Unlock()
}

// Turns 返回已持久化回合摘要的副本（时间正序）。
func (s *SessionState) Turns() []session.TurnSummary {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]session.TurnSummary, len(s.turns))
	copy(out, s.turns)
	return out
}

// AppendTurn 追加一条回合摘要。
func (s *SessionState) AppendTurn(t session.TurnSummary) {
	s.mu.Lock()
	s.turns = append(s.turns, t)
	s.mu.Unlock()
}

// Bind 在锁内整体置换会话绑定（ID、历史、回合摘要），并清空上一会话的上下文槽。
func (s *SessionState) Bind(id string, msgs []openai.ChatCompletionMessageParamUnion, turns []session.TurnSummary) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessionID = id
	s.messages = msgs
	s.turns = append([]session.TurnSummary(nil), turns...)
	s.contexts = nil
}

// SetContext 按来源槽写入/清除 SessionStart 上下文：同一来源每次覆盖旧值，
// 空值删除该槽，避免过期提示残留。
func (s *SessionState) SetContext(source string, contexts []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(contexts) == 0 {
		delete(s.contexts, source)
		return
	}
	if s.contexts == nil {
		s.contexts = make(map[string][]string)
	}
	s.contexts[source] = append([]string(nil), contexts...)
}

// ClearContexts 清空所有来源的 SessionStart 上下文槽（会话结束/切换时）。
func (s *SessionState) ClearContexts() {
	s.mu.Lock()
	s.contexts = nil
	s.mu.Unlock()
}

// Contexts 按给定来源顺序拼接会话级上下文字符串，返回副本。
func (s *SessionState) Contexts(order []string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []string
	for _, source := range order {
		out = append(out, s.contexts[source]...)
	}
	return out
}
