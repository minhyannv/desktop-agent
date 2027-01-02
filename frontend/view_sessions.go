package frontend

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/components/chat"

	"desktop-agent/backend"
)

// 会话生命周期与会话 UI：新建/切换/删除与重启恢复。
// 会话列表由左侧工作区侧栏承载，对话区不再维护独立历史抽屉。

// initFromBackend 启动时同步工作区/会话列表并选中最近会话（无会话时显示空欢迎页）。
func (a *chatApp) initFromBackend() {
	a.workspace.list = a.backend.Workspaces()
	a.session.sessions = a.backend.ListSessions()
	if a.cron.draftOpts.workspace == "" {
		a.cron.draftOpts.workspace = a.defaultWorkspaceID()
	}
	if len(a.session.sessions) > 0 {
		id := a.session.sessions[0].ID
		a.session.sessionID = id
		v := a.viewFor(id)
		a.chat = v
		if !v.loaded {
			a.loadChatHistory(v)
		}
		a.refreshSessionUsage(id)
		a.restoreSessionDraft(id)
	} else {
		a.chat = a.viewFor("")
	}
	a.applySessionModel(a.backend.Config().ActiveModel)
}

// viewFor 返回指定会话的前端实时视图（不存在则创建空视图）。
func (a *chatApp) viewFor(id string) *chatView {
	if a.chats == nil {
		a.chats = map[string]*chatView{}
	}
	v := a.chats[id]
	if v == nil {
		v = newChatView(id)
		a.chats[id] = v
	}
	return v
}

// refreshSessionUsage 读取指定会话的最新上下文占用写入其前端视图。
// 有运行实例时读内存快照；冷会话直接读会话索引，不解析会话文件。
func (a *chatApp) refreshSessionUsage(sessionID string) {
	if sessionID == "" {
		return
	}
	a.viewFor(sessionID).ctxUsage = a.backend.ContextUsage(sessionID)
}

// workspaceByID 按 ID 查找已注册工作区。
func (a *chatApp) workspaceByID(id string) *backend.Workspace {
	for i := range a.workspace.list {
		if a.workspace.list[i].ID == id {
			return &a.workspace.list[i]
		}
	}
	return nil
}

// sessionByID 按 ID 查找会话元信息。
func (a *chatApp) sessionByID(id string) *backend.SessionMeta {
	for i := range a.session.sessions {
		if a.session.sessions[i].ID == id {
			return &a.session.sessions[i]
		}
	}
	return nil
}

// defaultWorkspaceID 返回新建任务默认归属的工作区：
// 当前会话所属工作区优先，否则第一个工作区。
func (a *chatApp) defaultWorkspaceID() string {
	if s := a.sessionByID(a.session.sessionID); s != nil && s.WorkspaceID != "" {
		if a.workspaceByID(s.WorkspaceID) != nil {
			return s.WorkspaceID
		}
	}
	if len(a.workspace.list) > 0 {
		return a.workspace.list[0].ID
	}
	return ""
}

// hasSession 判断会话 ID 是否仍在会话列表中。
func (a *chatApp) hasSession(id string) bool {
	return id != "" && a.sessionByID(id) != nil
}

// newSessionAction 新建任务（Ctrl/Cmd+N 全局快捷键）：
// 在当前工作区创建新会话；Git 工作区打开新建任务弹窗按需选择是否独立 worktree。
func (a *chatApp) newSessionAction() {
	if a.blockingModalOpen() || a.ordinaryDialogOpenExcept("") {
		a.showNotice(trText("请先关闭当前弹窗"), false)
		return
	}
	wsID := a.defaultWorkspaceID()
	if wsID == "" {
		a.showNotice(trText("请先添加工作区"), false)
		a.pickWorkspace()
		return
	}
	ws := a.workspaceByID(wsID)
	if ws != nil {
		ws.IsGit = a.backend.WorkspaceIsGit(wsID)
		if ws.IsGit {
			a.openNewTaskDialog(wsID)
			return
		}
	}
	a.createSession(wsID, false)
}

