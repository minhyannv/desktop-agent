package agent

// 多会话持久化：.sessions/<id>/session.json 是权威整体快照：
//   - messages：完整对话历史（与 messages 元素同构），恢复 agent 上下文；
//   - turns：回合摘要（用户输入 + 最终回复 + 结束状态 + 工具步骤 +
//     系统提示行 + 计划快照），恢复 UI 对话展示与待办条。

// 会话索引：.sessions/index.json（id/标题/更新时间），标题取首回合 prompt 截断 ~40 字符。
// 每回合结束整体重写当前会话文件（临时文件 + 原子替换，幂等；崩溃最多丢当前回合）。
//
// 并发约束：
//   - messages/sessionTurns/sessionID 由 Agent.mu 保护（见 agent.go）
//   - 会话切换/新建/删除在回合进行中拒绝（turnActive 守卫），
//     避免进行中回合的历史被写入新会话
//   - index.json 是跨 Agent 共享文件（主 Agent 与每个 cron 任务 Agent
//     并发维护），读-改-写序列由 sessionIndexMu 互斥，防止互相覆盖丢条目

import (
	"desktop-agent/backend/fileutil"
	"desktop-agent/backend/tools"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/openai/openai-go/v3"
)

// TurnStep 是回合内一次工具调用的持久化摘要（重启后恢复工具卡）。
// Status 与 AgentEvent.Status 同口径：completed / denied / error / cancelled。
type TurnStep struct {
	Action string `json:"action"`
	Detail string `json:"detail,omitempty"`
	Output string `json:"output,omitempty"`
	Status string `json:"status"`
}

// TurnSummary 是一个已完成回合的持久化摘要（UI 重启恢复对话展示）。
// Prompt/Final 是 UI 对话展示的主字段；Result/Error 记录回合结束状态。
// Steps/Notices 还原工具步骤与回合内系统提示行；Todos 是该回合结束时的
// 计划快照，用于会话切换与重启后恢复待办条（不用 omitempty，空切片必须
// 落盘才能区分「清空了计划」与「旧数据没有该字段」）。
type TurnSummary struct {
	Prompt  string       `json:"prompt"`            // 本回合用户输入（或注入来源标记）
	Final   string       `json:"final"`             // 最后一条助手文本
	Result  string       `json:"result,omitempty"`  // 回合结束状态：done / error / cancelled / max_tokens
	Error   string       `json:"error,omitempty"`   // 错误信息（成功为空）
	Steps   []TurnStep   `json:"steps,omitempty"`   // 工具调用步骤（按发生顺序）
	Notices []string     `json:"notices,omitempty"` // 回合内产生的系统提示行（压缩/唤醒/后台注入说明）
	Todos   []tools.Todo `json:"todos"`             // 回合结束时的计划快照（nil = 旧数据未记录）
}

// SessionMeta 是会话索引中的一项：ID、标题与最后更新时间。
type SessionMeta struct {
	ID        string `json:"id"`        // 会话唯一标识
	Title     string `json:"title"`     // 会话标题（首回合 prompt 截断）
	UpdatedAt int64  `json:"updatedAt"` // 最后更新时间（Unix 秒）
}

// historyDir 返回指定会话的存储目录。
func (a *Agent) historyDir(id string) string {
	return filepath.Join(a.sessionsDir, id)
}

// sessionIndexPath 返回会话索引文件路径。
func (a *Agent) sessionIndexPath() string {
	return filepath.Join(a.sessionsDir, "index.json")
}

// currentSessionID 返回当前会话 ID 的快照（mu 读侧）。
func (a *Agent) currentSessionID() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.sessionID
}

// sessionIndexMu 互斥保护 index.json 的「load → 修改 → write」序列：
// 主 Agent 与每个 cron 任务 Agent 并发调用 updateSessionIndex/DeleteSession，
// 无互斥时后写者整体重写会覆盖先写者刚登记的条目。
var sessionIndexMu sync.Mutex

// initSessions 启动时初始化多会话存储：
// 加载索引、选定最近会话并恢复历史。
// 空索引时直接新建未登记的空会话（首个回合保存时才写入索引）。
func (a *Agent) initSessions() {
	metas := a.loadSessionIndex()
	if len(metas) == 0 {
		a.sessionID = NewSessionID()
		slog.Info("session: new", "id", a.sessionID)
		return
	}
	a.sessionID = metas[0].ID
	msgs, turns := a.loadSessionDir(a.historyDir(a.sessionID))
	a.mu.Lock()
	a.messages = msgs
	a.sessionTurns = turns
	a.mu.Unlock()
	a.restoreTodos(turns)
	slog.Info("session: restored", "id", a.sessionID, "messages", len(msgs))
}

