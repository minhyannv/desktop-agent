package frontend

import (
	"desktop-agent/backend"
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/components/chat"
	"github.com/oneo-me/onevra/source/icons/lucide"
)

// 会话生命周期与会话 UI：新建/切换/删除、历史抽屉与重启恢复。
// 与对话流渲染分离，避免 view_chat.go 同时承担两套状态机。

// newSessionAction 新建会话的统一动作（「新建对话」按钮与 Ctrl/Cmd+N
// 全局快捷键共用）：失败就地提示；成功收起历史抽屉、同步新会话 ID
// 并重建对话流，再经快照通道补拉。
// switchToChat 为 true 时先切回对话页（快捷键路径）。
func (a *chatApp) newSessionAction(switchToChat bool) {
	if switchToChat {
		a.setNav("chat")
	}
	if a.backend.NewSession() == "" {
		a.showNotice("新建会话失败：回合仍在进行", false)
		return
	}
	a.session.historyExpanded = false
	a.refreshSessions() // 同步新会话 ID 并重建对话流，不等轮询
	a.pollSnapshotsAsync()
}

// sessionBar 渲染对话区顶部右上角会话操作区：
// 「新建对话」按钮 + 可展开的「历史对话」列表（点击切换、单条删除）。
// 回合运行中「新建对话」禁用（agent 内部历史正在被回合使用），
// 但历史抽屉始终可浏览（只读查看不影响回合）；删除只作用于当前会话，
// 删除后后端自动切到最近会话（无剩余时新建空会话）。
func (a *chatApp) sessionBar(c *ui.Context) {
	subtitle := "与 Desktop Agent 协作"
	if n := len(a.entries); n > 0 {
		subtitle = fmt.Sprintf("%d 个回合", n)
		if a.model.activeModel != "" {
			subtitle += " · " + a.model.activeModel
		}
	}
	pageHeader(c, "对话", subtitle, func() {
		if btn := components.Button(c, "新建对话", components.ButtonSecondary).
			Disabled(a.runningNow()); btn.Clicked() {
			a.newSessionAction(false)
		}
		// 历史对话：全窗口遮罩 + 右侧全高抽屉（Esc / 遮罩点击收起）。
		if histBtn := components.Button(c, "历史对话", components.ButtonGhost); histBtn.Clicked() {
			a.refreshSessions() // 打开时即时刷新，避免显示旧列表
			a.session.historyExpanded = !a.session.historyExpanded
		}
		a.historyDrawer(c)
	})
}

// historyDrawerWidth 是历史抽屉宽度，也是滑入/滑出的位移距离。
const historyDrawerWidth = 400

// historyDrawer 渲染右侧历史抽屉（全窗口遮罩 + 滑入动画）。
// 状态机用两个 bool：historyExpanded 是打开意图，historyOpen 是 DialogBase 的 open 指针。
// Esc / 遮罩点击由 DialogBase 置 open=false，这里同步清掉意图即完成关闭。
func (a *chatApp) historyDrawer(c *ui.Context) {
	if !a.session.historyExpanded {
		a.session.historyOpen = false
		return
	}
	a.session.historyOpen = true
	ui.DialogBase(c, &a.session.historyOpen, func(backdrop, panel ui.Element) {
		t := c.Theme()
		progress := panel.AnimateTo("history-drawer", 1, ui.Snappy)
		backdrop.Background(ui.RGBA(0, 0, 0, 0.32*progress))
		// 面板绝对定位钉在窗口右缘，避免受遮罩居中布局影响。
		panel.Absolute().Top(0).Right(0).Bottom(0)
		panel.Translate((1-progress)*historyDrawerWidth, 0)
		panel.Column().Width(historyDrawerWidth).Background(t.Background).
			Border(1, t.Border).Shadow(-8, 0, 30, 0, ui.RGBA(0, 0, 0, 0.2))
		panel.Children(func() {
			a.historyList(c)
		})
	})
	// Esc / 遮罩点击：DialogBase 已把 open 置 false，同步关闭意图。
	if !a.session.historyOpen {
		a.session.historyExpanded = false
	}
}

