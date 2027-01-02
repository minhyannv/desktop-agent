package frontend

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/components/chat"
	"github.com/oneo-me/onevra/source/icons/lucide"

	"desktop-agent/backend"
)

// copyText 把文本写入系统剪贴板并给出提示；单测/窗口未就绪时不触碰原生剪贴板。
func (a *chatApp) copyText(text, okMsg string) {
	if strings.TrimSpace(text) == "" {
		a.showNotice(trText("没有可复制的内容"), false)
		return
	}
	if a.win != nil {
		if err := mygo.Clipboard.Write(transfer.TextData(text)); err != nil {
			a.showNotice(trText("复制失败：")+trErr(err), false)
			return
		}
	}
	a.showNotice(okMsg, true)
}

// suggestions 是空会话时欢迎页展示的建议提问。
var suggestions = []string{
	"总结项目进展",
	"梳理项目结构",
	"查看定时任务",
	"你能做什么",
}

// chatView 渲染对话面板：会话栏、回合流（或欢迎页）、待办条与 Composer 输入区。
// 未选择任务（没有当前会话）时不渲染对话与输入区，只引导先选工作区或新建任务。
func (a *chatApp) chatView(c *ui.Context) {
	if !a.hasSession(a.session.sessionID) {
		a.noSessionView(c)
		return
	}
	pageLayout(c, func() {
		a.sessionBar(c)
		if len(a.chat.entries) == 0 && !a.runningNow() {
			a.welcome(c)
		} else {
			a.conversation(c, func(c *ui.Context) {
				for i := range a.chat.entries {
					e := a.chat.entries[i]
					if e.turn != nil {
						a.turnView(c, e.turn)
					} else {
						components.Text(c, e.system).FontSize(fontCaption).TextColor(c.Theme().TextMuted).Selectable()
					}
				}
			})
		}
		// 待办条与输入区在所有分支都渲染（空会话也保持一致）。
		a.todoSection(c)
		a.slashHint(c)
		a.composer(c)
	})
}

// noSessionView 渲染未选择任务时的内容区引导：对话必须归属于工作区下的某个任务。
func (a *chatApp) noSessionView(c *ui.Context) {
	t := c.Theme()
	pageLayout(c, func() {
		ui.Column(c).FillWidth().Grow(1).AlignItems(ui.Center).Justify(ui.Center).Gap(space10).Children(func() {
			if len(a.workspace.list) == 0 {
				components.Icon(c, lucide.Folder()).Size(28, 28).TextColor(t.TextMuted)
				components.Text(c, trText("先添加本机工作区")).FontSize(fontPage).Bold()
				if components.Button(c, trText("+ 添加工作区"), components.ButtonPrimary).Clicked() {
					if a.rejectOtherOrdinaryDialog(dialogWorkspace) {
						return
					}
					a.pickWorkspace()
				}
				return
			}
			components.Icon(c, lucide.SquareTerminal()).Size(24, 24).TextColor(t.TextMuted)
			components.Text(c, trText("选择或新建任务")).FontSize(fontPage).Bold()
			components.Text(c, trText("在左侧工作区点击 + 新建任务")).FontSize(fontSmall).TextColor(t.TextMuted)
		})
	})
}

// workspaceLocation 在输入框底部模型选择器右侧弱化展示当前任务所属工作区的文件夹名：
// 悬浮显示完整路径，不提供点击复制等额外交互。隔离任务仍归属原工作区。
func (a *chatApp) workspaceLocation(c *ui.Context) {
	meta := a.sessionByID(a.session.sessionID)
	if meta == nil {
		return
	}
	path := ""
	for _, ws := range a.workspace.list {
		if ws.ID == meta.WorkspaceID && ws.Path != "" {
			path = ws.Path
			break
		}
	}
	if path == "" {
		path = meta.WorkDir
	}
	if path == "" {
		return
	}
	t := c.Theme()
	ui.Row(c).Key("workspace-location").AlignItems(ui.Center).Gap(space4).MinWidth(0).
		Tooltip(trText("工作区路径：") + path).Children(func() {
		components.Icon(c, lucide.Folder()).Size(12, 12).Shrink(0).TextColor(t.TextMuted)
		components.Text(c, workspaceBase(path)).FontSize(fontCaption).TextColor(t.TextMuted).
			SingleLine().Ellipsis("…")
	})
}

