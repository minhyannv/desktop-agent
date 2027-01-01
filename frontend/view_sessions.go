package frontend

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/components/chat"
	"github.com/oneo-me/onevra/source/icons/lucide"

	"desktop-agent/backend"
)

// 会话生命周期与会话 UI：新建/切换/删除、历史抽屉与重启恢复。
// 与对话流渲染分离，避免 view_chat.go 同时承担两套状态机。

// newSessionAction 新建对话的统一动作（「新建对话」按钮与 Ctrl/Cmd+N
// 全局快捷键共用）：失败就地提示；成功收起历史抽屉、同步新会话 ID
// 并重建对话流，再经快照通道补拉。
// switchToChat 为 true 时先切回对话页（快捷键路径）。
func (a *chatApp) newSessionAction(switchToChat bool) {
	if a.blockingModalOpen() || a.ordinaryDialogOpenExcept("") {
		a.showNotice(trText("请先关闭当前弹窗"), false)
		return
	}
	if a.backend.NewSession() == "" {
		a.showNotice(trText("新建对话失败：回合仍在进行"), false)
		return
	}
	if switchToChat {
		a.setNav("chat")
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
	subtitle := trText("与 Desktop Agent 协作")
	turnCount := 0
	for _, e := range a.entries {
		if e.turn != nil {
			turnCount++
		}
	}
	if turnCount > 0 {
		subtitle = fmt.Sprintf(trText("%d 个回合"), turnCount)
	}
	pageHeader(c, trText("对话"), subtitle, func() {
		// 新建对话是对话页主操作：用 Primary 与历史对话（Ghost）拉开层级；
		// 当前模型只在输入框选择器展示，避免页头重复。
		if btn := components.Button(c, trText("新建对话"), components.ButtonPrimary).
			Disabled(a.runningNow()); btn.Clicked() {
			a.newSessionAction(false)
		}
		// 历史对话：全窗口遮罩 + 右侧全高抽屉（Esc / 遮罩点击收起）。
		if histBtn := components.Button(c, trText("历史对话"), components.ButtonGhost); histBtn.Clicked() {
			a.refreshSessions() // 打开时即时刷新，避免显示旧列表
			a.session.historyExpanded = !a.session.historyExpanded
		}
	})
}

// historyDrawerWidth 是历史抽屉宽度，也是滑入/滑出的位移距离。
const historyDrawerWidth = 420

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

// historyList 渲染右侧历史抽屉内容：带图标的标题栏 + 搜索 + 会话卡片列表。
// 每条会话是两行卡片：标题（点击切换，当前会话徽标）+ 时间与图标操作
// （导出/重命名/删除），替代原先挤在一行里的三个文字按钮。
func (a *chatApp) historyList(c *ui.Context) {
	t := c.Theme()
	// 头部：图标 + 标题 + 会话数，右上角关闭；沿用全局弹窗的视觉语言。
	ui.Box(c).FillWidth().Padding(space18, space20, space14, space20).Children(func() {
		ui.Row(c).FillWidth().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			components.Icon(c, lucide.MessagesSquare()).Size(20, 20).Shrink(0).TextColor(t.Accent)
			components.Text(c, trText("历史对话")).FontSize(fontDialog).Bold().Grow(1).MinWidth(0)
			if components.IconButton(c, lucide.X(), trText("关闭"), components.IconButtonPlain).Clicked() {
				a.session.historyExpanded = false
			}
		})
		// 副标题缩进与标题文字对齐（图标 20 + 间距 8）。
		ui.Box(c).FillWidth().Margin(space4, 0, 0, space28).Children(func() {
			components.Text(c, fmt.Sprintf(trText("%d 个会话"), len(a.session.sessions))).
				FontSize(fontCaption).TextColor(t.TextMuted)
		})
	})
	// 搜索框：带放大镜图标，会话多了以后按标题快速定位（忽略大小写）。
	if len(a.session.sessions) > 0 {
		ui.Box(c).FillWidth().Padding(0, space20, space14, space20).Children(func() {
			components.TextBox(c, &a.session.search, components.TextBoxOptions{LeadingIcon: lucide.Search()}).
				Placeholder(trText("搜索会话标题或消息内容")).Label(trText("搜索会话")).FillWidth().
				OnChange(func() { a.ensureSessionSearch(strings.TrimSpace(a.session.search)) })
		})
	}
	ui.Box(c).FillWidth().Height(1).Background(t.Border)

	q := strings.TrimSpace(a.session.search)
	scrollView(c, components.ScrollViewOptions{}).
		FillWidth().Grow(1).Padding(space12, space14, space20, space14).Gap(space8).Children(func() {
		if len(a.session.sessions) == 0 {
			emptyState(c, lucide.BotMessageSquare(), trText("暂无会话"), trText("发送第一条消息后会自动创建会话。"), "", nil)
			return
		}
		if q != "" {
			if !a.session.ready(q) {
				components.Text(c, trText("搜索中…")).FontSize(fontCaption).TextColor(c.Theme().TextMuted)
				return
			}
			if len(a.session.hits) == 0 {
				emptyState(c, lucide.BotMessageSquare(), trText("没有匹配的消息"), trText("换个关键词试试，或清空搜索框。"), "", nil)
				return
			}
			for _, hit := range a.session.hits {
				a.searchHitRow(c, hit)
			}
			return
		}
		for _, s := range a.session.sessions {
			a.sessionRow(c, s, s.ID == a.session.sessionID)
		}
	})
}

