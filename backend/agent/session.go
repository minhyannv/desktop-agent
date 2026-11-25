package agent

// 多会话状态管理：Agent 持 session.Store（组装根注入，跨 Agent 共享），
// 负责会话绑定/切换/删除的回合状态与锁内字段置换；
// 文件 IO（session.json 快照、index.json 索引）全部委托 store。
//
// 并发约束：
//   - messages/sessionTurns/sessionID 由 Agent.mu 保护（见 agent.go）
//   - 会话切换/新建/删除在回合进行中拒绝（turnActive 守卫），
//     避免进行中回合的历史被写入新会话

import (
	"desktop-agent/backend/session"
	"log/slog"

	"github.com/openai/openai-go/v3"
)

// currentSessionID 返回当前会话 ID 的快照（mu 读侧）。
func (a *Agent) currentSessionID() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.sessionID
}

// bindSession 统一「绑定会话」的锁内字段写入：置位会话 ID、整体替换
// 消息历史与回合摘要，并按新会话的计划快照恢复待办条（无记录清空）。
// ensureSession/NewSession/SwitchSession 三个入口复用，
// 保证「锁内置换 + 计划跟随会话」的绑定约定只有一份实现。
func (a *Agent) bindSession(id string, msgs []openai.ChatCompletionMessageParamUnion, turns []session.TurnSummary) {
	a.mu.Lock()
	a.sessionID = id
	a.messages = msgs
	a.sessionTurns = turns
	a.mu.Unlock()
	a.restoreTodos(turns)
}

// restoreTodos 从会话历史中恢复计划快照：取最后一条记录了 todos 的回合摘要。
// 无该字段（nil）按「无计划」处理；空切片表示用户/agent 已把计划清空，
// 同样要生效（否则切到空会话会挂着上次的待办条）。
func (a *Agent) restoreTodos(turns []session.TurnSummary) {
	for i := len(turns) - 1; i >= 0; i-- {
		if turns[i].Todos != nil {
			a.todos.Set(turns[i].Todos)
			return
		}
	}
	a.todos.Set(nil)
}

// initSessions 启动时初始化多会话存储：
// 加载索引、选定最近会话并恢复历史。
// 空索引时直接新建未登记的空会话（首个回合保存时才写入索引）。
func (a *Agent) initSessions() {
	metas := a.sessions.LoadIndex()
	if len(metas) == 0 {
		a.sessionID = session.NewSessionID()
		slog.Info("session: new", "id", a.sessionID)
		return
	}
	a.sessionID = metas[0].ID
	msgs, turns := a.sessions.Load(a.sessionID)
	msgs = trimDanglingToolUse(msgs)
	a.mu.Lock()
	a.messages = msgs
	a.sessionTurns = turns
	a.mu.Unlock()
	a.restoreTodos(turns)
	slog.Info("session: restored", "id", a.sessionID, "messages", len(msgs))
}

// ensureSession 确保代理绑定到指定 ID 的会话：索引中存在则切换载入历史，
// 不存在则登记索引并绑定空历史。用于 cron 等固定会话场景。
// 回合进行中返回 false（保持与 SwitchSession 一致的拒绝语义）。
func (a *Agent) ensureSession(id, title string) bool {
	if a.turnActive.Load() {
		return false
	}
	for _, m := range a.sessions.LoadIndex() {
		if m.ID == id {
			return a.SwitchSession(id)
		}
	}
	a.bindSession(id, nil, nil)
	a.sessions.UpdateIndex(id, title)
	return true
}

// saveSession 在回合结束后调用：追加回合摘要并持久化。
// result 是回合结束状态（done/error/cancelled/max_tokens），errText 为错误文本。
func (a *Agent) saveSession(userInput, result, errText string) {
	msgs := a.msgsSnapshot()
	turns := a.turnsSnapshot()

	t := session.TurnSummary{
		Prompt:  userInput,
		Final:   a.LastAssistantText(),
		Result:  result,
		Error:   errText,
		Steps:   append([]session.TurnStep(nil), a.turnSteps...),
		Notices: append([]string(nil), a.turnNotices...),
		Todos:   a.todos.Snapshot(), // Snapshot 返回非 nil 空切片：新数据可表达「计划已清空」
	}
	turns = append(turns, t)
	a.turnsAppend(t)

	id := a.currentSessionID()
	if err := a.sessions.Save(id, msgs, turns); err != nil {
		slog.Warn("session: persist failed", "err", err)
	}

	// 标题取首回合 prompt（索引中已有标题时保持不变；
	// turns 刚 append 本回合摘要，恒非空）
	a.sessions.UpdateIndex(id, session.Title(turns[0].Prompt))
}

// HistoryTurns 返回当前会话的回合摘要副本（时间正序）。
func (a *Agent) HistoryTurns() []session.TurnSummary {
	return a.turnsSnapshot()
}

// ListSessions 返回全部会话元数据（按更新时间倒序，最新在前）。
func (a *Agent) ListSessions() []session.SessionMeta {
	return a.sessions.LoadIndex()
}

// NewSession 新建一个空会话并切换过去（清空 agent 内存历史），返回新会话 ID。
// 空会话不写入索引：首个回合保存时由 UpdateIndex 登记，
// 避免未输入内容的会话出现在历史列表、并在重启后被误选为当前会话。
// 回合进行中返回空字符串（拒绝新建）。
func (a *Agent) NewSession() string {
	if a.turnActive.Load() {
		return ""
	}
	id := session.NewSessionID()
	a.bindSession(id, nil, nil) // 新会话不继承上一会话的计划
	return id
}

// SwitchSession 切换到指定会话。
// 回合进行中返回 false（拒绝切换，避免进行中回合的历史串入新会话）。
func (a *Agent) SwitchSession(id string) bool {
	if a.turnActive.Load() {
		return false
	}
	// 只允许切换到索引中登记过的会话
	found := false
	for _, m := range a.sessions.LoadIndex() {
		if m.ID == id {
			found = true
			break
		}
	}
	if !found {
		return false
	}
	msgs, turns := a.sessions.Load(id)
	msgs = trimDanglingToolUse(msgs)
	a.bindSession(id, msgs, turns)
	return true
}

// DeleteSession 删除会话目录与索引记录；删除当前会话时自动切换到最近会话
// （无剩余会话时新建）。会话不存在或回合进行中返回 false。
func (a *Agent) DeleteSession(id string) bool {
	if a.turnActive.Load() {
		return false
	}
	rest, found := a.sessions.DeleteIndex(id)
	if !found {
		return false
	}
	a.sessions.Remove(id)
	if a.currentSessionID() == id {
		if len(rest) == 0 {
			a.NewSession()
			return true
		}
		a.SwitchSession(rest[0].ID)
	}
	return true
}

// SessionID 返回当前会话 ID。
func (a *Agent) SessionID() string {
	return a.currentSessionID()
}
