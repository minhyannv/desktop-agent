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
		// 待办条、本会话文件变更条、输入区、上下文状态在所有分支都渲染（空会话也保持一致）。
		a.todoSection(c)
		a.changesSection(c)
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
		if prompt != "" || len(tr.files) > 0 {
			chat.Message(c, true, func(c *ui.Context) {
				chat.Bubble(c, func(c *ui.Context) {
					renderTurnPrompt(c, prompt, tr.steers, tr.files)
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
				if prompt != "" {
					if btn := components.IconButton(c, lucide.Copy(), "复制输入", components.IconButtonPlain); btn.Clicked() {
						a.copyText(prompt, "已复制输入")
					}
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

// renderTurnPrompt 渲染用户气泡内容：附件文件名行、用户原始输入与运行中插入的引导消息。
// 附件标签由结构化 files 路径派生（不拼进 prompt 文本），复制/编辑/重试均只操作纯输入。
func renderTurnPrompt(c *ui.Context, prompt string, steers []string, files []string) {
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
				components.Text(c, "图片附件："+strings.Join(names, "、")).FontSize(fontCaption).TextColor(t.TextMuted)
			}
		}
		if prompt != "" {
			ui.Text(c, prompt).Selectable()
		}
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
		// 重试始终用结构化原始输入与附件路径（实时与历史恢复一致），不解析 prompt 文本。
		a.draft = tr.prompt
		a.pendingFiles = append([]string(nil), tr.files...)
		if len(a.pendingFiles) > 0 {
			a.warnAttachmentSupport()
		}
		a.send()
	}
}