// welcome 渲染空会话欢迎页：图标 + 标题 + 建议提问按钮（点击即发送）。
// 尚未配置模型时优先引导去设置页。
func (a *chatApp) welcome(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).FillWidth().Grow(1).AlignItems(ui.Center).Justify(ui.Center).Gap(space10).Children(func() {
		components.Icon(c, lucide.Sparkles).Size(28, 28).TextColor(t.Accent)
		components.Text(c, trText("有什么可以帮你？")).FontSize(fontPage).Bold()
		if len(a.model.models) == 0 {
			components.Text(c, trText("尚未配置模型")).FontSize(fontSmall).TextColor(t.TextMuted)
			// 设置是全局弹窗，不占导航页：必须走 openSettings。
			if btn := components.Button(c, trText("去设置"), components.ButtonPrimary); btn.Clicked() {
				a.openSettings()
			}
			return
		}
		ui.Row(c).MaxWidth(560).Wrap().Justify(ui.Center).Gap(space8).Margin(space20, 0, 0, 0).Children(func() {
			for _, s := range suggestions {
				s := s
				prompt := trText(s)
				if components.Button(c, prompt, components.ButtonOutline).Clicked() {
					a.draft = prompt
					a.send()
				}
			}
		})
	})
}

// turnView 按时间线渲染一个回合：用户输入是普通气泡，连续工具条目聚合成
// 独立可折叠工具组，系统提示按 Timeline 顺序插入，最终回复在末尾。
// 等待后端消费的补充输入先以灰态“排队中”展示，生效后落到时间线实际位置。
func (a *chatApp) turnView(c *ui.Context, tr *turnRecord) {
	t := c.Theme()
	ui.Column(c).Key(tr.id).FillWidth().MinWidth(0).Shrink(0).Children(func() {
		items := tr.items
		if len(items) == 0 {
			items = []turnItem{{kind: backend.TurnItemKindUser}}
		}
		firstUser := true
		seg := 0
		var toolIdxs []int
		flushTools := func() {
			if len(toolIdxs) == 0 {
				return
			}
			a.renderToolGroup(c, tr, seg, toolIdxs)
			seg++
			toolIdxs = nil
		}
		for i := range items {
			it := items[i]
			switch it.kind {
			case backend.TurnItemKindUser:
				flushTools()
				var files []string
				if firstUser {
					files = tr.files
					firstUser = false
				}
				if it.text == "" && len(files) == 0 {
					continue
				}
				a.renderUserBubble(c, it.text, files)
			case backend.TurnItemKindThinking:
				flushTools()
				if it.text != "" && i < len(tr.items) {
					a.renderTurnThinking(c, &tr.items[i].collapsed, false, it.text)
				}
			case backend.TurnItemKindAssistant:
				flushTools()
				if it.text != "" {
					a.renderAssistantItem(c, it.text)
				}
			case backend.TurnItemKindNotice:
				flushTools()
				if it.text != "" {
					// 系统提示来自后端持久化（如「上下文已压缩」），按展示边界翻译。
					components.Text(c, trBackendText(it.text)).FontSize(fontCaption).TextColor(t.TextMuted).Selectable()
				}
			case backend.TurnItemKindTool:
				if it.toolIndex >= 0 && it.toolIndex < len(tr.tools) {
					toolIdxs = append(toolIdxs, it.toolIndex)
				}
			}
		}
		flushTools()
		for _, q := range tr.queued {
			a.renderQueuedPrompt(c, q)
		}
		a.renderTurnFinal(c, tr)
	})
}

// renderUserBubble 渲染一条普通用户输入气泡 + 独立复制按钮。
func (a *chatApp) renderUserBubble(c *ui.Context, text string, files []string) {
	t := c.Theme()
	chat.Message(c, true, func(c *ui.Context) {
		chat.Bubble(c, func(c *ui.Context) {
			renderTurnPrompt(c, text, files)
		})
	})
	ui.Row(c).FillWidth().Justify(ui.End).AlignItems(ui.Center).Gap(space4).Margin(space2, 0, t.Space(2), 0).Children(func() {
		if text != "" {
			if btn := components.IconButton(c, lucide.Copy(), trText("复制输入"), components.IconButtonPlain); btn.Clicked() {
				a.copyText(text, trText("已复制输入"))
			}
		}
	})
}

