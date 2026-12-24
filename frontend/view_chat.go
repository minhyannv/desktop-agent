package frontend

import (
	"fmt"
	"net/url"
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
		a.showNotice("没有可复制的内容", false)
		return
	}
	if a.win != nil {
		if err := mygo.Clipboard.Write(transfer.TextData(text)); err != nil {
			a.showNotice("复制失败："+err.Error(), false)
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
		// 待办条、输入区、上下文状态在所有分支都渲染（空会话也保持一致）。
		a.todoSection(c)
		a.slashHint(c)
		a.composer(c)
		a.contextBar(c)
	})
	// 历史抽屉是覆盖全窗口的浮层，与页面主体分离渲染，不塞进页头操作行。
	a.historyDrawer(c)
}

// welcome 渲染空会话欢迎页：图标 + 标题 + 建议提问按钮（点击即发送）。
// 尚未配置模型时优先引导去设置页。
func (a *chatApp) welcome(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).FillWidth().Grow(1).AlignItems(ui.Center).Justify(ui.Center).Gap(space10).Children(func() {
		components.Icon(c, lucide.Sparkles).Size(28, 28).TextColor(t.Accent)
		components.Text(c, a.tr("有什么可以帮你？")).FontSize(fontPage).Bold()
		if len(a.model.models) == 0 {
			components.Text(c, a.tr("尚未配置模型")).FontSize(fontSmall).TextColor(t.TextMuted)
			// 设置是全局弹窗，不占导航页：必须走 openSettings。
			if btn := components.Button(c, a.tr("去设置"), components.ButtonPrimary); btn.Clicked() {
				a.openSettings()
			}
			return
		}
		ui.Row(c).MaxWidth(560).Wrap().Justify(ui.Center).Gap(space8).Margin(space20, 0, 0, 0).Children(func() {
			for _, s := range suggestions {
				s := s
				if components.Button(c, a.tr(s), components.ButtonOutline).Clicked() {
					a.draft = s
					a.send()
				}
			}
		})
	})
}

