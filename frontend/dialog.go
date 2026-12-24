package frontend

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"

	"desktop-agent/backend"
)

// askPermission 处理一次权限确认请求（回合 goroutine 调用，阻塞直至用户决策）。
// 状态置位经 win.Update 切到主线程渲染对话框，随后等待 perm.result 的决策；
// 已有未决请求时直接拒绝（回合内工具串行执行，此处仅防御并发路径）。
func (a *chatApp) askPermission(ctx context.Context, req backend.PermissionRequest) backend.PermissionDecision {
	if a.win == nil {
		return backend.PermissionDeny
	}
	ch := make(chan backend.PermissionDecision, 1)
	a.win.Update(func() {
		if a.perm.pending != nil {
			ch <- backend.PermissionDeny
			return
		}
		a.perm.pending = &req
		a.perm.result = ch
		a.perm.open = true
		a.notifyPermissionRequest(req)
	})
	select {
	case dec := <-ch:
		return dec
	case <-ctx.Done():
		// Stop/Shutdown：撤回弹窗并唤醒回合 goroutine，绝不让它悬挂在 channel 上。
		// 清 state 前比对通道身份，避免误撤后来新回合的弹窗。
		if a.win != nil {
			a.win.Update(func() {
				if a.perm.result == ch {
					a.perm.pending = nil
					a.perm.result = nil
					a.perm.open = false
				}
			})
		}
		return backend.PermissionDeny
	}
}

// resolvePermission 结算当前权限确认（主线程）：
// 清理待决状态并唤醒阻塞的回合 goroutine（决策经 perm.result 通道回传）。
func (a *chatApp) resolvePermission(dec backend.PermissionDecision) {
	req := a.perm.pending
	ch := a.perm.result
	if req == nil || ch == nil {
		return
	}
	a.perm.pending = nil
	a.perm.result = nil
	a.perm.open = false

	ch <- dec
}

// askUserQuestion 处理一次模型提问（回合 goroutine 调用，阻塞直至用户答复）。
// 与权限确认分开：这里没有「本会话允许」语义，关闭弹窗只表示未作答。
// win 为 nil 仅出现在单测/窗口未就绪时，直接置位不走 UI 线程。
func (a *chatApp) askUserQuestion(ctx context.Context, q backend.UserQuestion) backend.UserAnswer {
	if ctx == nil {
		ctx = context.Background()
	}
	ch := make(chan backend.UserAnswer, 1)
	setPending := func() {
		if a.askUser.pending != nil {
			ch <- backend.UserAnswer{Cancelled: true}
			return
		}
		copied := q
		copied.Options = append([]string(nil), q.Options...)
		a.askUser.pending = &copied
		a.askUser.result = ch
		a.askUser.open = true
		a.askUser.draft = "" // 每次提问都从空草稿开始，不残留上一次的输入
		a.askUser.focus++    // 请求输入框聚焦（FocusBind 目标值递增）
		a.notifyUserQuestion(copied)
	}
	if a.win != nil {
		a.win.Update(setPending)
	} else {
		setPending()
	}

	select {
	case ans := <-ch:
		return ans
	case <-ctx.Done():
		// Stop/Shutdown：撤回弹窗并唤醒回合 goroutine。比对通道身份，
		// 避免误撤后来新回合刚弹出的提问。
		clear := func() {
			if a.askUser.result == ch {
				a.askUser.pending = nil
				a.askUser.result = nil
				a.askUser.open = false
			}
		}
		if a.win != nil {
			a.win.Update(clear)
		} else {
			clear()
		}
		return backend.UserAnswer{Cancelled: true}
	}
}

// resolveUserQuestion 结算当前提问（主线程）：清待决状态并把答复回传回合 goroutine。
func (a *chatApp) resolveUserQuestion(ans backend.UserAnswer) {
	if a.askUser.pending == nil || a.askUser.result == nil {
		return
	}
	ch := a.askUser.result
	a.askUser.pending = nil
	a.askUser.result = nil
	a.askUser.open = false
	ch <- ans
}

// submitAskUserText 用输入框内容结算一次提问；空白输入忽略，避免误触
// 把空答复当成有效回答回传模型。
func (a *chatApp) submitAskUserText() {
	text := strings.TrimSpace(a.askUser.draft)
	if text == "" {
		return
	}
	a.resolveUserQuestion(backend.UserAnswer{Text: text})
}

// confirmRequest 是一次危险操作的二次确认请求。
type confirmRequest struct {
	title     string
	body      string
	action    string
	onConfirm func()
	onCancel  func()
}