// renderQueuedPrompt 渲染排队中的用户输入（灰态，模型尚未消费）与「立即发送」操作：
// 点击后中断当前回合，把这条消息作为新回合发送。
func (a *chatApp) renderQueuedPrompt(c *ui.Context, text string) {
	t := c.Theme()
	chat.Message(c, true, func(c *ui.Context) {
		ui.Column(c).MinWidth(0).MaxWidth(540).Padding(9, 14, 8, 14).Gap(5).Radius(12).
			Border(1, t.Border).Background(t.Background.Mix(t.Text, .025)).Children(func() {
			renderTurnPrompt(c, text, nil)
			ui.Row(c).AlignItems(ui.Center).Gap(space6).Wrap().Children(func() {
				components.Text(c, trText("排队中…")).FontSize(fontCaption).TextColor(t.TextMuted)
				b := ui.ButtonBase(c).Label(trText("立即发送")).Padding(1, 6).Radius(t.Radius).
					Background(ui.Color{}).TextColor(t.TextMuted)
				hover := b.Hovered() || b.Focused()
				b.Children(func() {
					color := t.TextMuted
					if hover {
						color = t.Text
					}
					components.Text(c, trText("立即发送")).FontSize(fontCaption).TextColor(color).SingleLine()
				})
				if b.Clicked() {
					a.sendQueuedTextNow(text)
				}
			})
		})
	})
	ui.Row(c).Height(t.Space(2))
}

// toolActivity 把前端工具记录转换成 onevra 活动行配置。
func toolActivity(tc *toolCall) chat.Activity {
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
		subs := tc.subs
		output := tc.output
		act.Mono = false
		act.MaxHeight = 320
		act.Content = func(c *ui.Context) { subagentDetail(c, subs, output) }
	case tc.output != "" || tc.fullOutput != "":
		output := tc.output
		if tc.fullOutput != "" {
			output = tc.fullOutput
		}
		act.Content = func(c *ui.Context) { ui.Text(c, output).FontSize(fontCaption).Selectable() }
	}
	return act
}

// renderToolGroup 渲染一段连续工具步骤：独立折叠，默认运行中展开、完成后收起。
func (a *chatApp) renderToolGroup(c *ui.Context, tr *turnRecord, seg int, idxs []int) {
	t := c.Theme()
	for len(tr.segStates) <= seg {
		tr.segStates = append(tr.segStates, turnSegmentState{})
	}
	st := &tr.segStates[seg]
	live := tr.status == chat.Running || tr.status == chat.Waiting
	open := live
	if st.chosen {
		open = st.open
	}
	label := fmt.Sprintf(trText("执行了 %d 个工具"), len(idxs))
	ui.Column(c).Key(fmt.Sprintf("%s-tools-%d", tr.id, seg)).FillWidth().MinWidth(0).Gap(4).Children(func() {
		b := ui.ButtonBase(c).Label(label).Expanded(open).FillWidth().MinWidth(0).Height(26).Justify(ui.Start).
			AlignItems(ui.Center).Gap(6).Background(ui.Color{}).TextColor(t.TextMuted)
		hover := b.Hovered() || b.Focused()
		b.Children(func() {
			color := t.TextMuted
			if hover {
				color = t.Text
			}
			components.Text(c, label).MinWidth(0).SingleLine().Ellipsis("…").FontSize(12.5).FontWeight(500).TextColor(color)
			icon := lucide.ChevronRight
			if open {
				icon = lucide.ChevronDown
			}
			components.Icon(c, icon).Size(10, 10).Shrink(0).TextColor(t.TextMuted)
		})
		if b.Clicked() {
			st.chosen = true
			st.open = !open
			open = !open
		}
		if !open {
			return
		}
		ui.Column(c).FillWidth().MinWidth(0).Margin(0, 0, 0, 6).Padding(0, 0, 2, 12).
			BorderWidth(0, 0, 0, 1).BorderColor(t.Border).Gap(8).Children(func() {
			for _, idx := range idxs {
				if idx >= 0 && idx < len(tr.tools) {
					chat.ActivityRow(c, toolActivity(&tr.tools[idx]))
				}
			}
		})
	})
}