// turnView 渲染一个回合：外层是用户输入气泡（正文 + 运行中补充），
// 其下是独立的复制输入图标，再往下是 chat.Turn 承载的工具步骤与 markdown 回复。
// 运行中把已定稿文本与流式增量拼在一起渲染，Commit 后增量清零、final 累积。
func (a *chatApp) turnView(c *ui.Context, tr *turnRecord) {
	prompt := tr.prompt
	working := "正在处理…"
	if tr.stream != "" {
		working = "正在输出…"
	} else if tr.reasoningStream != "" {
		working = "正在思考…"
	}
	opts := chat.TurnOptions{
		ID:      tr.id,
		Status:  tr.status,
		Summary: fmt.Sprintf("执行了 %d 个工具", len(tr.tools)),
		Working: working,
		// 用户输入气泡由外层单独渲染：chat.Turn 会把 Prompt 内容整个塞进
		// 气泡里，复制图标放进 Prompt 就会和输入文字挤在同一气泡中。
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
				// 子代理进度嵌在 task 工具行内部：展开即见轮次与工具，汇总输出附在步骤末尾。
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
	reasoning := tr.thinking
	if tr.reasoningStream != "" {
		if reasoning != "" {
			reasoning += "\n\n"
		}
		reasoning += tr.reasoningStream
	}
	if body != "" || reasoning != "" {
		rendered := body
		shownReasoning := reasoning
		opts.Final = func(c *ui.Context) {
			ui.Column(c).FillWidth().MinWidth(0).Gap(space10).Children(func() {
				if shownReasoning != "" {
					renderTurnThinking(c, tr, shownReasoning)
				}
				if rendered != "" {
					markdown.View(c, rendered, &a.md)
					if tr.status == chat.Completed || tr.status == chat.Cancelled {
						ui.Row(c).FillWidth().Justify(ui.Start).Children(func() {
							if btn := components.IconButton(c, lucide.Copy(), "复制回复", components.IconButtonPlain); btn.Clicked() {
								a.copyText(body, "已复制回复")
							}
						})
					}
				}
			})
		}
	}
	switch {
	case tr.status == chat.Cancelled:
		// 主动停止是中性状态：不用红色错误样式。
		note := tr.stopNote
		opts.Footer = func(c *ui.Context) {
			ui.Row(c).Gap(space8).AlignItems(ui.Center).Children(func() {
				components.Text(c, note).FontSize(fontCaption).TextColor(c.Theme().TextMuted).Selectable()
				a.retryButton(c, tr)
			})
		}
	case tr.errText != "":
		errText := tr.errText
		opts.Footer = func(c *ui.Context) {
			ui.Row(c).Gap(space8).AlignItems(ui.Center).Children(func() {
				components.Icon(c, lucide.CircleAlert).Size(13, 13).TextColor(c.Theme().Danger)
				components.Text(c, errText).FontSize(fontCaption).TextColor(c.Theme().Danger).Selectable()
				a.retryButton(c, tr)
			})
		}
	}
	// 用户输入气泡与回复分离渲染：气泡内只放输入正文，复制图标作为气泡
	// 下方独立一行（右对齐，与气泡同侧），不再和输入文字挤在同一个气泡里。
	t := c.Theme()
	// 不用外层 Gap：气泡自带 8px 下内边距，复制图标紧贴气泡即可让正文到图标
	// 保持 ~10px，与回复侧 Gap(10) 一致；图标行再用下边距隔开与回复的距离。
	ui.Column(c).FillWidth().MinWidth(0).Shrink(0).Children(func() {
		if prompt != "" {
			chat.Message(c, true, func(c *ui.Context) {
				chat.Bubble(c, func(c *ui.Context) {
					renderTurnPrompt(c, prompt, tr.steers)
				})
			})
			ui.Row(c).FillWidth().Justify(ui.End).AlignItems(ui.Center).Gap(space4).Margin(space2, 0, t.Space(2), 0).Children(func() {
				if tr.turnIndex >= 0 && !a.runningNow() {
					if btn := components.Button(c, a.tr("编辑"), components.ButtonGhost); btn.Clicked() {
						a.startEditTurn(tr)
					}
					if btn := components.Button(c, a.tr("分支"), components.ButtonGhost); btn.Clicked() {
						a.branchFromTurn(tr.turnIndex)
					}
				}
				if btn := components.IconButton(c, lucide.Copy(), "复制输入", components.IconButtonPlain); btn.Clicked() {
					a.copyText(prompt, "已复制输入")
				}
			})
		}
		chat.Turn(c, &tr.state, opts)
	})
}

// renderTurnThinking 渲染模型思考过程（可折叠）：标题行带状态与收起/展开入口，
// 展开时在弱化背景块中展示思考全文。默认展开，折叠状态按回合独立保存。
func renderTurnThinking(c *ui.Context, tr *turnRecord, text string) {
	t := c.Theme()
	ui.Column(c).FillWidth().MinWidth(0).Gap(space6).Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(space6).Children(func() {
			components.Icon(c, lucide.Lightbulb()).Size(13, 13).Shrink(0).TextColor(t.TextMuted)
			components.Text(c, "思考过程").FontSize(fontCaption).Bold().TextColor(t.TextMuted)
			if tr.reasoningStream != "" {
				components.Text(c, "思考中…").FontSize(fontCaption).TextColor(t.Accent)
			}
			ui.Box(c).Grow(1)
			toggle := "收起"
			if tr.thinkingCollapsed {
				toggle = "展开"
			}
			if btn := components.Button(c, toggle, components.ButtonGhost); btn.Clicked() {
				tr.thinkingCollapsed = !tr.thinkingCollapsed
			}
		})
		if !tr.thinkingCollapsed {
			ui.Box(c).FillWidth().MinWidth(0).Padding(space8, space12).Radius(radiusSM).
				Background(t.Background.Mix(t.Text, .03)).
				BorderWidth(0, 0, 0, 2).BorderColor(t.Border).Children(func() {
				components.Text(c, text).FontSize(fontCaption).TextColor(t.TextMuted).Selectable()
			})
		}
	})
}

