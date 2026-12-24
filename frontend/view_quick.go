package frontend

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"
)

// quickView 渲染快速提问面板：单行输入框 + Enter/按钮提交。
// 回合运行中提交会作为引导消息插入当前回合；空闲时提交新回合并显示主窗口。
func (a *chatApp) quickView(c *ui.Context) {
	c.SetTheme(contentTheme(c))
	t := c.Theme()
	if c.Shortcut(0, ui.KeyEscape) {
		a.hideQuickPanel()
	}
	ui.Column(c).Fill().Padding(space8).Children(func() {
		ui.Column(c).Fill().Padding(space16, space18).Radius(radiusLG).
			Background(t.Background).Border(1, t.Border).
			Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.18)).Gap(space10).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(controlGap).Children(func() {
				components.Icon(c, lucide.Sparkles()).Size(16, 16).TextColor(t.Accent)
				components.Text(c, "快速提问").FontSize(fontBody).Bold().Grow(1)
				components.Text(c, "Esc 隐藏").FontSize(fontCaption).TextColor(t.TextMuted)
			})

			input := components.TextBox(c.Key("quick-input"), &a.quick.draft, components.TextBoxOptions{
				LeadingIcon: lucide.MessageCircle(),
			}).Label("快速提问").Placeholder("问点什么… Enter 发送").
				FocusBind(&a.quick.focus, a.quick.focus)
			submitted := input.Submitted()

			if a.quick.err != "" {
				components.Text(c, a.quick.err).FontSize(fontCaption).TextColor(t.Danger).
					MaxLines(1).Ellipsis("…")
			}

			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(controlGap).Children(func() {
				hint := "Enter 发送"
				if a.runningNow() {
					hint = "回合进行中：Enter 将插入当前回合"
				}
				components.Text(c, hint).FontSize(fontCaption).TextColor(t.TextMuted).
					Grow(1).MinWidth(0)
				if components.Button(c, "发送", components.ButtonPrimary).
					Disabled(strings.TrimSpace(a.quick.draft) == "").Clicked() {
					submitted = true
				}
			})
			if submitted {
				a.submitQuick()
			}
		})
	})
}

// submitQuick 提交快速提问：空闲时新开回合并切到对话页；运行中则插入当前回合。
// 成功后清空草稿并聚焦主窗口；失败保留草稿并在面板内展示原因。
func (a *chatApp) submitQuick() {
	text := strings.TrimSpace(a.quick.draft)
	if text == "" {
		return
	}
	if a.runningNow() {
		if err := a.steerTurn(text); err != nil {
			a.quick.err = "插入当前回合失败：" + err.Error()
			return
		}
		a.quick.draft, a.quick.err = "", ""
		a.showNotice("已插入当前回合，下一步生效", true)
	} else {
		// 快速提问只提交输入框文本，不得吞掉主窗口尚未发送的附件。
		pending := a.pendingFiles
		a.pendingFiles = nil
		submitted := a.submitTurn(text)
		a.pendingFiles = pending
		if !submitted {
			a.quick.err = "上一回合尚未结束，请稍后再试"
			return
		}
		a.quick.draft, a.quick.err = "", ""
		a.editingTurn = -1 // 新回合提交后退出主窗口的编辑重发态，避免后续误截断
		a.setNav("chat")
	}
	a.hideQuickPanel()
	a.showMainWindow()
}
