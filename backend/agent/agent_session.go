package agent

import (
	"desktop-agent/backend/session"
	"strings"

	"github.com/openai/openai-go/v3"
)

// tryBeginTurn 原子抢占回合执行权（与 tryBeginSessionSwitch 互斥）。成功后必须配对 endTurn。
func (a *Agent) tryBeginTurn() bool {
	a.sessionOpMu.Lock()
	defer a.sessionOpMu.Unlock()
	if a.turnActive.Load() || a.sessionSwitching {
		return false
	}
	a.turnActive.Store(true)
	return true
}

// endTurn 释放回合执行权（仅短暂持 sessionOpMu 写标志）。
func (a *Agent) endTurn() {
	a.sessionOpMu.Lock()
	a.turnActive.Store(false)
	a.sessionOpMu.Unlock()
}

// tryBeginSessionSwitch 占位一次会话切换/新建/删除操作：
// 置位 sessionSwitching 后新的 tryBeginTurn 会被拒绝，而本标志本身只在微秒级临界区读写，
// 文件 IO 与 SessionStart/SessionEnd 脚本均在「不占互斥锁」下执行（标志占位而非持锁）。
// 成功后必须配对 defer endSessionSwitch()。
func (a *Agent) tryBeginSessionSwitch() bool {
	a.sessionOpMu.Lock()
	defer a.sessionOpMu.Unlock()
	if a.turnActive.Load() || a.sessionSwitching {
		return false
	}
	a.sessionSwitching = true
	return true
}

// endSessionSwitch 解除会话切换占位标志。
func (a *Agent) endSessionSwitch() {
	a.sessionOpMu.Lock()
	a.sessionSwitching = false
	a.sessionOpMu.Unlock()
}

// currentSessionID 返回当前会话 ID 的快照。
func (a *Agent) currentSessionID() string {
	return a.session.SessionID()
}

// bindSession 统一「绑定会话」：置位会话 ID、整体替换
// 消息历史与回合摘要，并按新会话的计划快照恢复待办条（无记录清空）。
// ensureSession/NewSession/SwitchSession 三个入口复用，
// 保证「置换会话状态 + 计划跟随会话」的绑定约定只有一份实现。
func (a *Agent) bindSession(id string, msgs []openai.ChatCompletionMessageParamUnion, turns []session.TurnSummary) {
	a.session.Bind(id, msgs, turns)
	if a.hooks != nil {
		a.hooks.SetSession(id)
	}
	a.restoreTodos(turns)
	a.refreshLLMForSession()
}

// loadSession 统一「载入 → 清理悬挂 tool_use → 绑定」三步顺序，返回绑定后的消息历史。
func (a *Agent) loadSession(id string) []openai.ChatCompletionMessageParamUnion {
	msgs, turns := a.sessions.Load(id)
	msgs = trimDanglingToolUse(msgs)
	a.bindSession(id, msgs, turns)
	return msgs
}

// restoreTodos 从会话历史恢复计划快照：Todos 字段必写，直接取最后一回合。
// 空切片表示计划已清空（会清掉上次的待办条）；无回合时视为无计划。
func (a *Agent) restoreTodos(turns []session.TurnSummary) {
	if a.todos == nil {
		return
	}
	if len(turns) == 0 {
		a.todos.Set(nil)
		return
	}
	a.todos.Set(turns[len(turns)-1].Todos)
}

// initSessions 启动时初始化多会话存储：
// 加载索引、选定最近会话并恢复历史。
// 空索引时直接新建未登记的空会话（首个回合保存时才写入索引）。
func (a *Agent) initSessions() {
	if !a.tryBeginSessionSwitch() {
		return
	}
	defer a.endSessionSwitch()
	metas := a.ListSessions()
	if len(metas) == 0 {
		id := session.NewSessionID()
		a.bindSession(id, nil, nil)
		a.logger().Info("session: new", "id", id)
		return
	}
	msgs := a.loadSession(metas[0].ID)
	a.logger().Info("session: restored", "id", metas[0].ID, "messages", len(msgs))
}