// askConfirm 弹出二次确认（主线程调用）。取消 / Esc / 遮罩点击均不执行操作。
func (a *chatApp) askConfirm(title, body, action string, onConfirm func()) {
	a.askConfirmWithCancel(title, body, action, onConfirm, nil)
}

// askConfirmWithCancel 同 askConfirm，并允许取消路径回滚暂态（如开关指针）。
func (a *chatApp) askConfirmWithCancel(title, body, action string, onConfirm, onCancel func()) {
	a.confirm.pending = &confirmRequest{title: title, body: body, action: action, onConfirm: onConfirm, onCancel: onCancel}
	a.confirm.open = true
}

// resolveConfirm 结算一次确认（主线程）：清状态，approve 时执行 onConfirm，否则执行 onCancel。
func (a *chatApp) resolveConfirm(approve bool) {
	req := a.confirm.pending
	if req == nil {
		return
	}
	a.confirm.pending = nil
	a.confirm.open = false
	if approve {
		if req.onConfirm != nil {
			req.onConfirm()
		}
		return
	}
	if req.onCancel != nil {
		req.onCancel()
	}
}

// frameDialog 渲染标准模态浮层：半透明遮罩 + 居中面板（宽度参数化），
// 正文经 body 回调注入；Esc / 遮罩点击由 DialogBase 置 open=false。
// confirmDialog / permissionDialog / formDialog 共用，样式收敛到一处。
// 弹窗宽度令牌：确认与重命名 SM，权限与提问 MD，表单 LG，设置 XL。
const (
	dialogSM float32 = 420
	dialogMD float32 = 440
	dialogLG float32 = 560
	dialogXL float32 = 820
)

func frameDialog(c *ui.Context, open *bool, width float32, body func()) {
	t := c.Theme()
	// 窄窗口下收窄弹窗，避免面板超出窗口左右边缘。
	if w, _ := c.Size(); w > 0 && width > w-32 {
		width = max(0, w-32)
	}
	ui.DialogBase(c, open, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.4))
		panel.Background(t.Background).Radius(cardRadius).Border(1, t.Border).
			Shadow(0, 8, 30, 0, ui.RGBA(0, 0, 0, 0.2)).Padding(space18, space22).Width(width).
			MaxHeightPercent(92)
		panel.Children(body)
	})
}

// dialogHeader 渲染统一弹窗标题栏：标题统一字号 + 右上角关闭按钮。
// onClose 为 nil 时不渲染关闭按钮（极少数只需要正文的弹窗）。
func dialogHeader(c *ui.Context, title string, onClose func()) {
	dialogHeaderIcon(c, title, nil, ui.Color{}, onClose)
}

// dialogHeaderIcon 是带前置状态图标的 dialogHeader，用于确认/权限等警示类弹窗。
func dialogHeaderIcon(c *ui.Context, title string, icon *ui.SVG, iconColor ui.Color, onClose func()) {
	ui.Row(c).FillWidth().Gap(controlGap).AlignItems(ui.Center).Children(func() {
		if icon != nil {
			components.Icon(c, icon).Size(18, 18).Shrink(0).TextColor(iconColor)
		}
		components.Text(c, title).FontSize(fontDialog).Bold().Grow(1).MinWidth(0)
		if onClose != nil {
			if components.IconButton(c, lucide.X(), "关闭", components.IconButtonPlain).Clicked() {
				onClose()
			}
		}
	})
}

// dangerButton 渲染破坏性操作的主按钮（红色填充，区别于常规主操作）。
func dangerButton(c *ui.Context, label string) ui.Element {
	return components.Button(c, label, components.ButtonPrimary).
		Background(c.Theme().Danger)
}

// dialogAction 描述弹窗页脚的一个按钮。
type dialogAction struct {
	label    string
	variant  components.ButtonVariant
	danger   bool
	disabled bool
	onClick  func()
}

// dialogActions 渲染统一弹窗页脚：按钮靠右同行排列，危险主操作用 Danger 底色。
func dialogActions(c *ui.Context, actions ...dialogAction) {
	ui.Row(c).FillWidth().Wrap().Justify(ui.End).Gap(controlGap).Children(func() {
		for _, act := range actions {
			var btn ui.Element
			if act.danger {
				btn = dangerButton(c, act.label)
			} else {
				btn = components.Button(c, act.label, act.variant)
			}
			btn.Disabled(act.disabled)
			if btn.Clicked() && act.onClick != nil {
				act.onClick()
			}
		}
	})
}

