// view_chat.go：对话面板 —— 回合流、欢迎页、输入区与发送逻辑。
package frontend

import (
	"desktop-agent/backend"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/components/chat"
	"github.com/oneo-me/onevra/source/icons/lucide"
)

// suggestions 是空会话时欢迎页展示的建议提问。
var suggestions = []string{
	"总结一下当前项目的进展",
	"帮我梳理一下当前项目的代码结构",
	"看看现在有哪些定时任务",
	"给我讲讲你都能做什么",
}

// chatView 渲染对话面板：会话栏、回合流（或欢迎页）、待办条、
// Composer 输入区与上下文状态行。
func (a *chatApp) chatView(c *ui.Context) {
	pageLayout(c, func() {
		a.sessionBar(c)
		if len(a.entries) == 0 && !a.runningNow() {
			a.welcome(c)
		} else {
			chat.Conversation(c, &a.conv, "回到底部", func(c *ui.Context) {
				for i := range a.entries {
					e := a.entries[i]
					if e.turn != nil {
						a.turnView(c, e.turn)
					} else {
						components.Text(c, e.system).FontSize(fontCaption).TextColor(c.Theme().TextMuted).Selectable()
					}
				}
			})
		}
		// 待办条、输入区、上下文状态在所有分支都渲染（空会话也保持一致）
		a.todoSection(c)
		a.composer(c)
		a.contextBar(c)
	})
}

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
		// 历史对话：全窗口遮罩 + 右侧全高抽屉（Esc / 遮罩点击收起）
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
// 状态机只用两个 bool：historyExpanded 是打开意图，historyOpen 是
// DialogBase 的 open 指针。Esc / 遮罩点击由 DialogBase 置 open=false，
// 这里同步清掉意图即完成关闭。旧实现用四个标志互相覆写来模拟退场动画，
// 动画未 settle 时会卡住抽屉、或导致下次点击打不开。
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
		// 面板绝对定位钉在窗口右缘，避免受遮罩居中布局影响
		panel.Absolute().Top(0).Right(0).Bottom(0)
		panel.Translate((1-progress)*historyDrawerWidth, 0)
		panel.Column().Width(historyDrawerWidth).Background(t.Background).
			Border(1, t.Border).Shadow(-8, 0, 30, 0, ui.RGBA(0, 0, 0, 0.2))
		panel.Children(func() {
			a.historyList(c)
		})
	})
	// Esc / 遮罩点击：DialogBase 已把 open 置 false，同步关闭意图
	if !a.session.historyOpen {
		a.session.historyExpanded = false
	}
}

// historyList 渲染右侧历史抽屉内容：标题栏 + 会话列表（含当前会话，高亮标记）。
// 点击切换会话，逐条删除（当前会话删除后后端自动切到最近会话）。
func (a *chatApp) historyList(c *ui.Context) {
	t := c.Theme()
	// 标题栏：标题 + 关闭按钮
	ui.Row(c).FillWidth().Padding(14, 16).AlignItems(ui.Center).Children(func() {
		components.Text(c, "历史对话").FontSize(fontBody).Bold().Grow(1)
		if btn := components.Button(c, "关闭", components.ButtonGhost); btn.Clicked() {
			a.session.historyExpanded = false
		}
	})
	// 会话列表：可滚动，占满抽屉剩余高度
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

// syncSessionID 把当前会话与后端对齐。后端在删除当前会话后会自动切到最近
// 会话，前端必须跟随并按新会话重建对话流；旧实现只在初始化时设一次 ID，
// 之后永不更新，会导致抽屉里「当前会话」判断错误、显示旧会话内容。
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

// welcome 渲染空会话欢迎页：图标 + 标题 + 建议提问按钮（点击即发送）。
// 尚未配置模型时优先引导去设置页。
func (a *chatApp) welcome(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).FillWidth().Grow(1).AlignItems(ui.Center).Justify(ui.Center).Gap(10).Children(func() {
		components.Icon(c, lucide.Sparkles).Size(28, 28).TextColor(t.Accent)
		components.Text(c, "有什么可以帮你？").FontSize(fontPage).Bold()
		if len(a.model.models) == 0 {
			components.Text(c, "尚未配置模型").FontSize(fontSmall).TextColor(t.TextMuted)
			// 设置是全局弹窗，不占导航页：这里必须走 openSettings，
			// 早期 setNav("settings") 已失效（view 无该分支，点了没反应）。
			if btn := components.Button(c, "去设置", components.ButtonPrimary); btn.Clicked() {
				a.openSettings()
			}
			return
		}
		ui.Row(c).MaxWidth(560).Wrap().Justify(ui.Center).Gap(8).Margin(20, 0, 0, 0).Children(func() {
			for _, s := range suggestions {
				s := s
				if components.Button(c, s, components.ButtonOutline).Clicked() {
					a.draft = s
					a.send()
				}
			}
		})
	})
}