// ensureSessionSearch 在搜索词变化时异步执行全文搜索（窗口未就绪时同步）。
func (a *chatApp) ensureSessionSearch(q string) {
	token, search := a.session.searchState.begin(q)
	if !search {
		return
	}
	var hits []backend.SessionSearchHit
	runAsync(a, "ui.sessionSearch", func() {
		hits = a.backend.SearchSessions(q)
	}, func() {
		a.session.searchState.complete(token, q, hits)
	})
}

// searchHitRow 渲染一条全文搜索命中：标题 + 片段，点击切换到对应会话。
func (a *chatApp) searchHitRow(c *ui.Context, hit backend.SessionSearchHit) {
	t := c.Theme()
	title := hit.Title
	if title != "" {
		title = trBackendText(title)
	}
	if title == "" {
		title = trText("未命名会话")
	}
	ui.Box(c).FillWidth().Padding(space10, space12).Radius(cardRadius).
		Background(t.Surface).Border(1, t.Border).OnClick(func() {
		a.switchSessionAction(hit.SessionID)
	}).Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Gap(space4).Children(func() {
			ui.Row(c).FillWidth().Gap(controlGap).AlignItems(ui.Center).Children(func() {
				components.Text(c, title).FontSize(fontSmall).Bold().Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				field := hit.Field
				if hit.TurnIndex >= 0 {
					field = fmt.Sprintf(trText("第 %d 回合 · %s"), hit.TurnIndex+1, field)
				}
				components.Text(c, field).FontSize(fontCaption).TextColor(t.TextMuted)
			})
			components.Text(c, hit.Snippet).FontSize(fontCaption).TextColor(t.TextMuted).Selectable().MaxLines(2).Ellipsis("…")
		})
	})
}