// historyList 渲染右侧历史抽屉内容：标题栏 + 会话列表（含当前会话，高亮标记）。
// 点击切换会话，逐条删除（当前会话删除后后端自动切到最近会话）。
func (a *chatApp) historyList(c *ui.Context) {
	t := c.Theme()
	// 标题栏：标题 + 关闭按钮。
	ui.Row(c).FillWidth().Padding(14, 16).AlignItems(ui.Center).Children(func() {
		components.Text(c, "历史对话").FontSize(fontBody).Bold().Grow(1)
		if btn := components.Button(c, "关闭", components.ButtonGhost); btn.Clicked() {
			a.session.historyExpanded = false
		}
	})
	// 会话列表：可滚动，占满抽屉剩余高度。
	components.ScrollView(c, components.ScrollViewOptions{}).
		FillWidth().Grow(1).Padding(0, 4).Gap(2).Children(func() {
		if len(a.session.sessions) == 0 {
			emptyState(c, lucide.BotMessageSquare(), "暂无会话", "", nil)
			return
		}
		for _, s := range a.session.sessions {
			s := s
			title := s.Title
			if title == "" {
				title = "未命名会话"
			}
			current := s.ID == a.session.sessionID
			ui.Box(c).FillWidth().Padding(8, 10).Radius(10).Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					if btn := components.Button(c, title, components.ButtonGhost); btn.Clicked() {
						if current {
							a.session.historyExpanded = false
							return
						}
						if a.backend.SwitchSession(s.ID) {
							a.session.historyExpanded = false
							a.refreshSessions() // 同步 ID 并按新会话重建对话流
							a.pollSnapshotsAsync()
						} else {
							a.showNotice("切换会话失败：会话不存在或回合仍在进行", false)
						}
					}
					if current {
						components.Badge(c, "当前", components.BadgeOptions{Tone: components.BadgeAccent})
					}
					components.Text(c, fmtRelative(time.Unix(s.UpdatedAt, 0))).
						FontSize(fontCaption).TextColor(t.TextMuted)
					ui.Box(c).Grow(1)
					if btn := components.Button(c, "删除", components.ButtonGhost); btn.Clicked() {
						id, name := s.ID, title
						a.askConfirm("删除会话",
							"将永久删除「"+name+"」及其全部对话记录，此操作不可撤销。",
							"删除", func() {
								if !a.backend.DeleteSession(id) {
									a.showNotice("删除失败：会话不存在或回合仍在进行", false)
									return
								}
								a.refreshSessions() // 后端可能已自动切换会话
								a.pollSnapshotsAsync()
							})
					}
				})
			})
		}
	})
}

// syncSessionID 把当前会话与后端对齐：后端删除当前会话后会自动切到最近会话，
// 前端跟随并按新会话重建对话流。
func (a *chatApp) syncSessionID(id string) {
	if id == "" || id == a.session.sessionID {
		return
	}
	a.session.sessionID = id
	a.rebuildChat()
}

// refreshSessions 立即刷新会话列表并同步当前会话（按钮回调路径，不等轮询）。
func (a *chatApp) refreshSessions() {
	a.session.sessions = a.backend.ListSessions()
	a.syncSessionID(a.backend.SessionID())
}

// rebuildChat 切换会话后重建对话区：按新会话历史重建回合流。
func (a *chatApp) rebuildChat() {
	a.entries = nil
	a.nextTurn = 0
	a.currentTurn = nil
	a.conv = chat.ConversationState{}
	a.restoreHistory()
}

// restoreHistory 启动时把跨重启持久化的回合摘要恢复为对话记录。
// Result/Error 还原失败与取消状态；Steps/Notices/Todos 还原工具步骤、
// 系统提示行与计划快照，避免重启后只剩光秃秃的 Prompt/Final。
func (a *chatApp) restoreHistory() {
	for _, ts := range a.backend.HistoryTurns() {
		// 回合内系统提示行在回合卡之前（与实时事件顺序一致）。
		for _, line := range ts.Notices {
			a.entries = append(a.entries, convEntry{system: line})
		}
		tr := a.appendTurn(ts.Prompt, chat.Completed)
		tr.final = ts.Final
		for _, st := range ts.Steps {
			a.nextTool++
			tr.tools = append(tr.tools, toolCall{
				id:     fmt.Sprintf("tool-%d", a.nextTool),
				action: st.Action,
				detail: st.Detail,
				output: st.Output,
				status: toolEndStatus(st.Status),
			})
		}
		switch ts.Result {
		case "error", "max_tokens":
			tr.status = chat.Failed
			tr.errText = ts.Error
			if tr.errText == "" {
				tr.errText = "回合执行失败"
			}
		case "cancelled":
			tr.status = chat.Cancelled
			tr.stopNote = "回合已被用户中断"
		}
		if ts.Todos != nil { // nil = 落盘数据无计划，不覆盖当前计划
			a.snapshots.todos = append([]backend.Todo(nil), ts.Todos...)
		}
	}
	a.currentTurn = nil // 恢复的全部是已结束回合
}