// turnView 用 chat.Turn 渲染一个回合：提示词气泡 + 可折叠工具步骤 + markdown 回复。
// 运行中把已定稿文本与流式增量拼在一起渲染，Commit 后增量清零、final 累积。
func (a *chatApp) turnView(c *ui.Context, tr *turnRecord) {
	prompt := tr.prompt
	working := "正在处理…"
	if tr.stream != "" {
		working = "正在输出…"
	}
	opts := chat.TurnOptions{
		ID:      tr.id,
		Status:  tr.status,
		Summary: fmt.Sprintf("执行了 %d 个工具", len(tr.tools)),
		Working: working,
		Prompt:  func(c *ui.Context) { ui.Text(c, prompt).Selectable() },
	}
	if len(tr.tools) > 0 {
		acts := make([]chat.Activity, 0, len(tr.tools))
		for i := range tr.tools {
			tc := &tr.tools[i]
			act := chat.Activity{
				ID:     tc.id,
				Action: tc.action,
				Detail: tc.detail,
				Status: tc.status,
				State:  &tc.state,
				Mono:   true,
			}
			switch {
			case len(tc.subs) > 0:
				// 子代理进度嵌在 task 工具行内部：展开即见轮次与工具，
				// 不再单独成组排到工具列表之后。汇总输出附在步骤末尾。
				subs := tc.subs
				output := tc.output
				act.Mono = false
				act.MaxHeight = 320
				act.Content = func(c *ui.Context) {
					subagentDetail(c, subs, output)
				}
			case tc.output != "" || tc.fullOutput != "":
				output := tc.output
				if tc.fullOutput != "" {
					output = tc.fullOutput // 展开看全文（本次运行内）
				}
				act.Content = func(c *ui.Context) {
					ui.Text(c, output).FontSize(fontCaption).Selectable()
				}
			}
			acts = append(acts, act)
		}
		opts.Steps = []chat.Step{{
			ID:         tr.id + "-tools",
			Title:      fmt.Sprintf("执行了 %d 个工具", len(tr.tools)),
			Activities: acts,
			Group:      &tr.group,
		}}
	}
	body := tr.final
	if tr.stream != "" {
		if body != "" {
			body += "\n\n"
		}
		body += tr.stream
	}
	if body != "" {
		rendered := body
		opts.Final = func(c *ui.Context) {
			markdown.View(c, rendered, &a.md)
		}
	}
	switch {
	case tr.status == chat.Cancelled:
		// 主动停止是中性状态：不用红色错误样式
		note := tr.stopNote
		opts.Footer = func(c *ui.Context) {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				components.Text(c, note).FontSize(fontCaption).TextColor(c.Theme().TextMuted).Selectable()
				a.retryButton(c, tr)
			})
		}
	case tr.errText != "":
		errText := tr.errText
		opts.Footer = func(c *ui.Context) {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				components.Icon(c, lucide.CircleAlert).Size(13, 13).TextColor(c.Theme().Danger)
				components.Text(c, errText).FontSize(fontCaption).TextColor(c.Theme().Danger).Selectable()
				a.retryButton(c, tr)
			})
		}
	}
	chat.Turn(c, &tr.state, opts)
}

// subagentDetail 渲染 task 工具行展开后的子代理步骤：左侧竖线表示从属层级，
// 逐行显示轮次/工具与结果摘要，最后附子代理的汇总输出。
func subagentDetail(c *ui.Context, subs []subStep, output string) {
	t := c.Theme()
	ui.Column(c).FillWidth().MinWidth(0).Gap(8).Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Gap(6).
			Padding(0, 0, 2, 10).BorderWidth(0, 0, 0, 1).BorderColor(t.Border).
			Children(func() {
				for i := range subs {
					subStepRow(c, &subs[i])
				}
			})
		if output != "" {
			ui.Text(c, output).FontSize(fontCaption).Selectable()
		}
	})
}

// subStepRow 渲染一条子代理进度：状态点 + 动作 + 详情，结果只取首行摘要。
func subStepRow(c *ui.Context, ss *subStep) {
	t := c.Theme()
	color := t.TextMuted
	switch ss.status {
	case chat.Running:
		color = t.Accent
	case chat.Completed:
		color = t.Success
	case chat.Failed:
		color = t.Danger
	}
	ui.Column(c).FillWidth().MinWidth(0).Gap(2).Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(6, 6).Shrink(0).Radius(3).Background(color)
			components.Text(c, ss.action).Shrink(0).FontSize(fontCaption).FontWeight(500).TextColor(t.Text)
			if ss.detail != "" {
				components.Text(c, ss.detail).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").
					FontSize(fontCaption).TextColor(t.TextMuted)
			}
		})
		if line := firstLine(ss.output); line != "" {
			components.Text(c, line).FontSize(fontCaption).TextColor(t.TextMuted).SingleLine().Ellipsis("…")
		}
	})
}

// firstLine 返回文本首个非空行，用于进度行的一行结果摘要。
func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}

// retryButton 渲染失败/取消回合的「重试」按钮：重新提交原提示词。
// 回合进行中不渲染（引擎忙时重试只会得到「请稍候」提示）。
func (a *chatApp) retryButton(c *ui.Context, tr *turnRecord) {
	if a.runningNow() {
		return
	}
	if btn := components.Button(c, "重试", components.ButtonGhost); btn.Clicked() {
		a.draft = tr.prompt
		a.send()
	}
}