// renderTurnPrompt 渲染用户气泡内容：提示词与运行中插入的引导消息。
// 引导消息与原始提示同属当前回合，用副标签与左侧强调线区分，避免与下一回合混淆。
// 复制图标不在这里——它由 turnView 放在气泡外部下方，避免与输入正文挤在同一气泡。
func renderTurnPrompt(c *ui.Context, prompt string, steers []string) {
	if len(steers) == 0 {
		ui.Text(c, prompt).Selectable()
		return
	}
	t := c.Theme()
	ui.Column(c).MinWidth(0).Gap(space6).Children(func() {
		ui.Text(c, prompt).Selectable()
		for _, steer := range steers {
			ui.Column(c).FillWidth().MinWidth(0).Gap(space2).
				Padding(6, 0, 0, 8).BorderWidth(0, 0, 0, 2).BorderColor(t.Accent.Alpha(.55)).
				Children(func() {
					components.Text(c, "运行中补充").FontSize(fontCaption).TextColor(t.TextMuted)
					ui.Text(c, steer).Selectable()
				})
		}
	})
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
	if btn := components.Button(c, a.tr("重试"), components.ButtonGhost); btn.Clicked() {
		if strings.TrimSpace(a.draft) != "" || len(a.pendingFiles) > 0 {
			a.showNotice("输入框还有未发送内容或附件，请先发送或清空后再重试", false)
			return
		}
		input, hasAtt := splitAttachmentMarker(tr.prompt)
		if len(tr.files) > 0 {
			// 本进程内的回合保留了附件路径：一并恢复，避免把展示用标记当正文重发。
			a.draft = input
			a.pendingFiles = append([]string(nil), tr.files...)
			a.warnAttachmentSupport()
			a.send()
			return
		}
		if hasAtt {
			// 历史恢复的回合只有展示标记、没有附件路径：填回原始文本，提示重新添加附件。
			a.draft = input
			a.showNotice("该回合包含附件，已填回原始文本，请重新添加附件后发送", false)
			return
		}
		a.draft = input
		a.send()
	}
}

// contextBar 渲染对话区底部状态行（输入框下方右侧）：上下文占用进度条 +
// token 估算与百分比文字。接近阈值以警示色、压缩中以强调色提示。
func (a *chatApp) contextBar(c *ui.Context) {
	u := a.ctxUsage
	usage := a.snapshots.usage
	hasUsage := usage.Session.Calls > 0
	if u.Tokens <= 0 && !hasUsage {
		return
	}
	t := c.Theme()
	ui.Row(c).FillWidth().Justify(ui.End).Gap(space8).AlignItems(ui.Center).Padding(0, space4).Children(func() {
		if hasUsage {
			b := usage.Session
			label := fmt.Sprintf("本会话 %d tokens", b.PromptTokens+b.CompletionTokens)
			components.Text(c, label).FontSize(fontCaption).TextColor(t.TextMuted)
		}
		if u.Tokens <= 0 {
			return
		}
		tokens := fmt.Sprintf("%d", u.Tokens)
		if u.Tokens >= 1000 {
			tokens = fmt.Sprintf("%.1fk", float64(u.Tokens)/1000)
		}
		text := "上下文 ~" + tokens + " tokens（" + fmt.Sprint(u.Percent) + "%）"
		color := t.TextMuted
		if u.Compacting || a.compactingNow {
			// 压缩事件即时置位：短压缩可能整个发生在两次 2 秒轮询之间。
			text = "正在压缩上下文… " + text
			color = t.Accent
		} else if u.NearLimit {
			color = t.Warning
		}
		// 占用进度条：组件库标准 Progress，颜色跟随主题强调色。
		ui.Box(c).Width(80).Children(func() {
			components.Progress(c, float64(u.Percent)/100)
		})
		components.Text(c, text).FontSize(fontCaption).TextColor(color)
	})
}

// composerAccessory 渲染输入框底部左侧的附件/图片/音频按钮与模型选择器。
func (a *chatApp) composerAccessory(c *ui.Context) {
	disabled := a.runningNow() || a.editingTurn >= 0
	ui.Row(c).AlignItems(ui.Center).Gap(space2).MinWidth(0).Children(func() {
		if btn := components.IconButton(c, lucide.Paperclip(), a.tr("添加附件"), components.IconButtonCompact).
			Disabled(disabled); btn.Clicked() {
			a.pickAttachments()
		}
		if btn := components.IconButton(c, lucide.ImagePlus(), a.tr("添加图片"), components.IconButtonCompact).
			Disabled(disabled); btn.Clicked() {
			a.pickImages()
		}
		if btn := components.IconButton(c, lucide.AudioLines(), a.tr("添加音频"), components.IconButtonCompact).
			Disabled(disabled); btn.Clicked() {
			a.pickAudio()
		}
		a.modelPickerView(c)
	})
}