// Start 完成启动生命周期：绑定/恢复会话、初始化系统提示上下文并触发
// SessionStart(startup)。在 NewAgent 纯装配之后调用一次。
func (a *Agent) Start() {
	if a.fixedSessionID != "" {
		title := a.fixedSessionTitle
		if title == "" {
			title = a.fixedSessionID
		}
		a.ensureSession(a.fixedSessionID, title)
	} else {
		a.initSessions()
	}
	a.setSysCtx()
	a.refreshFixedContextOverhead()
	a.triggerSessionStart("startup")
}

// ensureSession 确保代理绑定到指定 ID 的会话：索引中存在则切换载入历史，
// 不存在则登记索引并绑定空历史。用于 cron 等固定会话场景。
// 回合进行中返回 false（保持与 SwitchSession 一致的拒绝语义）。
func (a *Agent) ensureSession(id, title string) bool {
	if !a.tryBeginSessionSwitch() {
		return false
	}
	defer a.endSessionSwitch()
	for _, m := range a.sessions.LoadIndex() {
		if m.ID == id {
			a.loadSession(id)
			return true
		}
	}
	a.bindSession(id, nil, nil)
	a.sessions.UpdateIndex(id, title)
	return true
}

// cloneTimeline 深拷贝回合时间线，避免落档摘要与回合内可变步骤共享指针。
func cloneTimeline(in []session.TurnItem) []session.TurnItem {
	out := make([]session.TurnItem, len(in))
	for i, it := range in {
		out[i] = it
		if it.Step != nil {
			step := *it.Step
			out[i].Step = &step
		}
	}
	return out
}

// saveSession 在回合结束后调用：追加回合摘要并持久化。
func (a *Agent) saveSession(st *turnState, userInput string) {
	msgs := a.msgsSnapshot()
	turns := a.turnsSnapshot()

	final := ""
	if st.finalized {
		final = a.LastAssistantText()
	}
	items := cloneTimeline(st.timeline)
	if len(items) == 0 {
		items = []session.TurnItem{{Kind: session.TurnItemKindUser, Text: userInput}}
	}
	t := session.TurnSummary{
		Items:       items,
		Attachments: append([]string(nil), st.attachments...),
		Final:       final,
		Result:      st.status,
		Error:       st.errText,
		Thinking:    strings.Join(st.thinking, "\n\n"),
		Todos:       a.todos.Snapshot(), // Snapshot 返回非 nil 空切片，明确落盘「计划已清空」
	}
	turns = append(turns, t)
	a.turnsAppend(t)

	id := a.currentSessionID()
	if err := a.sessions.Save(id, msgs, turns); err != nil {
		a.logger().Warn("session: persist failed", "err", err)
	}

	// 标题取首回合原始输入；纯图片无文字回合给固定标题。
	title := ""
	if texts := turns[0].UserTexts(); len(texts) > 0 {
		title = session.Title(texts[0])
	}
	if title == "" && len(turns[0].Attachments) > 0 {
		title = "图片会话"
	}
	a.sessions.UpdateIndex(id, title)
}

// lastTurnOutcome 是本回合结局快照。sessionTurns 只对落档回合追加摘要，被拦截的回合不落档；
// 下游若回读历史会拿到上一次的结果，因此收尾时无条件记录本回合结局，与是否落盘无关。
type lastTurnOutcome struct {
	status  string
	errText string
	final   string // 本回合产生的最终回复；没产生则为空
	ok      bool   // 本 Agent 是否跑完过一个回合
}

// recordLastTurn 在回合收尾时写入结局快照。finalized 表示最终答案已入史，
// 此时 LastAssistantText 才是本回合的回复，否则绝不借用上一次的文本。
func (a *Agent) recordLastTurn(st *turnState) {
	final := ""
	if st.finalized {
		final = a.LastAssistantText()
	}
	a.lastTurnMu.Lock()
	a.lastTurn = lastTurnOutcome{status: st.status, errText: st.errText, final: final, ok: true}
	a.lastTurnMu.Unlock()
}

// LastTurnSnapshot 一次性返回本回合结局快照（status/errText/final/ok 同源）。
// 不回读会话摘要，避免被拦截（不落档）的回合拿到上一次触发的状态；
// 一次取锁返回全部字段，保证几段状态来自同一次快照。
func (a *Agent) LastTurnSnapshot() (result, errText, final string, ok bool) {
	a.lastTurnMu.RLock()
	defer a.lastTurnMu.RUnlock()
	return a.lastTurn.status, a.lastTurn.errText, a.lastTurn.final, a.lastTurn.ok
}