// createSession 异步创建会话（Git worktree 创建可能需要执行 git 命令），成功后切换到新会话。
func (a *chatApp) createSession(wsID string, isolate bool) {
	a.workspace.taskBusy = true
	a.workspace.taskErr = ""
	var meta backend.SessionMeta
	var err error
	runAsync(a, "ui.newSession", func() {
		meta, err = a.backend.NewSession(wsID, isolate)
	}, func() {
		a.workspace.taskBusy = false
		if err != nil {
			a.workspace.taskErr = trBackendText(err.Error())
			a.showNotice(trText("新建任务失败：")+trErr(err), false)
			return
		}
		a.workspace.taskOpen = false
		a.workspace.collapsed = false
		delete(a.workspace.collapsedTasks, meta.WorkspaceID)
		a.session.sessions = a.backend.ListSessions()
		a.rememberCurrentDraft()
		v := newChatView(meta.ID)
		v.loaded = true // 全新会话，历史为空
		if a.chats == nil {
			a.chats = map[string]*chatView{}
		}
		a.chats[meta.ID] = v
		delete(a.session.unread, meta.ID)
		delete(a.session.running, meta.ID)
		a.session.sessionID = meta.ID
		a.chat = v
		a.setNav("chat")
		a.restoreSessionDraft(meta.ID)
		a.applySessionModel(a.backend.Config().ActiveModel)
		a.perm.open = a.permPending[meta.ID] != nil
		a.askUser.open = a.askPending[meta.ID] != nil
		a.domains.session.markCommitted(a.backend.StateVersion())
		a.pollSnapshotsAsync()
	})
}

// sessionBar 渲染对话区顶部右上角会话操作区：worktree 差异与合并操作。
// 新建任务入口统一放在左侧各工作区的「+」按钮，不在此重复提供。
func (a *chatApp) sessionBar(c *ui.Context) {
	subtitle := trText("与 Desktop Agent 协作")
	turnCount := 0
	for _, e := range a.chat.entries {
		if e.turn != nil {
			turnCount++
		}
	}
	if turnCount > 0 {
		subtitle = fmt.Sprintf(trText("%d 个回合"), turnCount)
	}
	activeMeta := a.sessionByID(a.session.sessionID)
	if activeMeta != nil && activeMeta.Worktree != nil {
		subtitle = trText("隔离分支 ") + activeMeta.Worktree.Branch + " · " + subtitle
	}
	pageHeader(c, trText("对话"), subtitle, func() {
		if activeMeta != nil && activeMeta.Worktree != nil {
			wt := activeMeta.Worktree
			if components.Button(c, trText("差异"), components.ButtonGhost).Clicked() {
				a.openWorktreeDiff(activeMeta.ID, wt.Branch)
			}
			mergeLabel := trText("合并分支")
			if a.workspace.diffBusy {
				mergeLabel = trText("合并中…")
			}
			if components.Button(c, mergeLabel, components.ButtonGhost).Disabled(a.workspace.diffBusy).Clicked() {
				a.mergeWorktreeAction(activeMeta.ID, wt.Branch)
			}
		}
	})
}

// pendingAttention 返回指定会话当前等待用户确认/回答的请求数（权限 + 提问）。
func (a *chatApp) pendingAttention(sessionID string) int {
	n := 0
	if a.permPending[sessionID] != nil {
		n++
	}
	if a.askPending[sessionID] != nil {
		n++
	}
	return n
}

// activateSession 把前端查看的会话切到 id（不刷新列表）：
// 暂存旧草稿、切换 chat 视图指针、按需加载历史、恢复草稿与模型、清未读。
func (a *chatApp) activateSession(id string) {
	if id == a.session.sessionID {
		return
	}
	a.rememberCurrentDraft()
	a.session.sessionID = id
	delete(a.session.unread, id)
	v := a.viewFor(id)
	a.chat = v
	if id != "" && !v.loaded {
		a.loadChatHistory(v)
	}
	a.restoreSessionDraft(id)
	a.applySessionModel(a.backend.Config().ActiveModel)
	a.refreshSessionUsage(id)
	a.perm.open = a.permPending[id] != nil
	a.askUser.open = a.askPending[id] != nil
}

// openSessionByID 点击历史/通知/侧栏任务时切换到指定会话。
func (a *chatApp) openSessionByID(id string) {
	a.setNav("chat")
	if id == "" || id == a.session.sessionID {
		return
	}
	if !a.hasSession(id) {
		a.session.sessions = a.backend.ListSessions()
		if !a.hasSession(id) {
			a.showNotice(trText("会话不存在或已被删除"), false)
			return
		}
	}
	if meta := a.sessionByID(id); meta != nil {
		a.workspace.collapsed = false
		delete(a.workspace.collapsedTasks, meta.WorkspaceID)
	}
	a.activateSession(id)
	a.domains.session.markCommitted(a.backend.StateVersion())
	a.pollSnapshotsAsync()
}