// restoreTodos 从会话历史中恢复计划快照：取最后一条记录了 todos 的回合摘要。
// 无该字段（nil）按「无计划」处理；空切片表示用户/agent 已把计划清空，
// 同样要生效（否则切到空会话会挂着上次的待办条）。
func (a *Agent) restoreTodos(turns []TurnSummary) {
	for i := len(turns) - 1; i >= 0; i-- {
		if turns[i].Todos != nil {
			a.todos.Set(turns[i].Todos)
			return
		}
	}
	a.todos.Set(nil)
}

// loadSessionIndex 读取会话索引（按更新时间倒序；文件缺失/损坏时返回空）。
func (a *Agent) loadSessionIndex() []SessionMeta {
	data, err := os.ReadFile(a.sessionIndexPath())
	if err != nil {
		return nil
	}
	var metas []SessionMeta
	if json.Unmarshal(data, &metas) != nil {
		return nil
	}
	sort.Slice(metas, func(i, j int) bool { return metas[i].UpdatedAt > metas[j].UpdatedAt })
	return metas
}

// writeSessionIndex 落盘会话索引（0600 + 原子写）。
func (a *Agent) writeSessionIndex(metas []SessionMeta) {
	data, err := json.MarshalIndent(metas, "", "  ")
	if err != nil {
		return
	}
	if err := fileutil.WriteFile(a.sessionIndexPath(), data); err != nil {
		slog.Warn("session: index persist failed", "error", err)
	}
}

// updateSessionIndex 更新一个会话的标题/更新时间并落盘；索引缺失时补一条。
// 标题只在为空时写入（保持首回合标题不变）。
// 整个「读-改-写」序列持 sessionIndexMu：index.json 是跨 Agent 共享文件。
func (a *Agent) updateSessionIndex(id, title string) {
	sessionIndexMu.Lock()
	defer sessionIndexMu.Unlock()
	metas := a.loadSessionIndex()
	for i := range metas {
		if metas[i].ID != id {
			continue
		}
		if title != "" && metas[i].Title == "" {
			metas[i].Title = title
		}
		metas[i].UpdatedAt = time.Now().Unix()
		a.writeSessionIndex(metas)
		return
	}
	metas = append(metas, SessionMeta{ID: id, Title: title, UpdatedAt: time.Now().Unix()})
	a.writeSessionIndex(metas)
}

// NewSessionID 生成唯一会话 ID（时间戳纳秒）。
func NewSessionID() string {
	return fmt.Sprintf("s-%d", time.Now().UnixNano())
}

// bindSession 统一「绑定会话」的锁内字段写入：置位会话 ID、整体替换
// 消息历史与回合摘要，并按新会话的计划快照恢复待办条（无记录清空）。
// ensureSession/NewSession/SwitchSession 三个入口复用，
// 保证「锁内置换 + 计划跟随会话」的绑定约定只有一份实现。
func (a *Agent) bindSession(id string, msgs []openai.ChatCompletionMessageParamUnion, turns []TurnSummary) {
	a.mu.Lock()
	a.sessionID = id
	a.messages = msgs
	a.sessionTurns = turns
	a.mu.Unlock()
	a.restoreTodos(turns)
}

// ensureSession 确保代理绑定到指定 ID 的会话：索引中存在则切换载入历史，
// 不存在则登记索引并绑定空历史。用于 cron 等固定会话场景。
// 回合进行中返回 false（保持与 SwitchSession 一致的拒绝语义）。
func (a *Agent) ensureSession(id, title string) bool {
	if a.turnActive.Load() {
		return false
	}
	for _, m := range a.loadSessionIndex() {
		if m.ID == id {
			return a.SwitchSession(id)
		}
	}
	a.bindSession(id, nil, nil)
	a.updateSessionIndex(id, title)
	return true
}

// sessionTitle 取首回合 prompt 截断 ~40 字符作为会话标题。
func sessionTitle(prompt string) string {
	r := []rune(strings.TrimSpace(prompt))
	if len(r) > 40 {
		r = r[:40]
	}
	return string(r)
}

// sessionSnapshot 是「消息 + 回合摘要」的整体落盘格式。
// 两个数组写在同一文件里一次原子替换，杜绝 messages/turns 分别写导致的
// 崩溃半写与模型上下文/UI 摘要错位。
type sessionSnapshot struct {
	Messages []openai.ChatCompletionMessageParamUnion `json:"messages"`
	Turns    []TurnSummary                            `json:"turns"`
}