// composerAttachments 渲染 Composer 上方的编辑提示与待发送附件列表。
func (a *chatApp) composerAttachments(c *ui.Context) {
	if a.editingTurn >= 0 {
		components.Badge(c, fmt.Sprintf("正在编辑第 %d 回合消息", a.editingTurn+1), components.BadgeOptions{Tone: components.BadgeWarning})
		if btn := components.Button(c, "取消编辑", components.ButtonGhost); btn.Clicked() {
			a.editingTurn = -1
		}
	}
	for i, p := range a.pendingFiles {
		i, p := i, p
		name := filepath.Base(p)
		res := chat.Attachment(c, chat.AttachmentOptions{
			Label:       name,
			RemoveLabel: "移除附件",
			Icon:        attachmentIcon(p),
		})
		if res.Remove {
			a.pendingFiles = append(a.pendingFiles[:i], a.pendingFiles[i+1:]...)
		}
	}
}

// attachmentIcon 按扩展名给待发送附件选择文件类型图标。
func attachmentIcon(path string) func() *ui.SVG {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp":
		return lucide.Image
	case ".mp3", ".wav":
		return lucide.AudioLines
	default:
		return lucide.FileText
	}
}

// pickAttachments 打开多选文件框，支持文本、图片、Word(.docx) 与音频。
func (a *chatApp) pickAttachments() {
	a.pickFiles("ui.pickAttachments", a.tr("添加附件"), nil)
}

// pickImages 只筛选支持的图片格式。
func (a *chatApp) pickImages() {
	a.pickFiles("ui.pickImages", a.tr("添加图片"), []mygo.FileFilter{{
		Name:       "图片",
		Extensions: []string{"png", "jpg", "jpeg", "webp", "gif", "bmp"},
	}})
}

// pickAudio 只筛选支持的音频格式（mp3/wav）。
func (a *chatApp) pickAudio() {
	a.pickFiles("ui.pickAudio", a.tr("添加音频"), []mygo.FileFilter{{
		Name:       "音频",
		Extensions: []string{"mp3", "wav"},
	}})
}

const maxPendingFiles = 8

func (a *chatApp) pickFiles(task, title string, filters []mygo.FileFilter) {
	chooseOpenPathsAsync(a, task, mygo.OpenDialogOptions{
		Title:    title,
		Multiple: true,
		Filters:  filters,
	}, func(paths []string, err error) {
		if err != nil {
			a.showNotice("打开文件选择框失败："+err.Error(), false)
			return
		}
		if parts := a.addPendingFiles(paths); len(parts) > 0 {
			a.showNotice(strings.Join(parts, "；"), false)
		}
	})
}

// addPendingFiles 把系统文件框选择的路径加入待发送附件，返回需要提示用户的问题与
// 当前模型能力降级提示（上限超出、旧版 .doc、视觉/音频不支持等）。
func (a *chatApp) addPendingFiles(paths []string) []string {
	overflow, rejected := false, 0
	for _, p := range paths {
		if p == "" {
			continue
		}
		if strings.EqualFold(filepath.Ext(p), ".doc") {
			rejected++
			continue // 后端不支持旧版 .doc，提前拒绝避免到发送时才报错
		}
		if len(a.pendingFiles) >= maxPendingFiles {
			overflow = true
			continue
		}
		dup := false
		for _, old := range a.pendingFiles {
			if old == p {
				dup = true
				break
			}
		}
		if !dup {
			a.pendingFiles = append(a.pendingFiles, p)
		}
	}
	var parts []string
	if overflow {
		parts = append(parts, fmt.Sprintf("附件最多 %d 个，已忽略超出部分", maxPendingFiles))
	}
	if rejected > 0 {
		parts = append(parts, "不支持旧版 .doc 附件，请另存为 .docx 或文本文件")
	}
	parts = append(parts, a.attachmentCapabilityWarnings()...)
	return parts
}