// deleteSessionAction 删除会话：隔离任务先预检 worktree 状态，
// 有未提交改动时明确告知将丢失并要求 force；确认后执行删除并刷新列表。
func (a *chatApp) deleteSessionAction(id, name string) {
	meta := a.sessionByID(id)
	if meta == nil || meta.Worktree == nil {
		a.askConfirm(trText("删除会话"),
			trText("将永久删除「")+name+trText("」及其全部对话记录，此操作不可撤销。"),
			trText("删除"), func() { a.performDeleteSession(id, false) })
		return
	}
	branch := meta.Worktree.Branch
	var st backend.WorktreeStatus
	var stErr error
	runAsync(a, "ui.worktreeStatus", func() {
		st, stErr = a.backend.WorktreeStatus(id)
	}, func() {
		if stErr != nil {
			a.askConfirm(trText("删除会话"),
				trText("无法读取隔离 worktree 状态，删除将强制移除隔离目录（分支「")+branch+trText("」保留）；将永久删除「")+name+trText("」及其全部对话记录，此操作不可撤销。"),
				trText("删除"), func() { a.performDeleteSession(id, true) })
			return
		}
		body := trText("将永久删除「") + name + trText("」及其全部对话记录，并移除隔离 worktree（分支「") + branch + trText("」保留）。")
		if st.Dirty {
			body = fmt.Sprintf(trText("隔离 worktree 有 %d 个未提交改动，删除后这些未提交改动将丢失（任务分支「%s」保留）。"), st.DirtyFiles, branch) +
				trText("将永久删除「") + name + trText("」及其全部对话记录，此操作不可撤销。")
		}
		a.askConfirm(trText("删除会话"), body, trText("删除"), func() { a.performDeleteSession(id, st.Dirty) })
	})
}

// performDeleteSession 后台执行删除（隔离任务删除 worktree 可能执行 git 命令），
// 成功后清理该会话前端状态并刷新列表。
func (a *chatApp) performDeleteSession(id string, force bool) {
	var err error
	runAsync(a, "ui.deleteSession", func() {
		err = a.backend.DeleteSession(id, force)
	}, func() {
		if err != nil {
			a.showNotice(trText("删除失败：")+trErr(err), false)
			return
		}
		wasCurrent := id == a.session.sessionID
		a.dropSessionView(id)
		if wasCurrent {
			a.draft = ""
			a.pendingFiles = nil
			a.perm.open = false
			a.askUser.open = false
		}
		a.refreshSessions()
		a.pollSnapshotsAsync()
	})
}

// dropSessionView 清理指定会话的全部前端内存态，避免删除后残留草稿、未读或聊天视图。
func (a *chatApp) dropSessionView(id string) {
	delete(a.session.drafts, id)
	delete(a.session.unread, id)
	delete(a.session.running, id)
	delete(a.chats, id)
	delete(a.permPending, id)
	delete(a.askPending, id)
}

// applySessionModel 让输入区的当前模型与当前查看会话保持一致：
// defaultModel 是调用方已读到的全局默认模型，再叠加该会话的模型覆盖；
// 切到没有覆盖的会话时必须回落默认模型。
func (a *chatApp) applySessionModel(defaultModel string) {
	a.model.defaultModel = defaultModel
	active := defaultModel
	if id := a.session.sessionID; id != "" {
		if m := a.backend.SessionModel(id); m != "" {
			active = m
		}
	}
	a.model.activeModel = active
}

// rememberCurrentDraft 把当前会话未发送的输入与附件按会话 ID 暂存；
// 空草稿删除记录，避免切走再切回残留旧内容。
func (a *chatApp) rememberCurrentDraft() {
	id := a.session.sessionID
	if id == "" {
		return
	}
	if a.session.drafts == nil {
		a.session.drafts = map[string]sessionDraft{}
	}
	if a.draft == "" && len(a.pendingFiles) == 0 {
		delete(a.session.drafts, id)
		return
	}
	a.session.drafts[id] = sessionDraft{text: a.draft, files: append([]string(nil), a.pendingFiles...)}
}

// restoreSessionDraft 恢复目标会话上次未发送的输入与附件；没有记录则清空输入区。
func (a *chatApp) restoreSessionDraft(id string) {
	if id == "" || a.session.drafts == nil {
		a.draft = ""
		a.pendingFiles = nil
		return
	}
	draft, ok := a.session.drafts[id]
	if !ok {
		a.draft = ""
		a.pendingFiles = nil
		return
	}
	a.draft = draft.text
	a.pendingFiles = append([]string(nil), draft.files...)
}