// renderAssistantItem 渲染时间线中的助手中间答复（与最终回复同样左对齐 Markdown）。
func (a *chatApp) renderAssistantItem(c *ui.Context, text string) {
	ui.Column(c).FillWidth().MinWidth(0).Gap(space4).Children(func() {
		markdown.View(c, text, &a.md)
		ui.Row(c).FillWidth().Justify(ui.Start).Children(func() {
			if btn := components.IconButton(c, lucide.Copy(), trText("复制回复"), components.IconButtonPlain); btn.Clicked() {
				a.copyText(text, trText("已复制回复"))
			}
		})
	})
}

// renderTurnFinal 渲染最终回复区（思考过程、Markdown 回复、复制与失败重试）。
func (a *chatApp) renderTurnFinal(c *ui.Context, tr *turnRecord) {
	working := trText("正在处理…")
	if tr.stream != "" {
		working = trText("正在输出…")
	} else if tr.reasoningStream != "" {
		working = trText("正在思考…")
	}
	opts := chat.TurnOptions{
		ID:      tr.id + "-final",
		Status:  tr.status,
		Working: working,
	}
	body := tr.final
	if tr.stream != "" {
		if body != "" {
			body += "\n\n"
		}
		body += tr.stream
	}
	// 已定稿的思考内容已按时间线位置渲染；最终区只承载当前轮尚未定稿的流式思考与正文。
	reasoning := tr.reasoningStream
	if body != "" || reasoning != "" {
		rendered := body
		shownReasoning := reasoning
		streamingReasoning := tr.reasoningStream != ""
		opts.Final = func(c *ui.Context) {
			ui.Column(c).FillWidth().MinWidth(0).Gap(space10).Children(func() {
				if shownReasoning != "" {
					a.renderTurnThinking(c, &tr.thinkingCollapsed, streamingReasoning, shownReasoning)
				}
				if rendered != "" {
					markdown.View(c, rendered, &a.md)
					if tr.status == chat.Completed || tr.status == chat.Cancelled {
						ui.Row(c).FillWidth().Justify(ui.Start).Children(func() {
							if btn := components.IconButton(c, lucide.Copy(), trText("复制回复"), components.IconButtonPlain); btn.Clicked() {
								a.copyText(body, trText("已复制回复"))
							}
						})
					}
				}
			})
		}
	}
	switch {
	case tr.status == chat.Cancelled:
		note := trBackendText(tr.stopNote)
		opts.Footer = func(c *ui.Context) {
			ui.Row(c).Gap(space8).AlignItems(ui.Center).Children(func() {
				components.Text(c, note).FontSize(fontCaption).TextColor(c.Theme().TextMuted).Selectable()
				a.retryButton(c, tr)
			})
		}
	case tr.errText != "":
		errText := trBackendText(tr.errText)
		opts.Footer = func(c *ui.Context) {
			ui.Row(c).Gap(space8).AlignItems(ui.Center).Children(func() {
				components.Icon(c, lucide.CircleAlert).Size(13, 13).TextColor(c.Theme().Danger)
				components.Text(c, errText).FontSize(fontCaption).TextColor(c.Theme().Danger).Selectable()
				a.retryButton(c, tr)
			})
		}
	}
	chat.Turn(c, &tr.state, opts)
}

// renderTurnThinking 渲染模型思考过程（可折叠）：标题行带状态与收起/展开入口，
// 展开时在弱化背景块中展示思考全文。默认展开，流式与定稿块各自保存折叠状态。
func (a *chatApp) renderTurnThinking(c *ui.Context, collapsed *bool, streaming bool, text string) {
	t := c.Theme()
	ui.Column(c).FillWidth().MinWidth(0).Gap(space6).Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(space6).Children(func() {
			components.Icon(c, lucide.Lightbulb()).Size(13, 13).Shrink(0).TextColor(t.TextMuted)
			components.Text(c, trText("思考过程")).FontSize(fontCaption).Bold().TextColor(t.TextMuted)
			if streaming {
				components.Text(c, trText("思考中…")).FontSize(fontCaption).TextColor(t.Accent)
			}
			ui.Box(c).Grow(1)
			toggle := trText("收起")
			if *collapsed {
				toggle = trText("展开")
			}
			if btn := components.Button(c, toggle, components.ButtonGhost); btn.Clicked() {
				*collapsed = !*collapsed
				// 新回合位于底部时展开/收起不把刚点击的标题行顶走。
				a.chat.conv.list.HoldPlace()
			}
		})
		if !*collapsed {
			ui.Box(c).FillWidth().MinWidth(0).Padding(space8, space12).Radius(radiusSM).
				Background(t.Background.Mix(t.Text, .03)).
				BorderWidth(0, 0, 0, 2).BorderColor(t.Border).Children(func() {
				components.Text(c, text).FontSize(fontCaption).TextColor(t.TextMuted).Selectable()
			})
		}
	})
}