// contextBar 渲染对话区底部状态行（输入框下方右侧）：上下文占用进度条 +
// token 估算与百分比文字。接近阈值以警示色、压缩中以强调色提示。
func (a *chatApp) contextBar(c *ui.Context) {
	u := a.ctxUsage
	if u.Tokens <= 0 {
		return
	}
	t := c.Theme()
	ui.Row(c).FillWidth().Justify(ui.End).Gap(8).AlignItems(ui.Center).Padding(0, 4).Children(func() {
		tokens := fmt.Sprintf("%d", u.Tokens)
		if u.Tokens >= 1000 {
			tokens = fmt.Sprintf("%.1fk", float64(u.Tokens)/1000)
		}
		text := "上下文 ~" + tokens + " tokens（" + fmt.Sprint(u.Percent) + "%）"
		color := t.TextMuted
		if u.Compacting || a.compactingNow {
			// 压缩事件即时置位：短压缩可能整个发生在两次 2 秒轮询之间
			text = "正在压缩上下文… " + text
			color = t.Accent
		} else if u.NearLimit {
			color = t.Warning
		}
		// 占用进度条：组件库标准 Progress，颜色跟随主题强调色
		ui.Box(c).Width(80).Children(func() {
			components.Progress(c, float64(u.Percent)/100)
		})
		components.Text(c, text).FontSize(fontCaption).TextColor(color)
	})
}

// modelPickerView 渲染输入框卡片左下角的模型选择器（Composer.Accessory）。
// 选中即写盘并热切换；回合进行中也能切，但当前回合仍使用回合开头绑定的模型。
func (a *chatApp) modelPickerView(c *ui.Context) {
	label := "模型：" + a.model.activeModel
	if a.model.activeModel == "" {
		label = "选择模型"
	}
	opts := make([]chat.Option, 0, len(a.model.models))
	for _, m := range a.model.models {
		opts = append(opts, chat.Option{ID: m.Name, Label: m.Name})
	}
	res := chat.Picker(c, &a.model.modelPicker, chat.PickerOptions{
		Label:       label,
		Options:     opts,
		Selected:    a.model.activeModel,
		Width:       288,
		SearchLabel: "搜索模型",
		EmptyText:   "尚未配置模型，请到设置中添加",
	})
	if res.Chosen != "" && res.Chosen != a.model.activeModel {
		a.selectModel(res.Chosen)
	}
}

// selectModel 切换当前模型：失败给出明确原因，成功即时同步 UI 并回读确认。
func (a *chatApp) selectModel(name string) {
	if err := a.backend.SetActiveModel(name); err != nil {
		a.showNotice("切换模型失败："+err.Error(), false)
		return
	}
	a.syncConfigNow()
	if a.runningNow() {
		a.showNotice("已切换到 "+name+"，当前回合继续用原模型，下一回合生效", true)
	} else {
		a.showNotice("已切换模型："+name, true)
	}
}

// composer 渲染输入区：onevra Composer（Enter 发送 / Shift+Enter 换行）。
// Accessory 插槽放模型选择器（卡片底部左侧）；回合运行中显示 Stop。
func (a *chatApp) composer(c *ui.Context) {
	res := chat.Composer(c, &a.draft, chat.ComposerOptions{
		Label:       "消息",
		Placeholder: "输入消息",
		SendLabel:   "发送",
		StopLabel:   "停止",
		Running:     a.runningNow(),
		Accessory:   a.modelPickerView,
	})
	if res.Send {
		a.send()
	}
	if res.Stop {
		a.backend.Cancel()
	}
}

// send 由输入框 Enter、发送按钮或欢迎页 chip 触发（主线程）。
// 提交成功后追加一个 Waiting 状态的回合记录，后续事件由 handleEvent 归属到该回合。
// 发送即收起历史抽屉：新消息的回合流紧接着就要渲染，抽屉遮在上面没有意义。
func (a *chatApp) send() {
	text := strings.TrimSpace(a.draft)
	if text == "" {
		return
	}
	// 回合进行中且草稿非空时 Composer 仍提供「发送」按钮：
	// 静默吞掉输入等于没有任何反馈，明确提示并保留草稿。
	if a.runningNow() {
		a.showNotice("上一回合尚未结束，请稍后再发送", false)
		return
	}
	// 通过统一引擎提交回合；引擎忙时返回 false，必须给用户反馈而不是静默吞掉输入
	if !a.backend.Submit(text) {
		a.showNotice("上一回合尚未结束，请稍后再发送", false)
		return
	}
	a.draft = ""
	a.session.historyExpanded = false
	a.appendTurn(text, chat.Waiting)
}

// restoreHistory 启动时把跨重启持久化的回合摘要恢复为对话记录。
// Result/Error 还原失败与取消状态；Steps/Notices/Todos 还原工具步骤、
// 系统提示行与计划快照，避免重启后只剩光秃秃的 Prompt/Final。
func (a *chatApp) restoreHistory() {
	for _, ts := range a.backend.HistoryTurns() {
		// 回合内系统提示行在回合卡之前（与实时事件顺序一致）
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