// loadSessionDir 从目录读取会话历史（消息 + 回合摘要）。
// 只读整体快照 session.json；缺失/损坏时按空会话处理（不阻塞启动）。
func (a *Agent) loadSessionDir(dir string) ([]openai.ChatCompletionMessageParamUnion, []TurnSummary) {
	data, err := os.ReadFile(filepath.Join(dir, "session.json"))
	if err != nil {
		return nil, nil
	}
	var snap sessionSnapshot
	if json.Unmarshal(data, &snap) != nil {
		slog.Warn("session: corrupt session.json", "dir", dir)
		return nil, nil
	}
	return trimDanglingToolUse(snap.Messages), snap.Turns
}

// persistSession 把会话历史整体写入目录（0600 + 原子替换）。
// session.json 是权威快照：消息与回合摘要一次落盘，崩溃不会产生两文件错位。
func (a *Agent) persistSession(msgs []openai.ChatCompletionMessageParamUnion, turns []TurnSummary, dir string) error {
	data, err := json.Marshal(sessionSnapshot{Messages: msgs, Turns: turns})
	if err != nil {
		return err
	}
	return fileutil.WriteFile(filepath.Join(dir, "session.json"), append(data, '\n'))
}

// saveSession 在回合结束后调用：追加回合摘要并持久化。
// result 是回合结束状态（done/error/cancelled/max_tokens），errText 为错误文本。
func (a *Agent) saveSession(userInput, result, errText string) {
	msgs := a.msgsSnapshot()
	turns := a.turnsSnapshot()

	t := TurnSummary{
		Prompt:  userInput,
		Final:   a.LastAssistantText(),
		Result:  result,
		Error:   errText,
		Steps:   append([]TurnStep(nil), a.turnSteps...),
		Notices: append([]string(nil), a.turnNotices...),
		Todos:   a.todos.Snapshot(), // Snapshot 返回非 nil 空切片：新数据可表达「计划已清空」
	}
	turns = append(turns, t)
	a.turnsAppend(t)

	dir := a.historyDir(a.currentSessionID())
	if err := a.persistSession(msgs, turns, dir); err != nil {
		slog.Warn("session: persist failed", "err", err)
	}

	// 标题取首回合 prompt（索引中已有标题时保持不变；
	// turns 刚 append 本回合摘要，恒非空）
	title := sessionTitle(turns[0].Prompt)
	a.updateSessionIndex(a.currentSessionID(), title)
}

// HistoryTurns 返回当前会话的回合摘要副本（时间正序）。
func (a *Agent) HistoryTurns() []TurnSummary {
	return a.turnsSnapshot()
}

// ListSessions 返回全部会话元数据（按更新时间倒序，最新在前）。
func (a *Agent) ListSessions() []SessionMeta {
	return a.loadSessionIndex()
}

// NewSession 新建一个空会话并切换过去（清空 agent 内存历史），返回新会话 ID。
// 空会话不写入索引：首个回合保存时由 updateSessionIndex 登记，
// 避免未输入内容的会话出现在历史列表、并在重启后被误选为当前会话。
// 回合进行中返回空字符串（拒绝新建）。
func (a *Agent) NewSession() string {
	if a.turnActive.Load() {
		return ""
	}
	id := NewSessionID()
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
	for _, m := range a.loadSessionIndex() {
		if m.ID == id {
			found = true
			break
		}
	}
	if !found {
		return false
	}
	msgs, turns := a.loadSessionDir(a.historyDir(id))
	a.bindSession(id, msgs, turns)
	return true
}

// DeleteSession 删除会话目录与索引记录；删除当前会话时自动切换到最近会话
// （无剩余会话时新建）。会话不存在或回合进行中返回 false。
func (a *Agent) DeleteSession(id string) bool {
	if a.turnActive.Load() {
		return false
	}
	// 索引的读-改-写与其他 Agent 的 updateSessionIndex 互斥
	sessionIndexMu.Lock()
	var rest []SessionMeta
	found := false
	for _, m := range a.loadSessionIndex() {
		if m.ID == id {
			found = true
			continue
		}
		rest = append(rest, m)
	}
	if !found {
		sessionIndexMu.Unlock()
		return false
	}
	_ = os.RemoveAll(a.historyDir(id))
	a.writeSessionIndex(rest)
	sessionIndexMu.Unlock()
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