// confirmDialog 渲染危险操作确认对话框（全局浮层，位于所有导航页之上）。
func (a *chatApp) confirmDialog(c *ui.Context) {
	req := a.confirm.pending
	if req == nil {
		return
	}
	frameDialog(c, &a.confirm.open, dialogSM, func() {
		ui.Column(c).FillWidth().Gap(sectionGap).Children(func() {
			dialogHeaderIcon(c, req.title, lucide.CircleAlert(), c.Theme().Warning, func() {
				a.resolveConfirm(false)
			})
			components.Text(c, req.body).FontSize(fontSmall).TextColor(c.Theme().Text).Selectable()
			dialogActions(c,
				dialogAction{label: "取消", variant: components.ButtonOutline, onClick: func() {
					a.resolveConfirm(false)
				}},
				dialogAction{label: req.action, danger: true, onClick: func() {
					a.resolveConfirm(true)
				}},
			)
		})
	})
	// Esc / 背景点击：DialogBase 置 open=false，按取消处理。
	if !a.confirm.open && a.confirm.pending != nil {
		a.resolveConfirm(false)
	}
}

// permissionDialog 渲染权限确认对话框（全局浮层）。
// Esc / 点击背景关闭（perm.open 被置 false）视为拒绝，避免回合 goroutine 悬挂。
// 决策两档：允许一次 / 本会话允许（当前会话内同一审批对象不再询问）。
// 「本会话允许」仅在存在会话级审批的闸门时提供：审批模式为「每次审批」的对象只允许允许一次。
func (a *chatApp) permissionDialog(c *ui.Context) {
	req := a.perm.pending
	if req == nil {
		return
	}
	t := c.Theme()
	frameDialog(c, &a.perm.open, dialogMD, func() {
		ui.Column(c).FillWidth().Gap(sectionGap).Children(func() {
			dialogHeaderIcon(c, "权限确认", lucide.CircleAlert(), t.Warning, func() {
				a.resolvePermission(backend.PermissionDeny)
			})
			components.Text(c, "工具 "+req.Tool+"："+req.Reason).
				FontSize(fontSmall).TextColor(t.Text).Selectable()
			if detail := permInputDetail(req); detail != "" {
				ui.Box(c).FillWidth().Padding(space12, space14).Radius(radiusMD).
					Background(t.Background.Mix(t.Text, .06)).Children(func() {
					components.Text(c, detail).FontSize(fontCaption).Selectable()
				})
			}
			// 与确认/表单弹窗统一：按钮一律靠右排在同一行。
			actions := []dialogAction{
				{label: "拒绝", variant: components.ButtonOutline, onClick: func() {
					a.resolvePermission(backend.PermissionDeny)
				}},
				{label: "允许一次", variant: components.ButtonSecondary, onClick: func() {
					a.resolvePermission(backend.PermissionAllowOnce)
				}},
			}
			if req.SessionAllowed {
				actions = append(actions, dialogAction{label: "本会话允许", variant: components.ButtonPrimary, onClick: func() {
					a.resolvePermission(backend.PermissionAllowSession)
				}})
			}
			dialogActions(c, actions...)
			hint := "该操作每次调用都需确认（可在设置中调整）。"
			if req.SessionAllowed {
				hint = "本会话内同一审批对象不再询问，切换会话后重新确认。"
			}
			components.Text(c, hint).FontSize(fontCaption).TextColor(t.TextMuted)
		})
	})
	// Esc / 背景点击关闭：按拒绝结算（回合 goroutine 不能悬挂等待）。
	if !a.perm.open && a.perm.pending != nil {
		a.resolvePermission(backend.PermissionDeny)
	}
}

