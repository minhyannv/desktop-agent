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
				components.Text(c, trText("快速提问")).FontSize(fontBody).Bold().Grow(1)
				components.Text(c, trText("Esc 隐藏")).FontSize(fontCaption).TextColor(t.TextMuted)
			})

			placeholder := trText("问点什么…")
			if a.runningNow() {
				placeholder = trText("继续追问…")
			}
			input := components.TextBox(c.Key("quick-input"), &a.quick.draft, components.TextBoxOptions{
				LeadingIcon: lucide.MessageCircle(),
			}).Label(trText("快速提问")).Placeholder(placeholder).
				FocusBind(&a.quick.focus, a.quick.focus)
			submitted := input.Submitted()

			if a.quick.err != "" {
				components.Text(c, a.quick.err).FontSize(fontCaption).TextColor(t.Danger).
					MaxLines(1).Ellipsis("…")
			}

			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(controlGap).Children(func() {
				if a.runningNow() {
					components.Text(c, trText("发送到当前回合")).FontSize(fontCaption).TextColor(t.TextMuted).
						Grow(1).MinWidth(0)
				} else {
					ui.Box(c).Grow(1)
				}
				if components.Button(c, trText("发送"), components.ButtonPrimary).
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
			a.quick.err = trText("插入当前回合失败：") + trErr(err)
			return
		}
		a.quick.draft, a.quick.err = "", ""
		a.showNotice(trText("已发送到当前回合，下一步生效"), true)
	} else {
		// 快速提问只提交输入框文本，不触碰主窗口待发送的附件（submitTextOnly 不带附件）。
		if err := a.submitTextOnly(text); err != nil {
			a.quick.err = trText("提交失败：") + trErr(err)
			return
		}
		a.quick.draft, a.quick.err = "", ""
		a.setNav("chat")
	}
	a.hideQuickPanel()
	a.showMainWindow()
}