// attachmentCapabilityWarnings 返回当前模型不支持已选附件能力的提示列表。
func (a *chatApp) attachmentCapabilityWarnings() []string {
	if len(a.pendingFiles) == 0 {
		return nil
	}
	vision, audio := false, false
	apiKind := "chat"
	for _, m := range a.model.models {
		if m.Name == a.model.activeModel {
			vision = m.Vision
			audio = m.Audio
			if m.APIKind != "" {
				apiKind = m.APIKind
			}
			break
		}
	}
	hasImage, hasAudio := false, false
	for _, p := range a.pendingFiles {
		ext := strings.ToLower(filepath.Ext(p))
		switch ext {
		case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp":
			hasImage = true
		case ".mp3", ".wav":
			hasAudio = true
		}
	}
	var warnings []string
	if hasImage && !vision {
		warnings = append(warnings, "当前模型未启用视觉输入，图片附件将不会被发送")
	}
	if hasAudio && (apiKind == "anthropic" || apiKind == "responses") {
		warnings = append(warnings, "当前模型协议暂不支持音频输入，音频附件将不会被发送")
	} else if hasAudio && !audio {
		warnings = append(warnings, "当前模型未启用音频输入，音频附件将不会被发送")
	}
	return warnings
}

// warnAttachmentSupport 在添加附件或切换模型后提示当前模型不支持的能力。
func (a *chatApp) warnAttachmentSupport() bool {
	warnings := a.attachmentCapabilityWarnings()
	if len(warnings) == 0 {
		return false
	}
	a.showNotice(strings.Join(warnings, "；"), false)
	return true
}

// splitAttachmentMarker 拆分本地展示用 prompt 末尾的附件标记，返回原始输入与是否含附件。
func splitAttachmentMarker(prompt string) (string, bool) {
	if idx := strings.LastIndex(prompt, "\n[附件: "); idx >= 0 {
		return prompt[:idx], true
	}
	if strings.HasPrefix(prompt, "[附件: ") {
		return "", true
	}
	return prompt, false
}

// startEditTurn 进入编辑历史回合状态：把该回合提示词填回输入框，发送时截断重发。
func (a *chatApp) startEditTurn(tr *turnRecord) {
	if a.runningNow() || tr.turnIndex < 0 {
		return
	}
	if strings.TrimSpace(a.draft) != "" || len(a.pendingFiles) > 0 {
		a.showNotice("输入框还有未发送内容或附件，请先发送或清空后再编辑", false)
		return
	}
	prompt, hasAtt := splitAttachmentMarker(tr.prompt)
	a.editingTurn = tr.turnIndex
	a.pendingFiles = nil
	a.draft = prompt
	if hasAtt {
		a.showNotice("该回合包含附件，编辑重发不会携带原附件；如需带附件请取消编辑后重新发送", false)
	}
}

// branchFromTurn 从指定回合创建分支会话并切换过去。
func (a *chatApp) branchFromTurn(idx int) {
	if a.runningNow() || idx < 0 {
		return
	}
	var branchErr error
	runAsync(a, "ui.branchSession", func() {
		_, branchErr = a.backend.BranchSession(idx)
	}, func() {
		if branchErr != nil {
			a.showNotice("创建分支失败："+branchErr.Error(), false)
			return
		}
		a.refreshSessions()
		a.showNotice("已创建分支会话", true)
		a.pollSnapshotsAsync()
	})
}