// turnPromptText 把回合内各条用户输入按时间顺序拼接（空行分隔），供重试恢复草稿。
func turnPromptText(tr *turnRecord) string {
	parts := make([]string, 0, len(tr.items))
	for _, it := range tr.items {
		if it.kind == backend.TurnItemKindUser && it.text != "" {
			parts = append(parts, it.text)
		}
	}
	return strings.Join(parts, "\n\n")
}

// renderTurnPrompt 渲染一条用户气泡内容：附件文件名行与原始输入。
// 附件标签由结构化 files 路径派生（不拼进 prompt 文本）；空行分隔的段落逐段渲染
// 并留出段间距，长输入更易读，复制/重试仍只操作纯输入。
func renderTurnPrompt(c *ui.Context, prompt string, files []string) {
	t := c.Theme()
	ui.Column(c).MinWidth(0).Gap(space6).Children(func() {
		if len(files) > 0 {
			names := make([]string, 0, len(files))
			for _, f := range files {
				if strings.TrimSpace(f) != "" {
					names = append(names, filepath.Base(f))
				}
			}
			if len(names) > 0 {
				components.Text(c, trText("图片附件：")+strings.Join(names, trText("、"))).FontSize(fontCaption).TextColor(t.TextMuted)
			}
		}
		if paras := promptParagraphs(prompt); len(paras) > 0 {
			ui.Column(c).MinWidth(0).Gap(space8).Children(func() {
				for _, p := range paras {
					ui.Text(c, p).Selectable()
				}
			})
		}
	})
}

// promptParagraphs 按空行把用户输入拆成展示段落，保留段内换行与原始空白。
func promptParagraphs(prompt string) []string {
	normalized := strings.ReplaceAll(strings.ReplaceAll(prompt, "\r\n", "\n"), "\r", "\n")
	parts := strings.Split(normalized, "\n\n")
	paras := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.Trim(p, "\n")
		if strings.TrimSpace(p) == "" {
			continue
		}
		paras = append(paras, p)
	}
	return paras
}

// subagentDetail 渲染 task 工具行展开后的子代理步骤：左侧竖线表示从属层级，
// 逐行显示轮次/工具与结果摘要，最后附子代理的汇总输出。
func subagentDetail(c *ui.Context, subs []subStep, output string) {
	t := c.Theme()
	ui.Column(c).FillWidth().MinWidth(0).Gap(space8).Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Gap(space6).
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
	ui.Column(c).FillWidth().MinWidth(0).Gap(space2).Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(space8).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(6, 6).Shrink(0).Radius(radiusDot).Background(color)
			components.Text(c, ss.action).Shrink(0).FontSize(fontCaption).FontWeight(500).TextColor(t.Text)
			if ss.detail != "" {
				components.Text(c, trBackendText(ss.detail)).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").
					FontSize(fontCaption).TextColor(t.TextMuted)
			}
		})
		if line := firstLine(ss.output); line != "" {
			components.Text(c, trBackendText(line)).FontSize(fontCaption).TextColor(t.TextMuted).SingleLine().Ellipsis("…")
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
	if btn := components.Button(c, trText("重试"), components.ButtonGhost); btn.Clicked() {
		if strings.TrimSpace(a.draft) != "" || len(a.pendingFiles) > 0 {
			a.showNotice(trText("输入框还有未发送内容或附件，请先发送或清空后再重试"), false)
			return
		}
		// 重试始终用结构化原始输入与附件路径（实时与历史恢复一致），不解析 prompt 文本。
		a.draft = turnPromptText(tr)
		a.pendingFiles = append([]string(nil), tr.files...)
		if len(a.pendingFiles) > 0 {
			a.warnAttachmentSupport()
		}
		a.send()
	}
}