// refreshSessions 立即刷新会话列表并对齐当前查看会话（按钮/删除/回合结束路径）:
// 当前会话被删除时跟随后端列表切到最近会话，无剩余会话则回到空欢迎视图。
func (a *chatApp) refreshSessions() {
	a.session.sessions = a.backend.ListSessions()
	if a.session.sessionID != "" && !a.hasSession(a.session.sessionID) {
		if len(a.session.sessions) > 0 {
			a.activateSession(a.session.sessions[0].ID)
		} else {
			a.rememberCurrentDraft()
			a.session.sessionID = ""
			a.chat = a.viewFor("")
			a.restoreSessionDraft("")
			a.applySessionModel(a.backend.Config().ActiveModel)
			a.perm.open = false
			a.askUser.open = false
		}
	}
	a.domains.session.markCommitted(a.backend.StateVersion())
	a.applySessionModel(a.backend.Config().ActiveModel)
}

// loadChatHistory 把指定会话的跨重启持久化回合摘要恢复到该会话的前端视图。
func (a *chatApp) loadChatHistory(v *chatView) {
	prev := a.chat
	a.chat = v
	a.chat.entries = nil
	a.chat.nextTurn = 0
	a.chat.nextTool = 0
	a.chat.currentTurn = nil
	a.chat.handoffTurn = nil
	a.chat.conv = conversationScrollState{}
	a.chat.sessionID = v.sessionID
	a.restoreHistory()
	a.chat = prev
	v.loaded = true
}

// restoreHistory 把当前查看会话（a.chat）跨重启持久化的回合摘要恢复为对话记录。
// Result/Error 还原失败与取消状态；Items 按时间线重建用户输入、思考过程、
// 助手中间答复、工具步骤与系统提示的顺序，Final/Todos 还原回复与计划快照。
func (a *chatApp) restoreHistory() {
	turns := a.backend.HistoryTurns(a.chat.sessionID)
	for _, ts := range turns {
		tr := a.appendTurn("", chat.Completed)
		tr.items = nil
		hasUser := false
		for _, it := range ts.Items {
			switch it.Kind {
			case backend.TurnItemKindUser:
				hasUser = true
				tr.items = append(tr.items, turnItem{kind: backend.TurnItemKindUser, text: it.Text})
			case backend.TurnItemKindAssistant:
				if it.Text != "" {
					tr.items = append(tr.items, turnItem{kind: backend.TurnItemKindAssistant, text: it.Text})
				}
			case backend.TurnItemKindThinking:
				if it.Text != "" {
					tr.items = append(tr.items, turnItem{kind: backend.TurnItemKindThinking, text: it.Text})
				}
			case backend.TurnItemKindNotice:
				tr.items = append(tr.items, turnItem{kind: backend.TurnItemKindNotice, text: it.Text})
			case backend.TurnItemKindTool:
				if it.Step == nil {
					continue
				}
				st := *it.Step
				a.chat.nextTool++
				tr.tools = append(tr.tools, toolCall{
					id:     fmt.Sprintf("tool-%d", a.chat.nextTool),
					action: st.Action,
					detail: st.Detail,
					output: st.Output,
					status: toolEndStatus(st.Status),
				})
				tr.items = append(tr.items, turnItem{kind: backend.TurnItemKindTool, toolIndex: len(tr.tools) - 1})
			}
		}
		if !hasUser {
			tr.items = append([]turnItem{{kind: backend.TurnItemKindUser}}, tr.items...)
		}
		tr.files = append([]string(nil), ts.Attachments...)
		tr.final = ts.Final
		switch ts.Result {
		case "error", "max_tokens":
			tr.status = chat.Failed
			tr.errText = ts.Error
			if tr.errText == "" {
				tr.errText = trText("回合执行失败")
			}
		case "cancelled":
			tr.status = chat.Cancelled
			tr.stopNote = trText("回合已被用户中断")
		}
		if tr.status == chat.Completed && tr.final == "" {
			// 与实时收尾占位一致：模型未产生任何回复的完成回合重启后不显示空答复。
			tr.final = trText(emptyTurnFinalText)
		}
	}
	if len(turns) > 0 {
		a.chat.todos = append([]backend.Todo(nil), turns[len(turns)-1].Todos...)
	}
	a.chat.currentTurn = nil // 恢复的全部是已结束回合
}