// sessionRow 渲染一条会话卡片：标题（点击切换）+ 相对时间 + 图标操作。
// 当前会话用强调色背景与边框区分；标题超长单行省略，不再挤占操作区。
func (a *chatApp) sessionRow(c *ui.Context, s backend.SessionMeta, current bool) {
	t := c.Theme()
	title := s.Title
	if title != "" {
		title = trBackendText(title)
	}
	if title == "" {
		title = trText("未命名会话")
	}
	bg, border := t.Surface, t.Border
	if current {
		bg = t.Accent.Mix(t.Surface, .92)
		border = t.Accent.Alpha(.55)
	}
	ui.Box(c).Key("session-row-"+s.ID).FillWidth().Padding(space10, space12).Radius(cardRadius).
		Background(bg).Border(1, border).Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Gap(space6).Children(func() {
			// ① 标题：点击切换会话，当前会话带徽标；悬浮有轻微底色反馈。
			ui.Row(c).FillWidth().Gap(controlGap).AlignItems(ui.Center).Children(func() {
				titleBtn := ui.ButtonBase(c).Key("session-title-" + s.ID).Label(title).
					Grow(1).MinWidth(0).Justify(ui.Start).Padding(0).Background(ui.Color{})
				var face ui.Color
				resolved := false
				titleBtn.Draw(func(p *ui.Painter, r ui.Rect) {
					if !resolved {
						resolved = true
						if titleBtn.Hovered() {
							face = t.Text.Alpha(.08)
						}
					}
					if face.A > 0 {
						p.Fill(r, face, t.Radius)
					}
				})
				titleBtn.Children(func() {
					components.Text(c, title).FontSize(fontBody).FontWeight(600).
						SingleLine().Ellipsis("…")
				})
				if titleBtn.Clicked() {
					a.switchSessionAction(s.ID)
				}
				if current {
					components.Badge(c, trText("当前"), components.BadgeOptions{Tone: components.BadgeAccent})
				}
			})
			// ② 时间与操作：低频操作收进「⋯」菜单，行内只剩时间与菜单入口。
			ui.Row(c).FillWidth().Gap(space4).AlignItems(ui.Center).Children(func() {
				components.Text(c, fmtRelative(time.Unix(s.UpdatedAt, 0))).
					FontSize(fontCaption).TextColor(t.TextMuted).Grow(1).MinWidth(0).
					SingleLine().Ellipsis("…")
				cardMenuButton(c, func(m *ui.Menu) {
					if m.Item(trText("导出会话")).Chosen() {
						a.exportSession(s.ID, s.Title)
					}
					if m.Item(trText("重命名")).Chosen() {
						if a.rejectOtherOrdinaryDialog(dialogRename) {
							return
						}
						a.session.renameID = s.ID
						a.session.renameTitle = s.Title
						a.session.renameOpen = true
					}
					if it := m.Item(trText("删除会话")).Danger(); it.Chosen() {
						a.deleteSessionAction(s.ID, title)
					}
				})
			})
		})
	})
}

// switchSessionAction 切换会话：当前会话直接收起抽屉；失败保留抽屉并提示原因。
func (a *chatApp) switchSessionAction(id string) {
	if id == a.session.sessionID {
		a.session.historyExpanded = false
		return
	}
	if !a.backend.SwitchSession(id) {
		a.showNotice(trText("切换会话失败：会话不存在或回合仍在进行"), false)
		return
	}
	a.session.historyExpanded = false
	a.refreshSessions() // 同步 ID 并按新会话重建对话流
	a.pollSnapshotsAsync()
}

// deleteSessionAction 删除会话：经确认框二次确认，成功后刷新列表并跟随后端切换。
func (a *chatApp) deleteSessionAction(id, name string) {
	a.askConfirm(trText("删除会话"),
		trText("将永久删除「")+name+trText("」及其全部对话记录，此操作不可撤销。"),
		trText("删除"), func() {
			if !a.backend.DeleteSession(id) {
				a.showNotice(trText("删除失败：会话不存在或回合仍在进行"), false)
				return
			}
			delete(a.session.drafts, id)
			if id == a.session.sessionID {
				a.draft = ""
				a.pendingFiles = nil
			}
			a.refreshSessions() // 后端可能已自动切换会话
			a.pollSnapshotsAsync()
		})
}