// LastAssistantText 返回最近一条助手纯文本（无则返回空串）。
func (a *Agent) LastAssistantText() string {
	msgs := a.msgsSnapshot()
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if m.OfAssistant != nil {
			if s := m.OfAssistant.Content.OfString; s.Valid() && s.Value != "" {
				return s.Value
			}
		}
	}
	return ""
}

// HistoryTurns 返回当前会话的回合摘要副本（时间正序）。
func (a *Agent) HistoryTurns() []session.TurnSummary {
	return a.turnsSnapshot()
}

// ListSessions 返回会话元数据（按更新时间倒序，最新在前）。
func (a *Agent) ListSessions() []session.SessionMeta {
	return a.sessions.LoadIndex()
}

// SessionTurns 返回指定会话的标题与回合摘要副本（空标题回退空串），
// 供历史会话导出。当前会话取内存态；历史会话须在索引中登记，按存储读取。
func (a *Agent) SessionTurns(id string) (string, []session.TurnSummary, bool) {
	if id == "" {
		return "", nil, false
	}
	title, listed := "", false
	for _, m := range a.ListSessions() {
		if m.ID == id {
			title, listed = m.Title, true
			break
		}
	}
	if id == a.currentSessionID() {
		return title, a.turnsSnapshot(), true
	}
	if !listed {
		return "", nil, false
	}
	_, turns := a.sessions.Load(id)
	return title, append([]session.TurnSummary(nil), turns...), true
}

// NewSession 新建一个空会话并切换过去（清空 agent 内存历史），返回新会话 ID。
// 空会话不写入索引：首个回合保存时由 UpdateIndex 登记，
// 避免未输入内容的会话出现在历史列表、并在重启后被误选为当前会话。
// 回合进行中返回空字符串（拒绝新建）。
func (a *Agent) NewSession() string {
	if !a.tryBeginSessionSwitch() {
		return ""
	}
	defer a.endSessionSwitch()
	a.triggerSessionEnd("clear")
	id := session.NewSessionID()
	a.bindSession(id, nil, nil) // 新会话不继承上一会话的计划
	a.triggerSessionStart("clear")
	return id
}

// SwitchSession 切换到指定会话。
// 回合进行中返回 false（拒绝切换，避免进行中回合的历史串入新会话）。
func (a *Agent) SwitchSession(id string) bool {
	if !a.tryBeginSessionSwitch() {
		return false
	}
	defer a.endSessionSwitch()
	// 只允许切换到当前 Agent 可见的、索引中登记过的会话
	found := false
	for _, m := range a.ListSessions() {
		if m.ID == id {
			found = true
			break
		}
	}
	if !found {
		return false
	}
	a.triggerSessionEnd("other")
	a.loadSession(id)
	a.triggerSessionStart("resume")
	return true
}

// DeleteSession 删除会话目录与索引记录；删除当前会话时自动切换到最近会话
// （无剩余会话时新建）。会话不存在或回合进行中返回 false。
func (a *Agent) DeleteSession(id string) bool {
	if !a.tryBeginSessionSwitch() {
		return false
	}
	defer a.endSessionSwitch()
	if !a.sessions.DeleteIndex(id) {
		return false
	}
	a.sessions.Remove(id)
	if a.currentSessionID() == id {
		a.triggerSessionEnd("other")
		if metas := a.ListSessions(); len(metas) > 0 {
			a.loadSession(metas[0].ID)
			a.triggerSessionStart("resume")
		} else {
			newID := session.NewSessionID()
			a.bindSession(newID, nil, nil)
			a.triggerSessionStart("clear")
		}
	}
	return true
}

// RenameSession 重命名会话标题（仅改索引元数据，不影响会话内容与进行中的回合）。
// 标题为空或会话不存在返回 false。
func (a *Agent) RenameSession(id, title string) bool {
	return a.sessions.SetTitle(id, title)
}

// SessionID 返回当前会话 ID。
func (a *Agent) SessionID() string {
	return a.currentSessionID()
}
