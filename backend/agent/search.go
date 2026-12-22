package agent

import "desktop-agent/backend/session"

// SearchSessions 在全部会话中做全文搜索（当前会话已落盘，统一走存储层）。
func (a *Agent) SearchSessions(query string) []session.SearchHit {
	if a.sessions == nil {
		return []session.SearchHit{}
	}
	return a.sessions.Search(query, 100)
}