// filterSessionMetas 按标题过滤会话：空查询返回原列表，忽略首尾空白与大小写；
// 无标题会话按前端展示的「未命名会话」参与匹配，保证搜得到也搜得准。
func filterSessionMetas(sessions []backend.SessionMeta, query string) []backend.SessionMeta {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return sessions
	}
	var out []backend.SessionMeta
	for _, s := range sessions {
		title := s.Title
		if title != "" {
			title = trBackendText(title)
		}
		if title == "" {
			title = trText("未命名会话")
		}
		if strings.Contains(strings.ToLower(title), q) {
			out = append(out, s)
		}
	}
	return out
}

// renameSessionDialog 渲染会话重命名浮层：只改索引标题，不改会话内容。
// 保存时校验非空，失败就地提示且保持浮层打开，成功关闭并刷新列表。
func (a *chatApp) renameSessionDialog(c *ui.Context) {
	if !a.session.renameOpen {
		return
	}
	frameDialog(c, &a.session.renameOpen, dialogSM, func() {
		t := c.Theme()
		ui.Column(c).FillWidth().Gap(sectionGap).Children(func() {
			dialogHeader(c, trText("重命名会话"), func() { a.session.renameOpen = false })
			components.Text(c, trText("标题最多 100 个字符，留空无效。")).
				FontSize(fontCaption).TextColor(t.TextMuted)
			components.TextBox(c, &a.session.renameTitle, components.TextBoxOptions{}).
				Placeholder(trText("会话标题")).FillWidth()
			dialogActions(c,
				dialogAction{label: trText("取消"), variant: components.ButtonOutline, onClick: func() {
					a.session.renameOpen = false
				}},
				dialogAction{label: trText("保存"), variant: components.ButtonPrimary, onClick: a.saveSessionRename},
			)
		})
	})
}

// saveSessionRename 校验并提交重命名：成功关闭浮层并刷新列表，失败保留浮层并提示。
func (a *chatApp) saveSessionRename() {
	title := strings.TrimSpace(a.session.renameTitle)
	if title == "" {
		a.showNotice(trText("会话标题不能为空"), false)
		return
	}
	if !a.backend.RenameSession(a.session.renameID, title) {
		a.showNotice(trText("重命名失败：会话不存在"), false)
		return
	}
	a.session.renameOpen = false
	a.refreshSessions()
}

// sanitizeExportName 清理会话标题中的文件系统非法字符（保留中文等 Unicode 字符），
// 并去掉末尾点与空格（Windows 不允许文件名以它们结尾）。
func sanitizeExportName(name string) string {
	var b strings.Builder
	for _, r := range name {
		if r < 0x20 || strings.ContainsRune(`<>:"/\|?*`, r) {
			b.WriteByte('_')
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimRight(strings.TrimSpace(b.String()), ". ")
}

// sessionExportFileName 生成导出默认文件名：会话标题（安全化、截断 40 字）+ 时间戳。
// 标题为空回退「未命名会话」；时间戳避免连续导出互相覆盖。
func sessionExportFileName(title string) string {
	name := strings.TrimSpace(title)
	if name == "" {
		name = trText("未命名会话")
	}
	name = sanitizeExportName(name)
	if r := []rune(name); len(r) > 40 {
		name = sanitizeExportName(string(r[:40]))
	}
	if name == "" {
		name = trText("会话")
	}
	return fmt.Sprintf(trText("会话-%s-%s.md"), name, time.Now().Format("20060102-150405"))
}

// sessionExportDefaultPath 返回保存对话框默认路径：用户主目录下的默认文件名，
// 取其失败时退化为裸文件名（由系统决定起始目录）。
func sessionExportDefaultPath(title string) string {
	name := sessionExportFileName(title)
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, name)
	}
	return name
}