// modelPickerView 渲染输入框卡片左下角的模型选择器（Composer.Accessory）。
// 选中即写盘并热切换；回合进行中也能切，但当前回合仍使用回合开头绑定的模型。
func (a *chatApp) modelPickerView(c *ui.Context) {
	label := "模型：" + a.model.activeModel
	if a.model.activeModel == "" {
		label = "选择模型"
	}
	health := make(map[string]backend.ModelHealthInfo, len(a.snapshots.modelHealth))
	for _, h := range a.snapshots.modelHealth {
		health[h.Name] = h
	}
	opts := make([]chat.Option, 0, len(a.model.models))
	for _, m := range a.model.models {
		if m.Disabled {
			continue
		}
		label := m.Name
		if m.ModelID != "" && m.ModelID != m.Name {
			label += " (" + m.ModelID + ")"
		}
		group := "OpenAI"
		if m.BaseURL != "" {
			if u, err := url.Parse(m.BaseURL); err == nil && u.Host != "" {
				group = u.Host
			}
		}
		if m.APIKind != "" && m.APIKind != "chat" {
			group += " · " + m.APIKind
		}
		detail := ""
		if m.ContextWindow > 0 {
			detail = fmt.Sprintf("%dk", m.ContextWindow/1000)
		}
		if m.Vision {
			if detail != "" {
				detail += " · "
			}
			detail += "视觉"
		}
		if h, ok := health[m.Name]; ok && h.Unavailable {
			label += " · 暂不可用"
		}
		opts = append(opts, chat.Option{ID: m.Name, Label: label, Group: group, Detail: detail})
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
	if err := a.backend.SetSessionModel(name); err != nil {
		a.showNotice("切换模型失败："+err.Error(), false)
		return
	}
	a.syncConfigNow()
	if !a.warnAttachmentSupport() {
		if a.runningNow() {
			a.showNotice("已切换到 "+name+"，当前回合继续用原模型，下一回合生效", true)
		} else {
			a.showNotice("已切换模型："+name, true)
		}
	}
}

// composer 渲染输入区：onevra Composer（Enter 发送 / Shift+Enter 换行）。
// Accessory 插槽放模型选择器（卡片底部左侧）；回合运行中显示 Stop，
// 此时有草稿仍显示发送按钮（文案改为「插入」，语义是 steering 当前回合）。
func (a *chatApp) composer(c *ui.Context) {
	placeholder, sendLabel := a.tr("输入消息"), a.tr("发送")
	if a.runningNow() {
		placeholder, sendLabel = a.tr("输入补充指令，插入当前回合下一步生效"), a.tr("插入")
	}
	opts := chat.ComposerOptions{
		Label:       "消息",
		Placeholder: placeholder,
		SendLabel:   sendLabel,
		StopLabel:   a.tr("停止"),
		Running:     a.runningNow(),
		Accessory:   a.composerAccessory,
	}
	if a.editingTurn >= 0 || len(a.pendingFiles) > 0 {
		opts.Attachments = a.composerAttachments
	}
	// Composer 只按文本是否为空控制发送按钮；仅带附件时临时注入零宽占位符，
	// 让发送按钮/Enter 可用，渲染后立即移除，不进入真实草稿与提交内容。
	draft := a.draft
	const attachmentOnlySpacer = "\u200b"
	injected := false
	if strings.TrimSpace(draft) == "" && len(a.pendingFiles) > 0 && !a.runningNow() && a.editingTurn < 0 {
		draft = attachmentOnlySpacer
		injected = true
	}
	res := chat.Composer(c, &draft, opts)
	if injected {
		draft = strings.TrimPrefix(draft, attachmentOnlySpacer)
	}
	a.draft = draft
	if res.Send {
		a.send()
	}
	if res.Stop {
		a.backend.Cancel()
	}
}

// steerTurn 把用户补充消息作为引导插入当前回合（steering）并更新本地展示；
// 失败返回原因，由调用方保留草稿并提示。
func (a *chatApp) steerTurn(text string) error {
	if err := a.backend.Steer(a.expandSlashInput(text)); err != nil {
		return err
	}
	if tr := a.liveTurn(); tr != nil {
		tr.steers = append(tr.steers, text)
	}
	return nil
}

// expandSlashInput 把以 "/" 开头且命中已启用插件命令的输入展开为提示词提交；
// 对话气泡/引导记录仍展示用户原始输入。用于提交新回合与运行中引导两条路径。
func (a *chatApp) expandSlashInput(text string) string {
	if strings.HasPrefix(text, "/") {
		if expanded, ok := a.backend.ExpandSlashCommand(text); ok && strings.TrimSpace(expanded) != "" {
			return expanded
		}
	}
	return text
}

// submitTurn 提交一轮新的用户输入并追加本地 Waiting 回合卡。
// 返回 false 表示引擎忙或已关闭，调用方负责提示并保留草稿。
func (a *chatApp) submitTurn(text string) bool {
	// 斜杠命令薄层：输入以 "/" 开头且命中已启用插件命令时，展开为提示词提交；
	// 对话气泡仍展示用户原始输入。
	submit := a.expandSlashInput(text)
	files := append([]string(nil), a.pendingFiles...)
	if len(files) > 0 {
		if !a.backend.SubmitWithFiles(submit, files) {
			return false
		}
		a.pendingFiles = nil
	} else if !a.backend.Submit(submit) {
		return false
	}
	a.session.historyExpanded = false
	display := text
	if len(files) > 0 {
		names := make([]string, 0, len(files))
		for _, p := range files {
			names = append(names, filepath.Base(p))
		}
		if strings.TrimSpace(display) != "" {
			display += "\n"
		}
		display += "[附件: " + strings.Join(names, ", ") + "]"
	}
	tr := a.appendTurn(display, chat.Waiting)
	if len(files) > 0 {
		tr.files = append([]string(nil), files...)
	}
	return true
}

// slashHint 在输入框上方展示匹配的斜杠命令建议（点击填入命令名）。
func (a *chatApp) slashHint(c *ui.Context) {
	draft := strings.TrimSpace(a.draft)
	if !strings.HasPrefix(draft, "/") || len(a.snapshots.slashCommands) == 0 {
		return
	}
	token := draft[1:]
	if strings.ContainsAny(token, " \t") {
		return // 已开始输入参数，不再占位提示
	}
	var matched []backend.SlashCommandInfo
	for _, cmd := range a.snapshots.slashCommands {
		if strings.HasPrefix(cmd.Name, token) {
			matched = append(matched, cmd)
		}
	}
	if len(matched) == 0 {
		return
	}
	t := c.Theme()
	ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(space8).Children(func() {
		components.Text(c, "斜杠命令：").FontSize(fontCaption).TextColor(t.TextMuted)
		for _, cmd := range matched {
			name := "/" + cmd.Name
			label := name
			if cmd.Description != "" {
				label += " · " + cmd.Description
			}
			if components.Button(c, label, components.ButtonOutline).Clicked() {
				a.draft = name + " "
			}
		}
	})
}

// send 由输入框 Enter、发送按钮或欢迎页 chip 触发（主线程）。
// 提交成功后追加一个 Waiting 状态的回合记录，后续事件由 handleEvent 归属到该回合。
// 发送即收起历史抽屉：新消息的回合流紧接着就要渲染，抽屉遮在上面没有意义。
func (a *chatApp) send() {
	text := strings.TrimSpace(a.draft)
	hasFiles := len(a.pendingFiles) > 0
	if text == "" && !hasFiles {
		return
	}
	if a.runningNow() {
		if hasFiles {
			a.showNotice("回合运行中不支持附件，请等待结束或移除附件", false)
			return
		}
		if err := a.steerTurn(text); err != nil {
			a.showNotice("插入当前回合失败："+err.Error(), false)
			return
		}
		a.draft = ""
		a.showNotice("已插入当前回合，下一步生效", true)
		return
	}
	if a.editingTurn >= 0 {
		if text == "" {
			return
		}
		idx := a.editingTurn
		a.truncateLocalFromTurn(idx)
		if err := a.backend.EditAndResend(idx, a.expandSlashInput(text)); err != nil {
			a.showNotice("编辑重发失败："+err.Error(), false)
			a.rebuildChat()
			return
		}
		a.editingTurn = -1
		a.pendingFiles = nil
		a.draft = ""
		a.appendTurn(text, chat.Waiting)
		a.session.historyExpanded = false
		return
	}
	// 通过统一引擎提交回合；引擎忙或附件读取失败时返回 false，必须给用户反馈。
	if !a.submitTurn(text) {
		if hasFiles {
			a.showNotice("提交失败：请检查附件格式/大小，或稍后重试", false)
		} else {
			a.showNotice("上一回合尚未结束，请稍后再发送", false)
		}
		return
	}
	a.draft = ""
}

// truncateLocalFromTurn 删除本地对话流中指定回合下标及之后的条目（编辑重发前）。
func (a *chatApp) truncateLocalFromTurn(idx int) {
	cut := len(a.entries)
	for i, e := range a.entries {
		if e.turn != nil && e.turn.turnIndex >= idx {
			cut = i
			break
		}
	}
	a.entries = a.entries[:cut]
	a.currentTurn = nil
}