// userQuestionDialog 渲染模型发起的提问（全局浮层）：0~4 个快捷选项按钮 +
// 一个自由文本输入框。选项只是快捷方式，用户总能自己作答。
// Esc / 背景点击视为未作答，避免回合 goroutine 悬挂等待。
func (a *chatApp) userQuestionDialog(c *ui.Context) {
	q := a.askUser.pending
	if q == nil {
		return
	}
	t := c.Theme()
	frameDialog(c, &a.askUser.open, dialogMD, func() {
		ui.Column(c).FillWidth().Gap(sectionGap).Children(func() {
			dialogHeader(c, "请回答", func() {
				a.resolveUserQuestion(backend.UserAnswer{Cancelled: true})
			})
			components.Text(c, q.Question).FontSize(fontSmall).TextColor(t.Text).Selectable()

			// 有选项时先渲染快捷按钮；点击后立即结算并 return，避免同帧
			// 多个按钮回调都触发。
			if len(q.Options) > 0 {
				ui.Column(c).FillWidth().Gap(space8).Children(func() {
					for _, opt := range q.Options {
						label := opt
						if components.Button(c, label, components.ButtonSecondary).Clicked() {
							a.resolveUserQuestion(backend.UserAnswer{Choice: label})
							return
						}
					}
				})
			}

			// 输入框绑定持久草稿，Enter 提交；FocusBind 在打开时请求聚焦。
			placeholder := "输入你的回答…"
			if len(q.Options) > 0 {
				placeholder = "或直接输入你的回答…"
			}
			input := components.TextBox(c.Key("ask-user-input"), &a.askUser.draft,
				components.TextBoxOptions{}).
				Placeholder(placeholder).
				FocusBind(&a.askUser.focus, a.askUser.focus)
			submitted := input.Submitted()
			dialogActions(c, dialogAction{
				label:    "发送",
				variant:  components.ButtonPrimary,
				disabled: strings.TrimSpace(a.askUser.draft) == "",
				onClick:  func() { submitted = true },
			})
			if submitted {
				a.submitAskUserText()
			}

			components.Text(c, "选一个选项或直接输入；关闭或按 Stop 视为未作答。").
				FontSize(fontCaption).TextColor(t.TextMuted)
		})
	})
	if !a.askUser.open && a.askUser.pending != nil {
		a.resolveUserQuestion(backend.UserAnswer{Cancelled: true})
	}
}

// permInputDetail 提取权限请求的关键参数用于展示：
// 优先 command/path/url 字段，否则压缩 JSON 全量（截断 500 字符）。
func permInputDetail(req *backend.PermissionRequest) string {
	for _, k := range []string{"command", "path", "url"} {
		if s, ok := req.Input[k].(string); ok && s != "" {
			return s
		}
	}
	if len(req.Input) == 0 {
		return ""
	}
	data, err := json.Marshal(req.Input)
	if err != nil {
		return ""
	}
	return clipText(string(data), 500)
}

// formDialogOptions 是技能/记忆「新建/编辑」表单浮层的参数集，按名传入提升可读性。
type formDialogOptions struct {
	open            *bool             // 浮层开关（Esc / 取消只收起，草稿保留）
	title           string            // 标题
	renderFields    func(*ui.Context) // 自定义字段区（nil = 只渲染正文框）
	body            *string           // 多行正文绑定
	bodyLabel       string            // 正文区标签
	bodyPlaceholder string            // 正文占位文案
	errMsg          string            // 就地错误（空 = 不渲染）
	saving          bool              // 保存进行中：禁用保存按钮并展示进行态
	saveDisabled    bool              // 额外禁用保存（如编辑时正文尚未加载完成）
	onSave          func()            // 「保存」回调
}

// formDialog 渲染技能/记忆共用的「新建/编辑」表单浮层：
// 标题 + 自定义字段区 + 多行正文框 + 就地错误 + 取消/保存。
// Esc / 取消只收起并保留草稿，重开同一目标时恢复未保存内容。
// 面板样式统一经 frameDialog 渲染。
func (a *chatApp) formDialog(c *ui.Context, opts formDialogOptions) {
	frameDialog(c, opts.open, dialogLG, func() {
		t := c.Theme()
		ui.Column(c).FillWidth().Gap(sectionGap).Children(func() {
			var close func()
			if !opts.saving {
				close = func() { *opts.open = false }
			}
			dialogHeader(c, opts.title, close)
			if opts.renderFields != nil {
				opts.renderFields(c)
			}
			components.Text(c, opts.bodyLabel).FontSize(fontSmall).TextColor(t.TextMuted)
			components.TextBox(c, opts.body, components.TextBoxOptions{Multiline: true}).
				Placeholder(opts.bodyPlaceholder).Height(220).Grow(1)
			if opts.errMsg != "" {
				components.Text(c, opts.errMsg).FontSize(fontCaption).TextColor(t.Danger).Selectable()
			}
			saveLabel := "保存"
			if opts.saving {
				saveLabel = "保存中…"
			}
			dialogActions(c,
				dialogAction{label: "取消", variant: components.ButtonOutline, disabled: opts.saving, onClick: func() {
					*opts.open = false
				}},
				dialogAction{label: saveLabel, variant: components.ButtonPrimary, disabled: opts.saving || opts.saveDisabled, onClick: opts.onSave},
			)
		})
	})
}