// exportSession 调起系统保存对话框选择导出位置，用户确认后经后端写入所选路径。
// 对话框阻塞，放后台执行；默认路径在主线程先取值再传入，避免跨线程读状态。
func (a *chatApp) exportSession(id, title string) {
	if id == "" {
		return
	}
	chooseSavePathAsync(a, "ui.exportSession", mygo.SaveDialogOptions{
		Title:       trText("导出会话"),
		DefaultPath: sessionExportDefaultPath(title),
		ButtonLabel: trText("导出"),
		Filters:     []mygo.FileFilter{{Name: "Markdown", Extensions: []string{"md"}}},
	}, func(path string, err error) {
		if err != nil {
			a.showNotice(trText("打开保存对话框失败：")+trErr(err), false)
			return
		}
		if path == "" {
			return // 用户取消
		}
		a.writeSessionExport(id, path)
	})
}

// writeSessionExport 把指定会话写到用户选定路径并提示成败（对话框确认后的落盘步骤）。
func (a *chatApp) writeSessionExport(id, path string) {
	if err := a.backend.ExportSession(id, path); err != nil {
		a.showNotice(trText("导出会话失败：")+trErr(err), false)
		return
	}
	a.showNotice(trText("会话已导出：")+path, true)
}

// syncSessionID 把当前会话与后端对齐：后端删除当前会话后会自动切到最近会话，
// 前端跟随并按新会话重建对话流。
func (a *chatApp) syncSessionID(id string) {
	if id == "" || id == a.session.sessionID {
		return
	}
	a.rememberCurrentDraft()
	a.session.sessionID = id
	a.rebuildChat()
	a.restoreSessionDraft(id)
	a.applySessionModel(a.backend.Config().ActiveModel)
}

// applySessionModel 让输入区的当前模型与后端保持一致：defaultModel 是调用方已读到的
// 全局默认模型（不在本函数里重复调 Config），再叠加当前会话的覆盖。切到「没有覆盖」的
// 会话时必须回落到默认模型——只在新值非空时赋值会让上一个会话的覆盖模型残留在选择器
// 与视觉能力判断里，与实际请求不一致。
func (a *chatApp) applySessionModel(defaultModel string) {
	a.model.defaultModel = defaultModel
	active := defaultModel
	if m := a.backend.SessionModel(); m != "" {
		active = m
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
	if a.session.drafts == nil {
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

// refreshSessions 立即刷新会话列表并同步当前会话（按钮回调路径，不等轮询）。
func (a *chatApp) refreshSessions() {
	a.session.sessions = a.backend.ListSessions()
	a.syncSessionID(a.backend.SessionID())
	a.domains.session.markCommitted(a.backend.StateVersion())
	a.applySessionModel(a.backend.Config().ActiveModel)
}

// rebuildChat 切换会话后重建对话区：按新会话历史重建回合流。
func (a *chatApp) rebuildChat() {
	a.entries = nil
	a.nextTurn = 0
	a.currentTurn = nil
	a.pendingFiles = nil
	a.conv = chat.ConversationState{}
	a.restoreHistory()
}

// restoreHistory 启动时把跨重启持久化的回合摘要恢复为对话记录。
// Result/Error 还原失败与取消状态；Items 按时间线重建用户输入、工具步骤与
// 系统提示的顺序，Final/Thinking/Todos 还原回复、思考与计划快照。
func (a *chatApp) restoreHistory() {
	turns := a.backend.HistoryTurns()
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
			case backend.TurnItemKindNotice:
				tr.items = append(tr.items, turnItem{kind: backend.TurnItemKindNotice, text: it.Text})
			case backend.TurnItemKindTool:
				if it.Step == nil {
					continue
				}
				st := *it.Step
				a.nextTool++
				tr.tools = append(tr.tools, toolCall{
					id:     fmt.Sprintf("tool-%d", a.nextTool),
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
		tr.thinking = ts.Thinking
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
		a.snapshots.todos = append([]backend.Todo(nil), turns[len(turns)-1].Todos...)
	}
	a.currentTurn = nil // 恢复的全部是已结束回合
}
